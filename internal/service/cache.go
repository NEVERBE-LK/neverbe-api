package service

import (
	"context"
	"sync"
	"time"
)

type cacheEntry[V any] struct {
	val       V
	expiresAt time.Time
}

type inflightCall[V any] struct {
	wg  sync.WaitGroup
	val V
	err error
}

// ttlCache is a lightweight, concurrency-safe in-memory TTL cache with in-flight request coalescing.
// When ttl <= 0, caching is disabled (loads pass straight through) while keeping API callers identical.
type ttlCache[K comparable, V any] struct {
	ttl      time.Duration
	mu       sync.RWMutex
	items    map[K]cacheEntry[V]
	inflight map[K]*inflightCall[V]
}

func newTTLCache[K comparable, V any](ttl time.Duration) *ttlCache[K, V] {
	return &ttlCache[K, V]{
		ttl:      ttl,
		items:    make(map[K]cacheEntry[V]),
		inflight: make(map[K]*inflightCall[V]),
	}
}

func (c *ttlCache[K, V]) SetTTL(ttl time.Duration) {
	c.mu.Lock()
	c.ttl = ttl
	if ttl <= 0 {
		clear(c.items)
	}
	c.mu.Unlock()
}

func (c *ttlCache[K, V]) InvalidateAll() {
	c.mu.Lock()
	clear(c.items)
	c.mu.Unlock()
}

func (c *ttlCache[K, V]) InvalidateKey(key K) {
	c.mu.Lock()
	delete(c.items, key)
	c.mu.Unlock()
}

func (c *ttlCache[K, V]) Get(key K) (V, bool) {
	var zero V
	c.mu.RLock()
	ttl := c.ttl
	if ttl <= 0 {
		c.mu.RUnlock()
		return zero, false
	}
	entry, ok := c.items[key]
	c.mu.RUnlock()
	if !ok || time.Now().After(entry.expiresAt) {
		return zero, false
	}
	return entry.val, true
}

func (c *ttlCache[K, V]) GetOrLoad(ctx context.Context, key K, loader func(context.Context) (V, error)) (V, error) {
	c.mu.RLock()
	ttl := c.ttl
	if ttl > 0 {
		if entry, ok := c.items[key]; ok && !time.Now().After(entry.expiresAt) {
			val := entry.val
			c.mu.RUnlock()
			return val, nil
		}
	}
	c.mu.RUnlock()

	if ttl <= 0 {
		return loader(ctx)
	}

	c.mu.Lock()
	// Re-check under write lock
	if entry, ok := c.items[key]; ok && !time.Now().After(entry.expiresAt) {
		val := entry.val
		c.mu.Unlock()
		return val, nil
	}
	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		call.wg.Wait()
		return call.val, call.err
	}
	call := &inflightCall[V]{}
	call.wg.Add(1)
	c.inflight[key] = call
	c.mu.Unlock()

	val, err := loader(ctx)

	c.mu.Lock()
	delete(c.inflight, key)
	if err == nil && c.ttl > 0 {
		c.items[key] = cacheEntry[V]{
			val:       val,
			expiresAt: time.Now().Add(c.ttl),
		}
	}
	call.val = val
	call.err = err
	call.wg.Done()
	c.mu.Unlock()

	return val, err
}
