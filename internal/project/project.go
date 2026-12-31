// Package project provides a Session facade that bundles a project root with
// its lazily-loaded, auto-refreshed symbol index and the session identity used
// when recording optimization stats. Tools and CLI commands use it instead of
// re-resolving root + index + session independently on every call, so a
// session shares one in-memory index (rebuilt only when stale) and records
// telemetry under a consistent identity.
package project

import (
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/JayveerPrajapati/kern/internal/index"
	"github.com/JayveerPrajapati/kern/internal/stats"
	"github.com/JayveerPrajapati/kern/internal/topology"
)

// Session bundles a project root with its on-demand symbol index and a stats
// session identity. It is safe for concurrent use.
type Session struct {
	mu               sync.Mutex
	Root             string
	Session          string
	ix               *index.Index
	lastStoreModTime time.Time // modtime of sqlite/json on disk when index was loaded
	staleUntil       time.Time // cooldown: skip staleness walk until this time
	stale            bool      // mark index stale on file-event notification
	probing          bool      // single-flight: one off-lock staleness probe in flight per session
	watcher          *fileWatcher
	saveWG           sync.WaitGroup // B6: in-flight background index saves (drained by Close)
	// B1 single-flight state: one rebuild runs at a time, OFF the session
	// lock (stale-while-revalidate). cond wakes callers that arrived before
	// any index existed and must wait for the first build; buildResult /
	// buildErr carry the finished build's outcome to those waiters. They are
	// deliberately separate from s.ix — Invalidate() nulls s.ix, and a waiter
	// must still receive the build that just completed.
	rebuilding   bool
	buildStarted time.Time // when the in-flight rebuild began (IndexWithin reports elapsed time)
	buildResult  *index.Index
	buildErr     error
	cond         *sync.Cond
	// Derived computation cache: deterministic functions of the index, cleared
	// in Invalidate(). Populated lazily by the accessor methods below.
	arch         *topology.Architecture
	communities  []topology.Community
	hubs         []topology.Hub
	hubsLimit    int
	bridges      []topology.Bridge
	bridgesLimit int
}

// latestStoreModTime checks the latest modification time of the sqlite/json index on disk.
func latestStoreModTime(root string) time.Time {
	var maxM time.Time
	paths := []string{
		filepath.Join(root, ".kern", "index.sqlite"),
		filepath.Join(root, ".kern", "index.sqlite-wal"),
		filepath.Join(root, ".kern", "index.json"),
	}
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil {
			if fi.ModTime().After(maxM) {
				maxM = fi.ModTime()
			}
		}
	}
	return maxM
}

// New returns a Session for root. An empty root resolves to the current
// directory. session is the optional identity used when recording stats.
// When a native file-event tool (inotifywait/fswatch) is available, a background
// watcher is started that invalidates the cached index on file changes for
// near-real-time freshness.
func New(root, session string) *Session {
	if root == "" {
		if cwd, err := os.Getwd(); err == nil {
			root = cwd
		}
	}
	s := &Session{
		Root:             root,
		Session:          session,
		lastStoreModTime: latestStoreModTime(root),
	}
	s.cond = sync.NewCond(&s.mu)
	// Never recursively watch a broad root ($HOME, a filesystem root, a
	// documents folder): with kern wired globally an agent can start there.
	if index.UnsafeAutoIndexRoot(root) == "" {
		s.watcher = newFileWatcher(root, func(string) { s.Invalidate() })
	}
	return s
}

// Close stops the background file watcher, if any. Safe to call multiple times.
// The MCP server calls this on shutdown.
func (s *Session) Close() {
	s.mu.Lock()
	if s.watcher != nil {
		s.watcher.Stop()
	}
	ix := s.ix
	s.mu.Unlock()
	if ix != nil {
		// Release any slim-mode read-only SQLite handle owned by the index.
		_ = ix.Close()
	}
	// B6: drain in-flight background saves so the persisted copy is complete
	// before the process exits.
	s.saveWG.Wait()
}

// dropIndexLocked clears the served index and releases its resources. Caller
// must hold s.mu.
func (s *Session) dropIndexLocked() {
	if s.ix != nil {
		_ = s.ix.Close()
	}
	s.ix = nil
}

