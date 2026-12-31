package session

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestCache_ProactiveIdleRevocationAndRehydration(t *testing.T) {
	root := t.TempDir()
	var evicted atomic.Int32
	c := NewCache(4, 20*time.Millisecond, func(r string) {
		evicted.Add(1)
	})
	defer c.CloseAll()

	s1, err := c.For(root)
	if err != nil || s1 == nil {
		t.Fatalf("For(root): %v", err)
	}
	if c.Len() != 1 {
		t.Fatalf("Len = %d, want 1", c.Len())
	}

	stop := c.StartReaper(context.Background(), 10*time.Millisecond)
	defer stop()

	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if c.Len() == 0 && evicted.Load() == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if c.Len() != 0 || evicted.Load() != 1 {
		t.Fatalf("expected idle session revoked, len=%d evicted=%d", c.Len(), evicted.Load())
	}

	// Rehydration on demand works seamlessly when requested again.
	s2, err := c.For(root)
	if err != nil || s2 == nil || s2 == s1 {
		t.Fatalf("expected fresh rehydrated session, got %v err=%v", s2, err)
	}
}

func TestCache_HardCapEvictsLRUWhenAllActive(t *testing.T) {
	c := NewCache(2, time.Hour, nil) // idle threshold far in the future: nothing is idle
	defer c.CloseAll()

	if _, err := c.For(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	secondRoot := t.TempDir()
	if _, err := c.For(secondRoot); err != nil {
		t.Fatal(err)
	}
	// Touch secondRoot so the first root becomes the LRU entry.
	if _, err := c.For(secondRoot); err != nil {
		t.Fatal(err)
	}
	thirdRoot := t.TempDir()
	if _, err := c.For(thirdRoot); err != nil {
		t.Fatal(err)
	}
	if c.Len() != 2 {
		t.Fatalf("Len = %d, want hard cap 2 even when all entries are active", c.Len())
	}
	if _, ok := c.Peek(secondRoot); !ok {
		t.Fatal("most-recently-used session was evicted")
	}
	if _, ok := c.Peek(thirdRoot); !ok {
		t.Fatal("newly inserted session missing")
	}
}
