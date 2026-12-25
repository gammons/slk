// Package memcache provides a concurrent, cost-bounded in-memory LRU.
package memcache

import (
	"container/list"
	"sync"
)

// Cache keeps entries within a caller-defined cost budget. A Cache must not be copied.
type Cache[K comparable, V any] struct {
	mu      sync.Mutex
	limit   int64
	total   int64
	entries map[K]*list.Element
	lru     list.List
}

type entry[K comparable, V any] struct {
	key   K
	value V
	cost  int64
}

// New creates a cache with the given cost limit. Use a cost of 1 to bound entry count.
func New[K comparable, V any](limit int64) *Cache[K, V] {
	return &Cache[K, V]{limit: limit}
}

// Get returns an entry and marks it as most recently used.
func (c *Cache[K, V]) Get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el := c.entries[key]; el != nil {
		c.lru.MoveToFront(el)
		return el.Value.(*entry[K, V]).value, true
	}
	var zero V
	return zero, false
}

// Set stores a value, evicting least recently used entries to make room.
// A non-positive or oversized cost is rejected without changing the cache.
func (c *Cache[K, V]) Set(key K, value V, cost int64) bool {
	if cost <= 0 || cost > c.limit {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if el := c.entries[key]; el != nil {
		item := el.Value.(*entry[K, V])
		c.total -= item.cost
		item.value, item.cost = value, cost
		c.lru.MoveToFront(el)
	} else {
		if c.entries == nil {
			c.entries = make(map[K]*list.Element)
		}
		c.entries[key] = c.lru.PushFront(&entry[K, V]{key: key, value: value, cost: cost})
	}
	// The front entry is not yet charged. Make room before adding its cost
	// so the total cannot overflow even with a limit of MaxInt64.
	for c.total > c.limit-cost {
		c.remove(c.lru.Back())
	}
	c.total += cost
	return true
}

// Delete removes the entry for key, if present.
func (c *Cache[K, V]) Delete(key K) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el := c.entries[key]; el != nil {
		c.remove(el)
	}
}

// Clear releases all cached entries and their index.
func (c *Cache[K, V]) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = nil
	c.lru.Init()
	c.total = 0
}

// Len returns the current number of cached entries.
func (c *Cache[K, V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lru.Len()
}

// Caller holds c.mu.
func (c *Cache[K, V]) remove(el *list.Element) {
	item := c.lru.Remove(el).(*entry[K, V])
	delete(c.entries, item.key)
	c.total -= item.cost
}