// Index returns the symbol index for the session's root. A cached index is
// reused while fresh; a stale or missing index is rebuilt and persisted so the
// session always reflects the current tree (see index.Stale).
// To avoid a full filesystem walk on every MCP tool call, the staleness check
// is rate-limited: once it returns "fresh", the next check is skipped for
// staleCooldown (1 second by default), so burst tool calls reuse the cached
// index without re-walking disk. The check itself runs OFF the session lock
// (it can cost ~438ms of git subprocesses on a dirty tree), so concurrent
// tool calls are never blocked behind it.
//
// B1 — stale-while-revalidate: the rebuild runs OFF the session lock, so the
// first tool call after an edit no longer blocks ALL other tool calls for the
// full rebuild (30-90s on large repos). The triggering caller waits for the
// fresh index; concurrent callers are served the stale cached snapshot
// immediately. A single rebuild is in flight at any time (single-flight);
// callers that arrive before any index exists wait on the condition variable.
func (s *Session) Index() (*index.Index, error) {
	s.mu.Lock()
	// Check if external index write updated SQLite or JSON on disk
	storeMod := latestStoreModTime(s.Root)
	if !storeMod.IsZero() && storeMod.After(s.lastStoreModTime) && s.ix != nil {
		s.dropIndexLocked()
		s.stale = true
		s.arch = nil
		s.communities = nil
		s.hubs = nil
		s.hubsLimit = 0
		s.bridges = nil
		s.bridgesLimit = 0
	}
	// A file-event notification (or explicit invalidation) marks the index
	// stale, bypassing the cooldown so we never serve stale code.
	if s.stale {
		s.stale = false
	}
	if s.ix != nil && !s.stale && time.Now().Before(s.staleUntil) {
		ix := s.ix
		s.mu.Unlock()
		return ix, nil
	}
	// The staleness check is expensive: on a dirty git tree it falls through
	// to the full staging form (git add -A + git write-tree), measured at
	// ~438ms. Running it under the session lock would block every concurrent
	// tool call in the MCP server, so it runs OFF the lock: copy the index
	// pointer under the lock, release it, run the check, then re-lock and
	// reconcile the result with whatever the session state is now. This is
	// safe because the served index is immutable once published (rebuilds
	// load fresh indexes from disk privately and Invalidate only swaps the
	// pointer), and the git slow path stages into a throwaway index file, so
	// concurrent checks do not contend.
	if s.ix != nil && !s.stale {
		// D1: single-flight the staleness probe per cooldown window. A burst
		// of calls that all arrive after the cooldown expired would otherwise
		// each run the expensive probe (content walk / git proof on a dirty
		// tree) concurrently. The first caller in the window probes; the rest
		// wait on the cond and reuse the memoized verdict (staleUntil on
		// fresh, session invalidation on stale) — the same memo ProbeFresh
		// serves. The memo can never extend staleness beyond the cooldown:
		// the fresh verdict sets the SAME staleUntil the pre-change code set,
		// and a stale verdict never reads as fresh.
		for s.probing {
			s.cond.Wait()
		}
		// The in-flight probe (or a concurrent rebuild/invalidation) may have
		// settled the window while we waited: serve the settled state.
		if s.ix != nil && !s.stale && time.Now().Before(s.staleUntil) {
			cur := s.ix
			s.mu.Unlock()
			return cur, nil
		}
		if s.ix != nil && !s.stale {
			ix := s.ix
			s.probing = true
			s.mu.Unlock()

			stale := probeStale(ix)

			s.mu.Lock()
			s.probing = false
			// Reconcile with the current state: the session may have changed
			// while the check ran (Invalidate, a concurrent rebuild, or an
			// external store write).
			//
			// 1. A concurrent rebuild finished while we were checking and the
			//    session now serves a fresh index — serve it instead of
			//    triggering a second rebuild.
			if s.ix != nil && !s.stale && time.Now().Before(s.staleUntil) {
				cur := s.ix
				s.cond.Broadcast()
				s.mu.Unlock()
				return cur, nil
			}
			// 2. The check judged the SAME index we copied still fresh, and the
			//    session state is unchanged — record the cooldown and serve it.
			if !stale && s.ix == ix && !s.stale {
				s.staleUntil = time.Now().Add(s.freshnessCooldown())
				s.cond.Broadcast()
				s.mu.Unlock()
				return ix, nil
			}
			// Otherwise the index is stale (or the session state changed):
			// fall through to the rebuild/await path below with the lock
			// held. Probe waiters are deliberately NOT woken here — they
			// stay asleep until the rebuild's own broadcast, so they observe
			// the rebuilt index instead of re-probing the stale one (the
			// rebuild path below always broadcasts: the rebuilder at
			// completion, or the in-flight rebuilder it serves).
		}
	}

	if s.rebuilding {
		if s.ix != nil {
			// Stale-while-revalidate: serve the stale snapshot now; the
			// in-flight rebuild atomically swaps in a fresh index when it
			// finishes.
			ix := s.ix
			s.mu.Unlock()
			return ix, nil
		}
		// Nothing to serve yet (first build): wait for the in-flight one.
		for s.rebuilding {
			s.cond.Wait()
		}
		// Consume the dedicated build result: s.ix may legitimately be nil
		// here (an Invalidate() between the broadcast and this read), but
		// the waiter still receives the index that was just built.
		ix, err := s.buildResult, s.buildErr
		s.mu.Unlock()
		return ix, err
	}

	// We are the rebuilder.
	s.rebuilding = true
	s.buildStarted = time.Now()
	root := s.Root
	s.mu.Unlock()

	ix, err := s.rebuildIndex(root)

	s.mu.Lock()
	s.rebuilding = false
	s.buildErr = err
	s.buildResult = ix
	if err == nil && ix != nil {
		if s.ix != nil && s.ix != ix {
			_ = s.ix.Close()
		}
		s.ix = ix
		s.lastStoreModTime = latestStoreModTime(root)
		s.staleUntil = time.Now().Add(s.freshnessCooldown())
		s.stale = false
		// Clear the derived computation caches so they rebuild with the
		// fresh index (same fields Invalidate clears).
		s.arch = nil
		s.communities = nil
		s.hubs = nil
		s.hubsLimit = 0
		s.bridges = nil
		s.bridgesLimit = 0
	}
	s.cond.Broadcast()
	s.mu.Unlock()
	return ix, err
}

