// Package session provides a bounded LRU cache of project sessions keyed by
// workspace root. Every distinct root accumulates a project.Session (a full
// in-memory index plus an fswatch subprocess each), so an unbounded map would
// leak both memory and watcher processes across a long-lived server. The
// cache bounds the map, evicts the least-recently-used idle session beyond
// the cap, and hands root-owned companion state cleanup to an onEvict
// callback so the package stays free of the owning server's caches.
//
// The package is deliberately dependency-free beyond internal/project and the
// standard library: it must not import internal/mcp (the server imports this
// package, so an import back would cycle).
package session

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"
	"time"

	"github.com/JayveerPrajapati/kern/internal/project"
)

// MaxSessions caps the number of project sessions the cache holds at once.
// Every distinct root accumulates a project.Session (a full in-memory index
// plus an fswatch subprocess each), so an unbounded map would leak both
// memory and watcher processes across a long-lived server. Beyond the cap the
// least-recently-used idle session is evicted and closed (see Cache.For).
const MaxSessions = 4

// SessionIdleEvict is the minimum idle time before a session is eligible for
// revocation. Tool calls are short (seconds), so a 3-minute idle threshold
// keeps active sessions warm while releasing memory + watcher processes when idle.
const SessionIdleEvict = 3 * time.Minute

// entry is one cached project session plus the LRU bookkeeping used for
// bounded eviction.
type entry struct {
	sess     *project.Session
	lastUsed time.Time
}

// Cache is a bounded LRU of project sessions keyed by resolved workspace
// root. The zero value is not usable; construct with NewCache.
type Cache struct {
	mu      sync.Mutex
	max     int
	idle    time.Duration
	onEvict func(root string)
	entries map[string]*entry
}

// NewCache returns a bounded LRU session cache holding at most max sessions.
// A session idle for at least idle is eligible for eviction when the cache is
// at capacity. onEvict, when non-nil, is invoked with the evicted root after
// the entry is removed and before its session is closed, so the owner can
// drop root-owned companion state (e.g. a per-root platform cache).
func NewCache(max int, idle time.Duration, onEvict func(root string)) *Cache {
	if max < 1 {
		max = 1
	}
	return &Cache{max: max, idle: idle, onEvict: onEvict, entries: map[string]*entry{}}
}

// resolveRoot returns the cleaned absolute workspace root: cwd when root is
// empty, filepath.Abs+Clean otherwise, falling back to the raw input if Abs
// fails. It mirrors the root resolution the mcp adapter applies before
// caching (internal/mcp/root.ResolveRoot), replicated here so the cache
// stays stdlib-only.
func resolveRoot(root string) string {
	if root == "" {
		if cwd, err := os.Getwd(); err == nil {
			return filepath.Clean(cwd)
		}
		return "."
	}
	if abs, err := filepath.Abs(root); err == nil {
		return filepath.Clean(abs)
	}
	return root
}

// For returns the project session for root, creating and caching one per
// root so index state and stats identity are shared across tool calls. The
// cache is hard-bounded (max): at capacity it evicts an idle LRU entry, or
// the LRU entry regardless of idle time if all are active, closing the
// evicted session and invoking onEvict for its root. A hit promotes the
// entry to most-recently-used. The returned error is always nil today; it
// exists so callers can distinguish a miss from a construction failure.
func (c *Cache) For(root string) (*project.Session, error) {
	root = resolveRoot(root)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]*entry{}
	}
	now := time.Now()
	if e, ok := c.entries[root]; ok {
		e.lastUsed = now
		return e.sess, nil
	}
	if len(c.entries) >= c.max {
		c.evictIdleLocked(now)
		if len(c.entries) >= c.max {
			c.evictOldestLocked()
		}
	}
	e := &entry{sess: project.New(root, ""), lastUsed: now}
	c.entries[root] = e
	return e.sess, nil
}

