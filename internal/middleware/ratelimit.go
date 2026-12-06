package middleware

import (
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"server/internal/response"
)

const (
	rateLimitShards     = 64
	rateLimitShardMask  = rateLimitShards - 1
	defaultIdleTTL      = 10 * time.Minute
	defaultSweepCadence = 60 * time.Second
)

// RateLimitConfig tunes a sharded in-memory token-bucket rate limiter.
type RateLimitConfig struct {
	// Rate is the steady-state refill rate in requests per second.
	Rate float64
	// Burst is the maximum accumulated token capacity per client key.
	Burst int
	// MaxEntriesPerShard bounds memory per shard (~MaxEntriesPerShard * 64 total IPs).
	MaxEntriesPerShard int
	// IdleTTL expires inactive buckets after this duration without traffic.
	IdleTTL time.Duration
	// SweepInterval controls how often an accessed shard prunes expired entries.
	SweepInterval time.Duration
	// Message overrides the HTTP 429 JSON error message when throttled.
	Message string
	// ShouldSkip bypasses rate limiting for exempt requests (e.g., health checks, IPN webhooks).
	ShouldSkip func(*gin.Context) bool
	// nowFn allows deterministic clock injection in tests.
	nowFn func() int64
}

type tokenBucket struct {
	tokens   float64
	lastNano int64
}

type rateShard struct {
	mu           sync.Mutex
	buckets      map[string]*tokenBucket
	lastSweepSec int64
}

// RateLimiter is a spike-free, bounded-memory, 64-shard token bucket limiter.
// It uses zero background goroutines and performs amortized per-shard cleanup on access.
type RateLimiter struct {
	rate          float64
	burst         float64
	maxPerShard   int
	idleTTLNS     int64
	sweepEverySec int64
	message       string
	shouldSkip    func(*gin.Context) bool
	nowFn         func() int64
	shards        [rateLimitShards]rateShard
}

// NewRateLimiter builds a bounded sharded token bucket limiter with safe defaults.
func NewRateLimiter(cfg RateLimitConfig) *RateLimiter {
	rate := cfg.Rate
	if rate <= 0 {
		rate = 1
	}
	burst := cfg.Burst
	if burst < 1 {
		burst = 1
	}
	maxPerShard := cfg.MaxEntriesPerShard
	if maxPerShard < 16 {
		maxPerShard = 256
	}
	idleTTL := cfg.IdleTTL
	if idleTTL <= 0 {
		idleTTL = defaultIdleTTL
	}
	sweepInterval := cfg.SweepInterval
	if sweepInterval <= 0 {
		sweepInterval = defaultSweepCadence
	}
	msg := cfg.Message
	if msg == "" {
		msg = "Too many requests. Please slow down and try again shortly."
	}
	nowFn := cfg.nowFn
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UnixNano() }
	}

	rl := &RateLimiter{
		rate:          rate,
		burst:         float64(burst),
		maxPerShard:   maxPerShard,
		idleTTLNS:     idleTTL.Nanoseconds(),
		sweepEverySec: max(1, int64(sweepInterval.Seconds())),
		message:       msg,
		shouldSkip:    cfg.ShouldSkip,
		nowFn:         nowFn,
	}
	for i := range rl.shards {
		rl.shards[i].buckets = make(map[string]*tokenBucket, 8)
	}
	return rl
}

// Allow checks and consumes 1 token for key, returning (allowed, retryAfterSeconds).
func (rl *RateLimiter) Allow(key string) (bool, int) {
	if key == "" {
		key = "unknown"
	}

	nowNS := rl.nowFn()
	nowSec := nowNS / int64(time.Second)
	shard := &rl.shards[fnv32a(key)&rateLimitShardMask]

	shard.mu.Lock()
	defer shard.mu.Unlock()

	if len(shard.buckets) > 0 && nowSec-shard.lastSweepSec >= rl.sweepEverySec {
		shard.lastSweepSec = nowSec
		rl.evictExpiredLocked(shard, nowNS)
	}

	b, exists := shard.buckets[key]
	if !exists {
		if len(shard.buckets) >= rl.maxPerShard {
			rl.evictExpiredLocked(shard, nowNS)
			if len(shard.buckets) >= rl.maxPerShard {
				rl.evictOldestLocked(shard)
			}
		}
		shard.buckets[key] = &tokenBucket{
			tokens:   rl.burst - 1,
			lastNano: nowNS,
		}
		return true, 0
	}

	elapsedSec := float64(nowNS-b.lastNano) / float64(time.Second)
	if elapsedSec > 0 {
		b.tokens = min(rl.burst, b.tokens+elapsedSec*rl.rate)
		b.lastNano = nowNS
	}

	if b.tokens >= 1 {
		b.tokens -= 1
		return true, 0
	}

	waitSec := int(math.Ceil((1 - b.tokens) / rl.rate))
	if waitSec < 1 {
		waitSec = 1
	}
	return false, waitSec
}

func (rl *RateLimiter) evictExpiredLocked(shard *rateShard, nowNS int64) {
	for k, b := range shard.buckets {
		if nowNS-b.lastNano > rl.idleTTLNS {
			delete(shard.buckets, k)
		}
	}
}

func (rl *RateLimiter) evictOldestLocked(shard *rateShard) {
	var oldestKey string
	var oldestNS int64
	first := true
	for k, b := range shard.buckets {
		if first || b.lastNano < oldestNS {
			oldestKey = k
			oldestNS = b.lastNano
			first = false
		}
	}
	if !first {
		delete(shard.buckets, oldestKey)
	}
}

// Middleware returns a Gin handler enforcing this rate limiter by real client IP.
func (rl *RateLimiter) Middleware() gin.HandlerFunc {
	limitHeader := strconv.Itoa(int(rl.burst))
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodOptions {
			c.Next()
			return
		}
		if rl.shouldSkip != nil && rl.shouldSkip(c) {
			c.Next()
			return
		}

		allowed, retryAfter := rl.Allow(c.ClientIP())
		if !allowed {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
			c.Header("X-RateLimit-Limit", limitHeader)
			c.Header("X-RateLimit-Remaining", "0")
			response.Error(c, http.StatusTooManyRequests, rl.message, nil)
			c.Abort()
			return
		}

		c.Next()
	}
}

// fnv32a hashes a string key without allocating a []byte copy.
func fnv32a(s string) uint32 {
	const (
		offset32 = 2166136261
		prime32  = 16777619
	)
	var hash uint32 = offset32
	for i := 0; i < len(s); i++ {
		hash ^= uint32(s[i])
		hash *= prime32
	}
	return hash
}