// rebuildIndex runs the load/update/build cascade OFF the session lock. It
// never touches the session's served index: any previous index it uses as
// the incremental-Update base is loaded from disk privately (Update mutates
// its prev — initMaps/reindexByFile — and the served in-memory copy may still
// be read by concurrent tool calls, so passing it would be a data race; a
// shadow refresh therefore falls back to a full Build, which reads only
// disk). Prefer an incremental Update over a full Build whenever a previous
// index loads cleanly from a store: Update re-parses only changed files,
// reusing symbols and edges of unchanged ones. Any Update failure (or no
// loadable previous index) falls back to a full Build, as does a change set
// larger than index.CatchUpMaxChanges — over a near-whole-tree diff Update is
// more expensive than a clean Build (the policy). The explicit
// `kern index` CLI command is unaffected (it calls index.Build directly).
func (s *Session) rebuildIndex(root string) (*index.Index, error) {
	// An AUTOMATIC first build (no persisted index anywhere): refuse broad
	// roots such as $HOME or a filesystem root so a globally wired agent
	// started in the wrong directory cannot index the whole machine. This
	// runs before any store is opened (opening SQLite creates <root>/.kern).
	if reason := index.UnsafeAutoIndexRoot(root); reason != "" && !index.HasPersistedIndex(root) {
		return nil, &index.UnsafeRootError{Root: root, Reason: reason}
	}
	var prev *index.Index
	if index.SQLiteEnabled() {
		// SQLite is the persistent store for concurrent access (WAL). Prefer
		// it over the JSON cache; rebuild when absent or stale.
		if ix, err := index.LoadSQLite(root); err == nil && ix != nil {
			if !ix.Stale() {
				return ix, nil
			}
			if prev == nil {
				prev = ix
			}
		}
	}
	if ix, err := index.Load(root); err == nil && ix != nil {
		if !ix.Stale() {
			return ix, nil
		}
		if prev == nil {
			prev = ix
		}
	}
	var ix *index.Index
	if prev != nil {
		// Large change sets make incremental Update more expensive than a
		// clean Build — Update would re-parse nearly every file — so skip it
		// and rebuild (the policy).
		cur, herr := index.FileHashes(root)
		if herr != nil {
			// Unprovable freshness (scan error): fail closed with a full
			// rebuild rather than incrementally updating a possibly-stale prev.
			cur = nil
		}
		if cur != nil && len(index.Diff(prev.FileHashes, cur)) <= index.CatchUpMaxChanges {
			if uix, uerr := index.Update(root, prev); uerr == nil && uix != nil {
				ix = uix
			}
		}
	}
	if ix == nil {
		var berr error
		done := markIndexing(root)
		ix, berr = index.Build(root)
		done()
		if berr != nil {
			return nil, berr
		}
	}
	if index.SQLiteEnabled() {
		// Persist to SQLite for concurrent access; the JSON cache remains as
		// a fallback for builds without the sqlite tag.
		if serr := index.SaveSQLite(root, ix); serr == nil {
			return ix, nil
		}
	}
	// B6: persist off the caller's critical path. json.Marshal of the whole
	// index + fsync can cost hundreds of ms on large repos. The save is
	// atomic (unique temp file + rename), so a process that exits before it
	// lands leaves the previous persisted copy (rebuilt on next start), and
	// Close() drains in-flight saves before the process goes away.
	s.saveWG.Add(1)
	go func() {
		defer s.saveWG.Done()
		if err := ix.Save(); err != nil {
			log.Printf("project: persist index %s: %v", root, err)
		}
	}()
	return ix, nil
}

