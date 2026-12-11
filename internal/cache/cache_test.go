package cache

import (
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestLRU_EvictsLeastRecentlyUsed(t *testing.T) {
	c := New[int](2, time.Hour)
	c.Put("a", 1)
	c.Put("b", 2)
	if _, ok := c.Get("a"); !ok { // a is now the most recent
		t.Fatal("a missing")
	}
	c.Put("c", 3)
	if _, ok := c.Get("b"); ok {
		t.Error("b should have been evicted")
	}
	if v, ok := c.Get("a"); !ok || v != 1 {
		t.Errorf("a = %v %v", v, ok)
	}
	if v, ok := c.Get("c"); !ok || v != 3 {
		t.Errorf("c = %v %v", v, ok)
	}
	c.Put("c", 4)
	if v, _ := c.Get("c"); v != 4 || c.Len() != 2 {
		t.Errorf("update: c = %v, len %d", v, c.Len())
	}
}

func TestLRU_Expires(t *testing.T) {
	now := time.Unix(1000, 0)
	c := New[string](10, time.Minute)
	c.now = func() time.Time { return now }
	c.Put("k", "v")
	now = now.Add(59 * time.Second)
	if _, ok := c.Get("k"); !ok {
		t.Fatal("expired too early")
	}
	now = now.Add(time.Second)
	if _, ok := c.Get("k"); ok {
		t.Fatal("did not expire")
	}
	if c.Len() != 0 {
		t.Errorf("expired entry kept, len %d", c.Len())
	}
}

func TestLRU_DisabledAndNil(t *testing.T) {
	c := New[int](0, time.Hour)
	c.Put("a", 1)
	if _, ok := c.Get("a"); ok {
		t.Error("size 0 keeps nothing")
	}
	var n *LRU[int]
	n.Put("a", 1)
	if _, ok := n.Get("a"); ok || n.Len() != 0 {
		t.Error("nil cache keeps nothing")
	}
}

func TestLRU_Concurrent(t *testing.T) {
	c := New[int](50, time.Hour)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 500 {
				k := strconv.Itoa((g * i) % 80)
				c.Put(k, i)
				c.Get(k)
			}
		}()
	}
	wg.Wait()
	if c.Len() > 50 {
		t.Errorf("len %d > size", c.Len())
	}
}
