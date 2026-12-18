package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTTLCacheCoalescingExpirationAndInvalidation(t *testing.T) {
	c := newTTLCache[string, int](50 * time.Millisecond)
	var loads atomic.Int32

	const workers = 8
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			v, err := c.GetOrLoad(context.Background(), "k1", func(context.Context) (int, error) {
				time.Sleep(15 * time.Millisecond)
				return int(loads.Add(1)), nil
			})
			if err != nil || v != 1 {
				t.Errorf("expected coalesced value 1, got %d (err=%v)", v, err)
			}
		}()
	}
	wg.Wait()
	if got := loads.Load(); got != 1 {
		t.Fatalf("expected 1 coalesced load, got %d", got)
	}

	// Hit before expiry
	v, err := c.GetOrLoad(context.Background(), "k1", func(context.Context) (int, error) {
		return int(loads.Add(1)), nil
	})
	if err != nil || v != 1 {
		t.Fatalf("expected cached value 1, got %d (err=%v)", v, err)
	}

	// Invalidate forces reload
	c.InvalidateAll()
	v, err = c.GetOrLoad(context.Background(), "k1", func(context.Context) (int, error) {
		return int(loads.Add(1)), nil
	})
	if err != nil || v != 2 {
		t.Fatalf("expected reloaded value 2 after invalidation, got %d (err=%v)", v, err)
	}

	// Expiry forces reload
	time.Sleep(60 * time.Millisecond)
	v, err = c.GetOrLoad(context.Background(), "k1", func(context.Context) (int, error) {
		return int(loads.Add(1)), nil
	})
	if err != nil || v != 3 {
		t.Fatalf("expected reloaded value 3 after TTL expiry, got %d (err=%v)", v, err)
	}

	// Disabled cache (ttl <= 0) passes straight through
	c.SetTTL(0)
	v, err = c.GetOrLoad(context.Background(), "k1", func(context.Context) (int, error) {
		return int(loads.Add(1)), nil
	})
	if err != nil || v != 4 {
		t.Fatalf("expected pass-through value 4 when disabled, got %d (err=%v)", v, err)
	}
}