// Peek returns the cached session for root without promoting it in the LRU
// order and without creating one. ok is false when root is not cached. The
// key must already be resolved (callers that resolve their own roots before
// peeking keep the same key space as For).
func (c *Cache) Peek(root string) (*project.Session, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[root]
	if !ok {
		return nil, false
	}
	return e.sess, true
}

// EvictIdle closes and removes the least-recently-used session entry idle for
// at least the configured idle duration, invoking the onEvict callback for
// the evicted root. A no-op when every cached session is still in recent use
// (the cap may be exceeded rather than evict a session a handler is actively
// using).
func (c *Cache) EvictIdle(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.evictIdleLocked(now)
}

// RevokeAllIdle closes and removes EVERY session idle for at least c.idle,
// invokes onEvict for each, and triggers GC + FreeOSMemory when any session
// is revoked. A subsequent For(root) transparently rehydrates from disk.
func (c *Cache) RevokeAllIdle(now time.Time) int {
	c.mu.Lock()
	var targets []string
	for k, e := range c.entries {
		if now.Sub(e.lastUsed) >= c.idle {
			targets = append(targets, k)
		}
	}
	evicted := make([]*entry, 0, len(targets))
	for _, k := range targets {
		e := c.entries[k]
		delete(c.entries, k)
		if c.onEvict != nil {
			c.onEvict(k)
		}
		evicted = append(evicted, e)
	}
	c.mu.Unlock()

	for _, e := range evicted {
		e.sess.Close()
	}
	if len(evicted) > 0 {
		runtime.GC()
		debug.FreeOSMemory()
	}
	return len(evicted)
}

// StartReaper starts a background ticker that periodically revokes idle
// sessions until ctx is cancelled or the returned stop function is called.
func (c *Cache) StartReaper(ctx context.Context, interval time.Duration) func() {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-rctx.Done():
				return
			case now := <-t.C:
				c.RevokeAllIdle(now)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// evictIdleLocked closes and removes the least-recently-used session entry
// idle for at least c.idle. Called with c.mu held; a no-op when every cached
// session is still in recent use (the cap may be exceeded rather than evict a
// session a handler is actively using).
func (c *Cache) evictIdleLocked(now time.Time) {
	var oldestKey string
	var oldest time.Time
	for k, e := range c.entries {
		if now.Sub(e.lastUsed) < c.idle {
			continue // still recent: never evict an in-use session
		}
		if oldestKey == "" || e.lastUsed.Before(oldest) {
			oldestKey = k
			oldest = e.lastUsed
		}
	}
	if oldestKey == "" {
		return
	}
	c.removeEntryLocked(oldestKey)
}

// evictOldestLocked removes the least-recently-used entry regardless of idle
// time. Called with c.mu held when the cache is at capacity and every entry is
// still recent (the hard cap fallback in For), so the map stays bounded.
func (c *Cache) evictOldestLocked() {
	var oldestKey string
	var oldest time.Time
	for k, e := range c.entries {
		if oldestKey == "" || e.lastUsed.Before(oldest) {
			oldestKey = k
			oldest = e.lastUsed
		}
	}
	if oldestKey == "" {
		return
	}
	c.removeEntryLocked(oldestKey)
}

// removeEntryLocked removes key, hands the root to onEvict, and closes the
// session. Caller must hold c.mu.
func (c *Cache) removeEntryLocked(key string) {
	e := c.entries[key]
	if e == nil {
		return
	}
	delete(c.entries, key)
	// Hand root-owned companion state to the owner BEFORE closing the
	// session so the eviction order matches the original: entry removed,
	// companion state dropped, then the session closed.
	if c.onEvict != nil {
		c.onEvict(key)
	}
	e.sess.Close() // project.Session.Close is documented safe to call multiple times
}

// CloseAll closes every cached session and drains the cache. Safe to call
// multiple times; a nil or already-drained cache is a no-op (project.Session.
// Close is itself documented safe to call multiple times).
func (c *Cache) CloseAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.entries {
		e.sess.Close()
	}
	c.entries = map[string]*entry{}
}

// Len returns the number of cached sessions.
func (c *Cache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}