// staleCooldown is how long to trust a "fresh" result before re-checking disk
// when no file-event watcher is active (the polling fallback: the walk is the
// only change detector, so it must stay tight).
const staleCooldown = 1 * time.Second

// staleCooldownNative is the freshness window when a file-event watcher is
// active (B5). File events mark the index stale immediately — bypassing the
// cooldown — so the full staleness walk + git proof only runs as a periodic
// safety net for events the watcher missed, instead of once per second.
const staleCooldownNative = 5 * time.Second

// probeStale runs the session's off-lock staleness probe for a served index
// (the Index and ProbeFresh paths). A package var so tests can swap in a
// counting or blocking wrapper (mirroring index.readFile) to prove the
// single-flight memo runs the probe once per cooldown window. It is only the
// cooldown-gated session probe; rebuildIndex's load-time staleness checks
// call ix.Stale() directly and are unaffected.
var probeStale = func(ix *index.Index) bool { return ix.Stale() }

// staleCooldownOverrideNs allows tests to shorten the freshness cooldown
// without sleeping 5.5s. Zero means use the normal watcher/polling windows.
var staleCooldownOverrideNs atomic.Int64

// SetFreshnessCooldownForTest overrides the session freshness cooldown for
// tests and returns a restore function. Passing d <= 0 clears any override.
func SetFreshnessCooldownForTest(d time.Duration) func() {
	prev := staleCooldownOverrideNs.Swap(d.Nanoseconds())
	return func() {
		staleCooldownOverrideNs.Store(prev)
	}
}

// freshnessCooldown returns the staleness re-check window for this session:
// relaxed when a file-event watcher is running (events bypass the window via
// Invalidate), tight otherwise (B5).
func (s *Session) freshnessCooldown() time.Duration {
	if ns := staleCooldownOverrideNs.Load(); ns > 0 {
		return time.Duration(ns)
	}
	if s.watcher != nil {
		return staleCooldownNative
	}
	return staleCooldown
}

// CachedIndex returns the current in-memory index pointer and whether it is present.
// It does not trigger a disk rebuild or file-walk, making it ideal for non-blocking health checks.
func (s *Session) CachedIndex() (*index.Index, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ix, s.ix != nil && !s.stale
}

