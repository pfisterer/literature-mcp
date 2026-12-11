// Package cache is a small in-memory LRU cache whose entries expire after a fixed time.
package cache

import (
	"container/list"
	"sync"
	"time"
)

// LRU keeps at most Size entries for TTL each; the least recently used goes first when it is full. Safe for concurrent use.
type LRU[V any] struct {
	size int
	ttl  time.Duration
	now  func() time.Time

	mu    sync.Mutex
	order *list.List // front = most recently used
	items map[string]*list.Element
}

type item[V any] struct {
	key     string
	value   V
	expires time.Time
}

// New makes a cache; size <= 0 or ttl <= 0 makes one that keeps nothing.
func New[V any](size int, ttl time.Duration) *LRU[V] {
	return &LRU[V]{size: size, ttl: ttl, now: time.Now, order: list.New(), items: map[string]*list.Element{}}
}

// Get returns the value of key if it is there and has not expired.
func (c *LRU[V]) Get(key string) (V, bool) {
	var zero V
	if c == nil {
		return zero, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return zero, false
	}
	it := el.Value.(*item[V])
	if !c.now().Before(it.expires) {
		c.order.Remove(el)
		delete(c.items, key)
		return zero, false
	}
	c.order.MoveToFront(el)
	return it.value, true
}

// Put stores value under key for the cache's TTL.
func (c *LRU[V]) Put(key string, value V) {
	if c == nil || c.size <= 0 || c.ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	expires := c.now().Add(c.ttl)
	if el, ok := c.items[key]; ok {
		it := el.Value.(*item[V])
		it.value, it.expires = value, expires
		c.order.MoveToFront(el)
		return
	}
	c.items[key] = c.order.PushFront(&item[V]{key: key, value: value, expires: expires})
	for c.order.Len() > c.size {
		last := c.order.Back()
		c.order.Remove(last)
		delete(c.items, last.Value.(*item[V]).key)
	}
}

// Len is the number of entries, expired ones that were not looked at yet included.
func (c *LRU[V]) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}
