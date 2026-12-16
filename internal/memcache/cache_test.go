package memcache

import (
	"sync"
	"testing"
)

func TestCacheEvictsLeastRecentlyUsedToFitCost(t *testing.T) {
	c := New[string, string](8)
	c.Set("a", "a", 3)
	c.Set("b", "b", 3)
	c.Set("c", "c", 2)
	c.Get("a")
	if !c.Set("d", "d", 5) {
		t.Fatal("entry that fits after eviction was rejected")
	}
	if _, ok := c.Get("a"); !ok {
		t.Error("recently read entry was evicted")
	}
	for _, key := range []string{"b", "c"} {
		if _, ok := c.Get(key); ok {
			t.Errorf("least recently used entry %q was retained", key)
		}
	}
	if got, ok := c.Get("d"); !ok || got != "d" {
		t.Errorf("Get(d) = (%q, %t), want (d, true)", got, ok)
	}
}

func TestCacheReplacementUpdatesCostAndRecency(t *testing.T) {
	c := New[string, string](8)
	c.Set("a", "old", 4)
	c.Set("b", "neighbor", 4)
	c.Set("a", "new", 2)
	c.Set("c", "small", 2)
	if got := c.Len(); got != 3 {
		t.Fatalf("Len after shrinking a replacement = %d, want 3", got)
	}
	c.Set("c", "large", 4)
	if _, ok := c.Get("b"); ok {
		t.Error("growing a replacement did not evict the oldest entry")
	}
	if got, ok := c.Get("a"); !ok || got != "new" {
		t.Errorf("Get(a) = (%q, %t), want (new, true)", got, ok)
	}
	if got, ok := c.Get("c"); !ok || got != "large" {
		t.Errorf("Get(c) = (%q, %t), want (large, true)", got, ok)
	}
}

func TestCacheRejectsInvalidCostWithoutEviction(t *testing.T) {
	c := New[string, string](4)
	c.Set("a", "original", 2)
	c.Set("b", "neighbor", 2)
	for _, cost := range []int64{0, -1, 5} {
		if c.Set("new", "bad", cost) || c.Set("a", "bad", cost) {
			t.Fatalf("Set admitted an entry with cost %d", cost)
		}
	}
	if got, ok := c.Get("a"); !ok || got != "original" {
		t.Errorf("rejected replacement changed Get(a) to (%q, %t)", got, ok)
	}
	if got, ok := c.Get("b"); !ok || got != "neighbor" {
		t.Errorf("rejected admission changed Get(b) to (%q, %t)", got, ok)
	}
}

func TestCacheDeleteAndClearReleaseBudget(t *testing.T) {
	c := New[string, string](2)
	c.Set("a", "a", 1)
	c.Set("b", "b", 1)
	c.Delete("a")
	c.Delete("a")
	if _, ok := c.Get("a"); ok {
		t.Error("deleted entry is still present")
	}
	c.Set("c", "c", 1)
	if _, ok := c.Get("b"); !ok {
		t.Error("deleted entry still consumes budget")
	}
	c.Clear()
	if _, ok := c.Get("c"); ok {
		t.Error("cleared entry is still present")
	}
	if got := c.Len(); got != 0 {
		t.Errorf("Len after Clear = %d, want 0", got)
	}
	c.Set("d", "d", 2)
	if got, ok := c.Get("d"); !ok || got != "d" {
		t.Errorf("Get(d) after Clear = (%q, %t), want (d, true)", got, ok)
	}
}

func TestCacheConcurrentAccess(t *testing.T) {
	const workers = 8
	c := New[int, int](workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for key := range workers {
		wg.Go(func() {
			<-start
			for value := range 64 {
				if !c.Set(key, value, 1) {
					t.Errorf("Set(%d, %d) unexpectedly rejected", key, value)
					return
				}
				if got, ok := c.Get(key); !ok || got != value {
					t.Errorf("Get(%d) = (%d, %t), want (%d, true)", key, got, ok, value)
					return
				}
				c.Delete(key)
			}
		})
	}
	close(start)
	wg.Wait()
	if got := c.Len(); got != 0 {
		t.Errorf("Len after concurrent deletes = %d, want 0", got)
	}
}