// ProbeFresh validates the cached index against the tree WITHOUT building,
// using the same rate-limited staleness probe as Index: while the freshness
// cooldown holds, the cached identity is trusted; once it expires, the
// check runs off the session lock (like Index — it can cost hundreds of ms
// of git subprocesses on a dirty tree). The probe is single-flighted per
// cooldown window (D1): a burst of cacheable calls that all arrive after
// the cooldown expired run the expensive probe ONCE — the first caller in
// the window probes, the rest wait on the cond and reuse the memoized
// verdict (staleUntil on fresh, session invalidation on stale). The memo is
// the same staleUntil the pre-change code set, so it can never extend
// staleness beyond the pre-existing cooldown. A stale result invalidates
// the cached index exactly like Invalidate() so the next Index() rebuilds
// and identity peeks (CachedIndex) report nothing. The D1 tool cache uses
// this to avoid replaying responses keyed to an index that no longer
// matches the tree (ADR-0012; watcher-less hosts, where nothing else breaks
// the replay cycle). A session with no cached index reports true vacuously
// — there is no identity to distrust. It never triggers a build.
func (s *Session) ProbeFresh() bool {
	s.mu.Lock()
	if s.ix == nil {
		s.mu.Unlock()
		return true
	}
	if s.stale {
		s.mu.Unlock()
		return false
	}
	if time.Now().Before(s.staleUntil) {
		s.mu.Unlock()
		return true
	}
	// D1 single-flight: another probe is already running this window — wait
	// for its memoized verdict instead of probing again. Woken by the
	// runner's broadcast, the loop re-enters the checks above on the settled
	// state: the runner extended staleUntil on fresh, or invalidated (ix nil
	// + stale) on a stale verdict. The re-check order mirrors the entry
	// checks exactly, so a waiter observes the post-probe state with the
	// same semantics a fresh caller would.
	for s.probing {
		s.cond.Wait()
	}
	if s.ix == nil {
		s.mu.Unlock()
		return true
	}
	if s.stale {
		s.mu.Unlock()
		return false
	}
	if time.Now().Before(s.staleUntil) {
		s.mu.Unlock()
		return true
	}
	ix := s.ix
	s.probing = true
	s.mu.Unlock()

	stale := probeStale(ix)

	s.mu.Lock()
	s.probing = false
	defer s.mu.Unlock()
	if s.ix != ix || s.stale {
		// A rebuild or invalidation landed while the probe ran: trust the
		// new state (a fresh build), or stay distrusted (stale). No
		// cooldown bookkeeping of ours either way.
		s.cond.Broadcast()
		return !s.stale
	}
	if stale {
		// The probe found the tree changed: invalidate (mirroring
		// Invalidate) so the next Index() rebuilds.
		s.dropIndexLocked()
		s.staleUntil = time.Time{}
		s.stale = true
		s.arch = nil
		s.communities = nil
		s.hubs = nil
		s.hubsLimit = 0
		s.bridges = nil
		s.bridgesLimit = 0
		s.cond.Broadcast()
		return false
	}
	s.staleUntil = time.Now().Add(s.freshnessCooldown())
	s.cond.Broadcast()
	return true
}

// Invalidate drops the cached index so the next Index() call rebuilds it.
// Called by the file-event watcher when source files change.
func (s *Session) Invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropIndexLocked()
	s.staleUntil = time.Time{}
	s.stale = true
	// Clear derived computation cache so it rebuilds with the fresh index.
	s.arch = nil
	s.communities = nil
	s.hubs = nil
	s.hubsLimit = 0
	s.bridges = nil
	s.bridgesLimit = 0
}

// Architecture returns the cached architecture analysis, computing it once
// and reusing it until the index is invalidated.
func (s *Session) Architecture(ix *index.Index) topology.Architecture {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.arch != nil {
		return *s.arch
	}
	a := topology.AnalyzeArchitecture(ix)
	s.arch = &a
	return a
}

// CommunitiesList returns the cached community list, computing it once.
func (s *Session) CommunitiesList(ix *index.Index) []topology.Community {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.communities != nil {
		return s.communities
	}
	s.communities = topology.Communities(ix)
	return s.communities
}

// Recorder returns a stats recorder rooted in the local cache, or nil when
// recording is unavailable (e.g. no writable cache directory).
func (s *Session) Recorder() *stats.Recorder {
	rec, err := stats.NewRecorder()
	if err != nil {
		return nil
	}
	return rec
}

// Record writes a stats entry tagged with the session identity. Recording is
// best-effort: failures (cache dir unwritable) are silently ignored.
func (s *Session) Record(op stats.Operation, source, model string, before, after int) {
	rec := s.Recorder()
	if rec == nil {
		return
	}
	_ = rec.Record(stats.Entry{
		Session:      s.Session,
		Operation:    op,
		Root:         s.Root,
		Source:       source,
		Model:        model,
		BeforeTokens: before,
		AfterTokens:  after,
	})
}
