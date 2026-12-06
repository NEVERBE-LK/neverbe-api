package middleware

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestRateLimiterAllowRefillAndBurst(t *testing.T) {
	now := int64(1_000_000_000)
	rl := NewRateLimiter(RateLimitConfig{
		Rate:  0.5, // 1 token per 2 seconds
		Burst: 3,
		nowFn: func() int64 { return now },
	})

	for i := 0; i < 3; i++ {
		ok, retry := rl.Allow("1.2.3.4")
		if !ok || retry != 0 {
			t.Fatalf("burst request %d: expected allow, got ok=%v retry=%d", i, ok, retry)
		}
	}

	ok, retry := rl.Allow("1.2.3.4")
	if ok || retry < 2 {
		t.Fatalf("expected block with retry>=2, got ok=%v retry=%d", ok, retry)
	}

	// Advance 2s -> 1 token refilled
	now += int64(2 * time.Second)
	ok, retry = rl.Allow("1.2.3.4")
	if !ok || retry != 0 {
		t.Fatalf("expected allow after 2s refill, got ok=%v retry=%d", ok, retry)
	}

	// Should block again until another 2s elapses
	ok, _ = rl.Allow("1.2.3.4")
	if ok {
		t.Fatal("expected block immediately after consuming refilled token")
	}
}

func TestRateLimiterIPIsolation(t *testing.T) {
	rl := NewRateLimiter(RateLimitConfig{
		Rate:  1,
		Burst: 1,
	})

	if ok, _ := rl.Allow("10.0.0.1"); !ok {
		t.Fatal("expected first IP first request allowed")
	}
	if ok, _ := rl.Allow("10.0.0.1"); ok {
		t.Fatal("expected first IP second request throttled")
	}
	if ok, _ := rl.Allow("10.0.0.2"); !ok {
		t.Fatal("expected second IP independent bucket allowed")
	}
}

func TestRateLimiterBoundedMemoryAndLazyEviction(t *testing.T) {
	var now atomic.Int64
	now.Store(int64(100 * time.Second))

	rl := NewRateLimiter(RateLimitConfig{
		Rate:               10,
		Burst:              5,
		MaxEntriesPerShard: 16,
		IdleTTL:            30 * time.Second,
		SweepInterval:      5 * time.Second,
		nowFn:              now.Load,
	})

	// Insert many distinct keys to force shard cap eviction without unbounded growth.
	for i := 0; i < 2000; i++ {
		key := fmt.Sprintf("203.0.113.%d:%d", i%250, i)
		ok, _ := rl.Allow(key)
		if !ok {
			t.Fatalf("expected fresh key %s to succeed", key)
		}
		now.Add(int64(time.Millisecond))
	}

	for i := range rl.shards {
		rl.shards[i].mu.Lock()
		n := len(rl.shards[i].buckets)
		rl.shards[i].mu.Unlock()
		if n > 16 {
			t.Fatalf("shard %d exceeded MaxEntriesPerShard (got %d > 16)", i, n)
		}
	}

	// Advance past IdleTTL + SweepInterval and verify each shard prunes all stale entries once touched.
	now.Add(int64(60 * time.Second))
	touched := make([]bool, len(rl.shards))
	remainingShards := len(rl.shards)
	for i := 0; remainingShards > 0; i++ {
		key := fmt.Sprintf("fresh-%d", i)
		shardIdx := int(fnv32a(key) & rateLimitShardMask)
		if !touched[shardIdx] {
			touched[shardIdx] = true
			remainingShards--
			rl.Allow(key)
		}
	}

	totalAfterSweep := 0
	for i := range rl.shards {
		rl.shards[i].mu.Lock()
		totalAfterSweep += len(rl.shards[i].buckets)
		rl.shards[i].mu.Unlock()
	}
	if totalAfterSweep != len(rl.shards) {
		t.Fatalf("expected exactly %d fresh buckets remaining across all swept shards, got %d", len(rl.shards), totalAfterSweep)
	}
}

func TestRateLimiterConcurrentSafety(t *testing.T) {
	rl := NewRateLimiter(RateLimitConfig{Rate: 100, Burst: 10})
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				rl.Allow(fmt.Sprintf("198.51.100.%d", (id+i)%20))
			}
		}(g)
	}
	wg.Wait()
}

func TestRateLimiterMiddlewareHTTP429AndSkip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	rl := NewRateLimiter(RateLimitConfig{
		Rate:    0.1,
		Burst:   2,
		Message: "Rate limit hit",
		ShouldSkip: func(c *gin.Context) bool {
			return c.FullPath() == "/skip"
		},
	})
	r.Use(rl.Middleware())
	r.GET("/limited", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	r.GET("/skip", func(c *gin.Context) { c.String(http.StatusOK, "skip") })

	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/limited", nil)
		req.RemoteAddr = "198.51.100.10:1234"
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on request %d, got %d", i, rec.Code)
		}
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/limited", nil)
	req.RemoteAddr = "198.51.100.10:1234"
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on burst overflow, got %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" || rec.Header().Get("X-RateLimit-Limit") != "2" {
		t.Fatalf("expected rate limit headers, got Retry-After=%q Limit=%q", rec.Header().Get("Retry-After"), rec.Header().Get("X-RateLimit-Limit"))
	}
	var env struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal 429 body: %v", err)
	}
	if env.Success || env.Message != "Rate limit hit" {
		t.Fatalf("unexpected 429 body: %+v", env)
	}

	// Exempt path and OPTIONS preflight must still pass even when exhausted.
	for _, m := range []struct{ method, path string }{
		{http.MethodGet, "/skip"},
		{http.MethodOptions, "/limited"},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(m.method, m.path, nil)
		req.RemoteAddr = "198.51.100.10:1234"
		r.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("expected %s %s to bypass rate limiter, got 429", m.method, m.path)
		}
	}
}
