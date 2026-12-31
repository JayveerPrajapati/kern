// Package cache persists kern state on the local machine, outside any user
// workspace, so nothing generated is ever visible in a project.
//
// Lifecycle: dormant entries older than the archive threshold are gzipped
// to "<name>.json.gz" twins and stale ones are evicted by Maintain (gc.go).
// Readers stay transparent to that: Load falls back to the .gz twin, Exists
// reports either variant, and Store always keeps the active copy plain.
package cache

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// resolveCacheDir computes the kern cache root from the environment. It is
// extracted so the XDG/fallback resolution stays directly testable; Dir
// memoizes the result keyed on the env inputs, so a process whose environment
// is stable (the production case) resolves once, while tests that set
// XDG_CACHE_HOME/HOME per test still get the correct per-test root.
func resolveCacheDir() string {
	// KERN_CACHE_DIR is the explicit escape hatch for sandboxes and
	// restricted CI runners where ~/.cache is not writable. It wins over the
	// XDG/HOME resolution so an operator can point every cache write at a
	// repo-local or /tmp directory.
	if dir := strings.TrimSpace(os.Getenv("KERN_CACHE_DIR")); dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			return abs
		}
		return dir
	}
	base := os.Getenv("XDG_CACHE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "."
		}
		base = filepath.Join(home, ".cache")
	}
	return filepath.Join(base, "kern")
}

var (
	dirMu     sync.Mutex
	dirEnvKey string // "XDG_CACHE_HOME|HOME" the memoized dir was resolved for
	dirVal    string

	maintainMu      sync.Mutex
	maintainCond    = sync.NewCond(&maintainMu)
	maintainPending int
	maintainRunMu   sync.Mutex // serializes in-process MaintainOnce passes
)

// WaitForMaintain blocks until all outstanding async MaintainOnce background passes finish.
func WaitForMaintain() {
	maintainMu.Lock()
	for maintainPending > 0 {
		maintainCond.Wait()
	}
	maintainMu.Unlock()
}

// Dir returns the kern cache root, honouring XDG_CACHE_HOME. The root is
// memoized while the governing env vars are unchanged — every Path() call
// previously re-resolved env + home + joined the path. If a test or caller
// changes XDG_CACHE_HOME/HOME, the memo is invalidated and re-resolved.
func Dir() string {
	envKey := os.Getenv("XDG_CACHE_HOME") + "|" + os.Getenv("HOME") + "|" + os.Getenv("USERPROFILE") + "|" + os.Getenv("KERN_CACHE_DIR")
	dirMu.Lock()
	defer dirMu.Unlock()
	if dirVal == "" || dirEnvKey != envKey {
		dirVal = resolveCacheDir()
		dirEnvKey = envKey
	}
	return dirVal
}

// ReadOnly reports whether cache writes must be skipped
// (KERN_CACHE_READONLY=1). Reads still use Dir(), so a pre-populated cache
// remains usable on a read-only filesystem.
func ReadOnly() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("KERN_CACHE_READONLY"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// Writable probes the cache root for write access (create + remove a temp
// file). Callers that persist optional state use it to degrade to a warning
// instead of failing the whole command in a restricted sandbox.
func Writable() bool {
	if ReadOnly() {
		return false
	}
	dir := Dir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	file, err := os.CreateTemp(dir, ".write-probe-*")
	if err != nil {
		return false
	}
	name := file.Name()
	_ = file.Close()
	_ = os.Remove(name)
	return true
}

// Path returns an absolute path inside the cache root.
func Path(parts ...string) string {
	return filepath.Join(append([]string{Dir()}, parts...)...)
}

// Ensure creates the cache root (and any parents) if needed.
func Ensure() error {
	return os.MkdirAll(Dir(), 0o755)
}

// Hash returns the hex SHA-256 of a byte slice.
func Hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Store writes v as JSON under key. Keys are namespaced with a subdir.
func Store(key string, v any) error {
	if ReadOnly() || os.Getenv("KERN_READONLY") == "1" {
		return nil // read-path persistence suppressed for read-only sessions
	}
	// opportunistic GC of the data dir this key lives in (rate-limited to
	// once an hour by the .maintained-at marker); best-effort and async so a
	// due GC pass (recursive walk + gzip + trim) never blocks the write.
	if os.Getenv("KERN_CACHE_DISABLE_ASYNC_GC") != "1" {
		// Track pending passes with a mutex+cond instead of a WaitGroup so a
		// Store racing WaitForMaintain cannot trigger WaitGroup Add/Wait
		// misuse (and Wait cannot return while a pass is still being queued).
		maintainMu.Lock()
		maintainPending++
		maintainMu.Unlock()
		go func() {
			defer func() {
				maintainMu.Lock()
				maintainPending--
				if maintainPending == 0 {
					maintainCond.Broadcast()
				}
				maintainMu.Unlock()
			}()
			MaintainOnce(Path("data"))
		}()
	}
	if err := Ensure(); err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	path := Path("data", key+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := atomicWrite(path, data); err != nil {
		return err
	}
	// A dormant .gz twin must not outlive its freshly written plain active
	// copy; drop it so the twin is never the newer of the two.
	_ = os.Remove(path + ".gz")
	return nil
}

// atomicWrite writes data via a temp file + rename so a crash mid-write cannot
// truncate an existing entry into corrupt JSON.
func atomicWrite(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	for attempt := 0; attempt < 15; attempt++ {
		err = os.Rename(tmpName, path)
		if err == nil || runtime.GOOS != "windows" {
			return err
		}
		time.Sleep(time.Duration(attempt+1) * 2 * time.Millisecond)
	}
	return err
}

// Load reads JSON previously stored under key. Returns os.ErrNotExist if
// absent. If the plain file is missing but its gzip twin "<path>.json.gz"
// exists (archival), the twin is transparently decompressed.
func Load(key string, v any) error {
	path := Path("data", key+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// Fall back to the dormant gzip twin.
			data, err = gunzipFile(path + ".gz")
		}
		if err != nil {
			return err
		}
	}
	if err := json.Unmarshal(data, v); err != nil {
		// Self-heal: an unparseable entry would error on every Load
		// forever (Maintain/GC is age-based only). The cache is derived
		// data — drop the corrupt entry (best-effort, plain and .gz twin)
		// and report a miss so callers rebuild it.
		_ = Remove(key)
		return nil
	}
	return nil
}

// gunzipFile reads and decompresses a .gz file. Used to serve archived
// (dormant) cache entries transparently.
func gunzipFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer func() { _ = zr.Close() }()
	return io.ReadAll(zr)
}

// Exists reports whether a key is cached, either as a plain file or as a
// gzip-archived twin.
func Exists(key string) bool {
	path := Path("data", key+".json")
	if _, err := os.Stat(path); err == nil {
		return true
	}
	_, err := os.Stat(path + ".gz")
	return err == nil
}

// Remove deletes a cached entry: the plain file and any dormant gzip twin
// so an expired entry can never resurface from its archive. An absent
// key is a no-op (returns nil).
func Remove(key string) error {
	path := Path("data", key+".json")
	err := os.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if gzErr := os.Remove(path + ".gz"); gzErr != nil && !errors.Is(gzErr, fs.ErrNotExist) && err == nil {
		err = gzErr
	}
	return err
}
