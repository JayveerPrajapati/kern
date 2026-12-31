// Package sandbox runs a command against a snapshot-copy of a project and
// restores the tree when the command fails. This lets risky operations (agents,
// scripts, migrations) run safely: success keeps changes, non-zero exit rolls
// everything back exactly.
//
// This is rollback-on-failure, NOT isolation. Sandboxed commands run with the
// caller's full user privileges — they are not confined at the OS level, and
// the environment is only scrubbed of secret-named variables, not of the
// filesystem. Any write made OUTSIDE the snapshot root is never rolled back.
// Only changes inside root are reverted on a non-zero exit; treat the sandbox
// as an undo button for the project tree, not a security boundary.
//
// Stage-1 FS confinement (defense-in-depth, NOT a boundary): when
// KERN_SANDBOX_FS_CONFINEMENT is on (the default), reads are confined to an
// explicit allowlist (workspace, temp, toolchain/cache, and system runtime
// roots) on macOS by the Seatbelt profile, and on Linux by Landlock when the
// kernel supports it (the trampoline in internal/sandbox/landlock). Sensitive
// paths (~/.ssh, ~/.aws, ~/.gnupg, ~/.kube, ~/.netrc, cloud credentials) are
// additionally denied on top of the allowlist. KERN_SANDBOX_WRITE_CONFINEMENT (default on)
// additionally confines Linux writes to the workspace, temp and cache dirs.
// Where Landlock is unavailable the Linux behavior is unchanged
// (degrade-safe).
//
// Platform matrix — enforcement differs per OS (see runGuarded,
// netIsolationPrefix and internal/sandbox/landlock; internal/script mirrors
// it for `kern exec`):
//
//	Linux     mechanism: Landlock FS allowlist (kernel >= 5.13; ABI v2 >= 5.19
//	          +REFER, v3 >= 6.2 +TRUNCATE) via a re-exec trampoline, plus
//	          unshare user+net namespace for network egress.
//	          blocks: reads of sensitive paths (~/.ssh, ~/.aws, ~/.gnupg,
//	          ~/.kube, ~/.netrc); writes confined to workspace/temp/cache when
//	          KERN_SANDBOX_WRITE_CONFINEMENT is on (default); network egress
//	          denied (loopback only). Overrides: KERN_SANDBOX_FS_CONFINEMENT=0,
//	          KERN_SANDBOX_WRITE_CONFINEMENT=0, or the escape hatch
//	          KERN_ALLOW_UNISOLATED=1 / KERN_ALLOW_NET=1 (skips the whole wrap).
//	          Not seccomp: Landlock relies on PR_SET_NO_NEW_PRIVS, and a
//	          seccomp-filtered runner can break the trampoline. Landlock
//	          unavailable -> unchanged behavior (degrade-safe).
//	macOS     mechanism: Apple Seatbelt (sandbox-exec) — explicit read
//	          allowlist plus sensitive-path denies. Blocks: network egress except
//	          loopback (loopback bind requires RunOptions.AllowLoopbackBind), and
//	          reads outside workspace/temp/toolchain/cache/system roots.
//	          Overrides: KERN_SANDBOX_FS_CONFINEMENT=0
//	          or KERN_ALLOW_UNISOLATED=1 / KERN_ALLOW_NET=1. Nested runs
//	          (KERN_SANDBOX_ACTIVE=1) inherit the OUTER profile — a second
//	          sandbox-exec cannot apply.
//	Windows/  mechanism: none (no CLONE_NEWNET, no sandbox-exec). FAIL-CLOSED:
//	other     the run is refused with a clear platform-naming error unless the
//	          operator set the override (KERN_ALLOW_UNISOLATED=1 / KERN_ALLOW_NET=1;
//	          MCP kern_exec --no_isolate additionally needs KERN_ALLOW_NO_ISOLATE=1).
package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/JayveerPrajapati/kern/internal/fsutil"
	"github.com/JayveerPrajapati/kern/internal/governance"
	"github.com/JayveerPrajapati/kern/internal/index"
	"github.com/JayveerPrajapati/kern/internal/intel"
	"github.com/JayveerPrajapati/kern/internal/processgroup"
	"github.com/JayveerPrajapati/kern/internal/sandbox/landlock"
)

// maxSnapshotBytes is the default per-file snapshot cap (100 MiB): a file that
// would push the running snapshot total over this size is not copied into the
// snapshot. The cap prevents runaway copies from OOMing on huge generated
// files. It is configurable per-invocation via KERN_SANDBOX_MAX_SNAPSHOT_BYTES
// (see snapshotCap); files skipped for exceeding it are surfaced to callers
// via Snap.skippedOverCap and Result.SkippedFiles, never silently dropped.
const maxSnapshotBytes = 100 << 20

// snapshotCap returns the effective per-file snapshot size cap: the
// KERN_SANDBOX_MAX_SNAPSHOT_BYTES override when set (a plain byte count such
// as 500000000, or a suffixed size such as 500MB), else the default
// maxSnapshotBytes. An unparsable override logs a warning and falls back to
// the default rather than failing the snapshot.
func snapshotCap() int64 {
	if v := os.Getenv("KERN_SANDBOX_MAX_SNAPSHOT_BYTES"); v != "" {
		if n, err := parseByteSize(v); err == nil && n > 0 {
			return n
		}
		log.Printf("WARNING: invalid KERN_SANDBOX_MAX_SNAPSHOT_BYTES %q; using default snapshot cap of %d bytes", v, int64(maxSnapshotBytes))
	}
	return int64(maxSnapshotBytes)
}

// parseByteSize parses a byte size: a plain integer (bytes, e.g. "500000000")
// or a number with a unit suffix ("500MB", "2GB", "64KiB"; K/M/G are powers of
// 1024). Empty, non-numeric, and non-positive values are errors.
func parseByteSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty byte size")
	}
	up := strings.ToUpper(s)
	unit := int64(1)
	for _, suf := range []struct {
		suffix string
		mult   int64
	}{
		{"GIB", 1 << 30}, {"GB", 1 << 30}, {"G", 1 << 30},
		{"MIB", 1 << 20}, {"MB", 1 << 20}, {"M", 1 << 20},
		{"KIB", 1 << 10}, {"KB", 1 << 10}, {"K", 1 << 10},
	} {
		if strings.HasSuffix(up, suf.suffix) {
			unit = suf.mult
			up = strings.TrimSuffix(up, suf.suffix)
			break
		}
	}
	up = strings.TrimSpace(up)
	if up == "" {
		return 0, fmt.Errorf("missing numeric value in byte size %q", s)
	}
	n, err := strconv.ParseInt(up, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid byte size %q", s)
	}
	if n <= 0 {
		return 0, fmt.Errorf("byte size must be positive: %q", s)
	}
	if n > math.MaxInt64/unit {
		return 0, fmt.Errorf("byte size %q overflows: %d", s, n)
	}
	return n * unit, nil
}

// envAllowlist is the set of environment variables that are safe and useful
// for sandboxed build/test commands. Everything else (API keys, tokens,
// credentials) is stripped so a sandboxed command cannot read or exfiltrate
// the operator's secrets. Every allowlisted value is additionally scrubbed by
// sanitizeEnvValue before it reaches the sandbox: Go proxy/sumdb variables
// routinely carry credentialed URLs (https://user:token@proxy.corp/), which
// must never be handed to arbitrary sandboxed commands.
var envAllowlist = map[string]bool{
	"PATH":             true,
	"HOME":             true,
	"USER":             true,
	"LOGNAME":          true,
	"SHELL":            true,
	"LANG":             true,
	"LC_ALL":           true,
	"LC_CTYPE":         true,
	"TERM":             true,
	"TZ":               true,
	"TMPDIR":           true,
	"TMP":              true,
	"TEMP":             true,
	"LOCALAPPDATA":     true,
	"USERPROFILE":      true,
	"APPDATA":          true,
	"SYSTEMROOT":       true,
	"GOROOT":           true,
	"GOPATH":           true,
	"GOCACHE":          true,
	"GOMODCACHE":       true,
	"GOPROXY":          true,
	"GONOPROXY":        true,
	"GOSUMDB":          true,
	"GONOSUMDB":        true,
	"GOPRIVATE":        true,
	"GOTOOLCHAIN":      true,
	"GOFLAGS":          true,
	"CGO_ENABLED":      true,
	"CC":               true,
	"CXX":              true,
	"MAKEFLAGS":        true,
	"npm_config_cache": true,
	// Governance policy vars (the set governance.CheckExecCommand reads):
	// the operator's exec/tool/risk policy must behave identically under
	// `kern verify`'s sandboxed go build/test children and in an interactive
	// shell. A test fixture that shells out to `kern` (or git's machine-wide
	// pre-commit hook, which runs `kern verify --staged` from inside the
	// child) inherits this environment; stripping it would silently change
	// the machine's governance policy mid-run. None of these carry
	// credentials, so the secrets-hygiene rationale of the minimal allowlist
	// is unaffected.
	"KERN_ALLOW_EXEC": true,
	"KERN_TOOLS":      true,
	"KERN_BYPASS":     true,
	"KERN_ENFORCE":    true,
	"KERN_EXEC_RISK":  true,
}

// goURLEnvVars are allowlisted Go environment variables whose values are
// (possibly comma- or pipe-separated) lists of URLs. Corporate proxies
// routinely embed credentials in these — https://user:token@proxy.corp/ — so
// every list segment that parses as a URL with userinfo is stripped of that
// userinfo before the environment reaches a sandboxed command. Non-URL
// segments ("direct", "off", "!pattern", module path globs) pass through
// untouched.
var goURLEnvVars = map[string]bool{
	"GOPROXY":   true,
	"GONOPROXY": true,
	"GOSUMDB":   true,
	"GONOSUMDB": true,
}

// credentialedURLRe matches the userinfo portion of a URL that carries
// embedded credentials ("user:secret@" between "://" and the host). It is
// used to decide whether a plain (non-list) value — a path such as GOMODCACHE,
// module globs such as GOPRIVATE, or flags — needs scrubbing, so ordinary
// values are never rewritten.
var credentialedURLRe = regexp.MustCompile(`://[^/@\s]+@`)

// sanitizeEnvValue scrubs a single allowlisted environment variable's value
// before it is handed to a sandboxed command.
//
// URL-list variables (GOPROXY, GONOPROXY, GOSUMDB, GONOSUMDB) are split on
// ',' and '|' (GOPROXY supports "proxy1,direct,!internal", "off", and "="
// list forms); each segment that parses as a URL with userinfo has that
// userinfo removed (https://user:pass@host → https://host), and non-URL
// segments ("direct", "off", "!pattern", module globs) are left untouched.
//
// Every other allowlisted value (paths such as GOMODCACHE, patterns such as
// GOPRIVATE, flags) is returned byte-for-byte unchanged unless a credentialed
// URL is trivially detectable, in which case the embedded credentials are
// removed. This keeps plain values intact while still defending against
// credentials smuggled into non-list variables.
func sanitizeEnvValue(name, value string) string {
	if value == "" {
		return value
	}
	if goURLEnvVars[name] {
		return sanitizeEnvList(value, stripURLUserinfo)
	}
	return scrubEmbeddedCredentials(value)
}

// sanitizeEnvList applies fn to each ','- or '|'-separated segment of a Go
// env list value, preserving the original separators so the reassembled value
// differs from the input only where fn actually scrubbed something.
func sanitizeEnvList(value string, fn func(string) string) string {
	var b strings.Builder
	start := 0
	for i := 0; i < len(value); i++ {
		if value[i] == ',' || value[i] == '|' {
			b.WriteString(fn(value[start:i]))
			b.WriteByte(value[i])
			start = i + 1
		}
	}
	b.WriteString(fn(value[start:]))
	return b.String()
}

// stripURLUserinfo removes the userinfo from a single URL segment
// (https://user:secret@proxy.corp → https://proxy.corp). Segments that do not
// parse as URLs with a scheme and userinfo — "direct", "off", "!internal",
// "*.corp.example.com", bare "sum.golang.org" — are returned unchanged.
func stripURLUserinfo(seg string) string {
	seg = strings.TrimSpace(seg)
	if seg == "" {
		return seg
	}
	u, err := url.Parse(seg)
	if err != nil || u.Scheme == "" || u.User == nil {
		return seg
	}
	u.User = nil
	return u.String()
}

// scrubEmbeddedCredentials removes the userinfo from any credentialed URL
// found in a plain (non-list) value: GOMODCACHE paths, GOPRIVATE module globs,
// GOFLAGS, and so on. It is intentionally conservative — a value with no
// "scheme://user:pass@host" pattern is returned exactly as given, so ordinary
// paths and globs are never altered.
func scrubEmbeddedCredentials(value string) string {
	if !credentialedURLRe.MatchString(value) {
		return value
	}
	return credentialedURLRe.ReplaceAllString(value, "://")
}

// sanitizedEnv returns an environment containing only allowlisted vars from
// the operator's environment, with each value scrubbed by sanitizeEnvValue so
// credentials embedded in Go proxy/sumdb URLs (https://user:token@proxy.corp/)
// never reach sandboxed commands. All secrets, tokens, and API keys are
// dropped.
//
// HOME and GOPATH pass through intentionally — sandboxed builds need them to
// locate the Go module cache and build tools. This does not reopen the
// secret-file exposure: the Linux read-confinement (Landlock, added
// 2026-09-25) confines the sandboxed command's filesystem reads and closes
// HOME-relative secret-file reads (e.g. ~/.aws/credentials, ~/.ssh/id_rsa).
func sanitizedEnv() []string {
	src := os.Environ()
	out := make([]string, 0, len(src))
	for _, kv := range src {
		eq := strings.IndexByte(kv, '=')
		if eq < 0 {
			continue
		}
		if envAllowlist[kv[:eq]] {
			out = append(out, kv[:eq]+"="+sanitizeEnvValue(kv[:eq], kv[eq+1:]))
		}
	}
	return out
}

// SkipDirs are never copied into a snapshot.
var SkipDirs = map[string]bool{".git": true, ".hg": true, ".svn": true, "node_modules": true, "vendor": true, "dist": true, "build": true, "target": true, "out": true, ".gradle": true, ".venv": true, "venv": true, "__pypackages__": true, "__pycache__": true, ".next": true, ".turbo": true, ".kern": true, ".blueprint": true, "bin": true, "graphify-out": true, ".arena": true}

// Snap is a point-in-time copy of a tree used for rollback.
type Snap struct {
	root           string
	tmp            string
	files          []string
	skipped        map[string]bool        // pre-existing files not copied (size cap / read errors); never deleted on restore
	skippedOverCap []string               // relative paths skipped for exceeding the snapshot cap; surfaced to callers
	skippedSize    map[string]int64       // sizes (bytes) of skippedOverCap files at snapshot time, for post-run change detection
	modes          map[string]fs.FileMode // original permission bits of snapshotted files, restored on rollback
	dirs           map[string]bool        // relative paths of directories that existed at snapshot time
}

// Snapshot copies root into a temp directory and returns a Snap.
func Snapshot(root string) (*Snap, error) {
	// Best-effort orphan sweep, exactly once per process: a killed/crashed
	// process cannot run Snap.Cleanup / Worktree.Cleanup, so stale
	// kern-sandbox-* copies would accumulate in the system temp dir forever.
	// Sweep failures are logged and ignored — they must never break the
	// snapshot (see sandbox_sweep.go).
	sweepOnce.Do(sweepOrphanSandboxesOnce)
	tmp, err := os.MkdirTemp("", "kern-sandbox-*")
	if err != nil {
		return nil, err
	}
	s := &Snap{root: root, tmp: tmp, skipped: map[string]bool{}, skippedSize: map[string]int64{}, modes: map[string]fs.FileMode{}, dirs: map[string]bool{}}
	var bytes int64
	capBytes := snapshotCap()
	var walkErrs []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			// Record unreadable paths and keep walking; surface them after
			// the walk so a truncated copy never fails silently later.
			walkErrs = append(walkErrs, fmt.Sprintf("%s: %v", p, werr))
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			// Record the dir before possibly skipping it so rollback can tell
			// a pre-existing dir (never pruned) from a newly created one.
			s.dirs[rel] = true
			if SkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(tmp, rel), 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			s.skipped[rel] = true
			return nil
		}
		if bytes+info.Size() > capBytes {
			// Skip this file but keep walking: it is pre-existing, so a
			// rollback must never remove it. Skipping the rest of the dir
			// (fs.SkipDir) would silently exclude its other files too.
			// F7: files at or above the snapshot cap are not copied into the
			// snapshot, so if the sandboxed command MODIFIES or DELETES such a
			// file, rollback cannot restore its original contents. This gap is
			// surfaced, not silent: the file is recorded in skippedOverCap,
			// reported to the caller via Result.SkippedFiles, and Run refuses
			// to present a rollback as complete when one of these files
			// changed. The cap itself is configurable via
			// KERN_SANDBOX_MAX_SNAPSHOT_BYTES for repos with large generated
			// files; the 100 MiB default stays to bound memory and disk.
			s.skipped[rel] = true
			s.skippedOverCap = append(s.skippedOverCap, rel)
			s.skippedSize[rel] = info.Size()
			return nil
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			s.skipped[rel] = true
			return nil
		}
		bytes += int64(len(data))
		// Capture the original permission bits so a rollback can restore the
		// mode along with the content (writeAtomic writes via CreateTemp,
		// which always lands 0600; without the recorded mode every restored
		// file would come back 0600/0644 instead of its pre-run mode).
		s.modes[rel] = info.Mode()
		s.files = append(s.files, rel)
		return os.WriteFile(filepath.Join(tmp, rel), data, 0o644)
	})
	if err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	if len(walkErrs) > 0 {
		_ = os.RemoveAll(tmp)
		return nil, fmt.Errorf("snapshot copy incomplete: %d unreadable path(s), first: %s", len(walkErrs), walkErrs[0])
	}
	return s, nil
}

// changedSkipped returns the relative paths of files that were skipped at
// snapshot time for exceeding the cap and that the sandboxed command has since
// modified or deleted (detected by size change or disappearance). A rollback
// cannot restore these files — no copy is held — so Run surfaces them before
// restoring rather than silently presenting an incomplete rollback as a full
// one.
func (s *Snap) changedSkipped() []string {
	var changed []string
	for _, rel := range s.skippedOverCap {
		fi, err := os.Lstat(filepath.Join(s.root, rel))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				changed = append(changed, rel)
			}
			continue
		}
		if fi.Size() != s.skippedSize[rel] {
			changed = append(changed, rel)
		}
	}
	sort.Strings(changed)
	return changed
}

// Change is one entry of the sandbox impact manifest.
type Change struct {
	Path string `json:"path"` // relative to the sandbox root
	Kind string `json:"kind"` // "created" | "modified" | "deleted"
	Size int64  `json:"size"` // bytes (live file for created/modified; snapshot copy for deleted)
	Hash string `json:"hash"` // sha256 hex of the content (live for created/modified; snapshot copy for deleted)
}

// Manifest diffs the live tree against the snapshot: paths present in the
// snapshot but missing live are "deleted"; paths live but absent from the
// snapshot are "created"; paths in both with different content are
// "modified". Skipped (cap/read-error) paths are excluded from the entries —
// the returned summary line notes them separately. Sorted by Path.
func (s *Snap) Manifest() ([]Change, int) {
	if s == nil || s.tmp == "" {
		return nil, 0
	}
	// Hash every snapshotted file from the copy under s.tmp (the exact bytes
	// at snapshot time) so deleted files can still be described by content.
	snapshotHashes := make(map[string]string, len(s.files))
	for _, rel := range s.files {
		snapshotHashes[rel] = hashFile(filepath.Join(s.tmp, rel))
	}
	// Walk the live tree with the same ignore policy as Snapshot: SkipDirs are
	// never descended into and non-regular/skipped files are ignored, so a
	// rollback-visible file set is exactly what the manifest covers.
	live := make(map[string]bool, len(s.files))
	var changes []Change
	_ = filepath.WalkDir(s.root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		rel, rerr := filepath.Rel(s.root, p)
		if rerr != nil || rel == "." {
			return nil
		}
		if d.IsDir() {
			if SkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || s.skipped[rel] {
			return nil
		}
		live[rel] = true
		livePath := filepath.Join(s.root, rel)
		liveHash := hashFile(livePath)
		if snapshotHash, ok := snapshotHashes[rel]; ok {
			if liveHash != snapshotHash {
				changes = append(changes, Change{Path: rel, Kind: "modified", Size: fileSize(livePath), Hash: liveHash})
			}
		} else {
			changes = append(changes, Change{Path: rel, Kind: "created", Size: fileSize(livePath), Hash: liveHash})
		}
		return nil
	})
	// Deleted: present in the snapshot but gone from the live tree. Size and
	// hash come from the snapshot copy, which still holds the original bytes.
	for _, rel := range s.files {
		if live[rel] {
			continue
		}
		snapPath := filepath.Join(s.tmp, rel)
		changes = append(changes, Change{Path: rel, Kind: "deleted", Size: fileSize(snapPath), Hash: hashFile(snapPath)})
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	return changes, len(s.skippedOverCap)
}

// hashFile returns the lowercase hex sha256 of a file's contents, or "" if it
// cannot be read.
func hashFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// fileSize returns the size in bytes of path, or 0 when it cannot be stat'd.
func fileSize(path string) int64 {
	if fi, err := os.Lstat(path); err == nil {
		return fi.Size()
	}
	return 0
}

// Restore reverts the live tree to the snapshot: tracked files are copied
// back, files that did not exist in the snapshot are removed, and empty
// directories created since are pruned. Ignored dirs (e.g. .git) are never
// descended into or removed, so rollback can never touch VCS state.
// Each file is written via a temp file + rename so a failure cannot leave a
// half-written file, and the pass continues past individual failures so a
// transient error cannot leave the tree half-reverted. The first error is
// returned if anything could not be restored. A file that was skipped at
// snapshot time (over the snapshot cap — see snapshotCap — or a read error)
// and DELETED by the run cannot be restored; Restore reports it as a loud
// error naming the file and the cap so the data loss is not silent.
func (s *Snap) Restore() error {
	if s == nil || s.tmp == "" {
		return nil
	}
	var firstErr error
	record := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	existed := map[string]bool{}
	for _, f := range s.files {
		// Defense against path traversal: never restore a snapshot file whose
		// path escapes the snapshot root (Escape). Snapshot paths are produced
		// by walking the tree, but we treat them as untrusted before writing
		// them back into the live tree.
		if Escape(s.root, f) {
			record(fmt.Errorf("sandbox: refusing to restore path %q because it escapes the snapshot root", f))
			continue
		}
		existed[f] = true
		src := filepath.Join(s.tmp, f)
		dst := filepath.Join(s.root, f)
		data, err := os.ReadFile(src)
		if err != nil {
			record(err)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			record(err)
			continue
		}
		record(writeAtomic(dst, data))
		// Restore the file's pre-run permission bits: writeAtomic writes via a
		// 0600 temp file + rename, so without an explicit chmod every restored
		// file would come back 0600 — silently destroying executable scripts
		// and group/world-readable files across the tree (F25).
		if mode, ok := s.modes[f]; ok {
			record(os.Chmod(dst, mode))
		}
	}
	// Remove anything new under root that wasn't in the snapshot. Ignored
	// dirs are still skipped: their contents are not snapshotted, so deleting
	// them would destroy pre-existing state (or VCS data) we cannot restore.
	// Files skipped at snapshot time (size cap / read errors) are also never
	// removed: they pre-date the run, and rollback cannot restore them.
	_ = filepath.WalkDir(s.root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		rel, rerr := filepath.Rel(s.root, p)
		if rerr != nil || rel == "." {
			return nil
		}
		if d.IsDir() {
			if SkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !existed[rel] && !s.skipped[rel] {
			record(os.Remove(p))
		}
		return nil
	})
	// Prune empty directories the command created, deepest first. Directories
	// that existed at snapshot time are never removed even if now empty.
	var dirs []string
	_ = filepath.WalkDir(s.root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil || p == s.root {
			return nil
		}
		if d.IsDir() {
			if SkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			dirs = append(dirs, p)
		}
		return nil
	})
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	for _, dir := range dirs {
		rel, _ := filepath.Rel(s.root, dir)
		if s.dirs[rel] {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err == nil && len(entries) == 0 {
			record(os.Remove(dir))
		}
	}
	// Detect skipped files that the failed run DELETED. Files skipped at
	// snapshot time (size cap / read errors) have no backup copy, so a rollback
	// cannot restore them — but their loss must never be silent. If such a file
	// that existed at snapshot time is gone now, surface a loud error so the
	// operator knows data was lost rather than quietly proceeding.
	for rel := range s.skipped {
		if Escape(s.root, rel) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(s.root, rel)); errors.Is(err, fs.ErrNotExist) {
			record(fmt.Errorf("sandbox: file %q existed at snapshot time but was DELETED by the run and could not be restored (it was skipped at snapshot time because it exceeded the snapshot cap of %d bytes or could not be read); data may be lost", rel, snapshotCap()))
		}
	}
	return firstErr
}

// writeAtomic writes data to path via a same-directory temp file + rename, so
// readers never observe a partially written file and the write either lands
// fully or not at all. The temp file's default 0600 mode is preserved (the
// caller — Restore — re-applies the original file mode afterwards).
func writeAtomic(path string, data []byte) error {
	return fsutil.WriteFileAtomic(path, data, 0o600)
}

// Close removes the temp snapshot.
func (s *Snap) Close() {
	if s != nil && s.tmp != "" {
		_ = os.RemoveAll(s.tmp)
	}
}

// Tmp returns the temp snapshot directory.
func (s *Snap) Tmp() string {
	if s == nil {
		return ""
	}
	return s.tmp
}

// Result of a sandboxed run.
type Result struct {
	OK        bool
	ExitCode  int
	Output    string
	Err       error
	Duration  time.Duration
	Restored  bool
	Snapshots int // count of snapshot bytes copied (files)
	// SkippedFiles lists files that were not copied into the snapshot because
	// they exceeded the snapshot cap (KERN_SANDBOX_MAX_SNAPSHOT_BYTES, default
	// 100 MiB). Changes to these files cannot be rolled back, so callers should
	// treat them with care and raise the cap if they must be restore-protected.
	SkippedFiles []string
	// Manifest lists the per-file impact of the run (created/modified/deleted
	// vs the snapshot), computed after the command exits whether it succeeded
	// or failed. Empty when the run left the snapshotted tree unchanged.
	Manifest []Change
	// Network records the run's network posture — the network half of the
	// impact manifest. Zero-dependency builds cannot trace syscalls,
	// so it captures the enforced policy and any network failures visible
	// in the output, not per-connection attempts. Nil only when the run
	// never started (snapshot failure).
	Network *NetworkPolicy
}

// RunOptions carries optional per-run behavior knobs for RunWithOptions.
type RunOptions struct {
	// AllowLoopbackBind relaxes the darwin seatbelt profile to permit
	// binding/accepting on loopback — loopback IPs AND unix-domain sockets
	// (the relay's .kern/events.sock, MCP UDS transport) — matching what
	// the Linux netns wrap (lo up) already provides; verify-path test runs
	// only. External egress stays denied. The zero value keeps the profile
	// byte-identical.
	AllowLoopbackBind bool
	// WriteRoot opts into darwin filesystem WRITE confinement rooted at this
	// path: with it set, writes outside the root, the temp dir and the Go
	// build caches are DENIED by the seatbelt profile. Empty keeps
	// `(allow default)` semantics (the pre-2026-10-27 behavior). The MCP
	// kern_exec command path sets it to the resolved workdir so an
	// untrusted child can no longer write $HOME, /etc or another repo.
	WriteRoot string
	// StripGovernanceBypass drops the operator's break-glass vars
	// (KERN_BYPASS, KERN_ENFORCE) from the sandboxed child's environment.
	// The trusted internal consumers (kern verify / execution worktrees /
	// the git pre-commit hook, which shells out to `kern verify --staged`
	// from inside the child) must inherit the operator's governance policy
	// verbatim — stripping it would silently change the machine's policy
	// mid-run (pinned by TestSanitizedEnvPropagatesGovernanceVars). But the
	// user-facing arbitrary-command sandbox (`kern sandbox <cmd>`, MCP
	// kern_sandbox) runs UNTRUSTED host code; handing that code the bypass
	// would let it spawn an unguarded `kern`. RunGuarded sets this.
	StripGovernanceBypass bool
}

// RunWithOptions is Run with per-run options (see RunOptions). The zero
// RunOptions value behaves exactly like Run.
func RunWithOptions(parent context.Context, root string, cmdName string, args []string, timeout time.Duration, opts RunOptions) *Result {
	return runGuarded(parent, root, cmdName, args, timeout, false, opts)
}

// Run snapshots root, executes cmd in root, and restores the tree when the
// command exits non-zero (or errors/times out). On success the changes are
// kept and Restored stays false. parent cancels the run (and triggers a
// restore) when it is cancelled; a nil parent uses context.Background().
func Run(parent context.Context, root string, cmdName string, args []string, timeout time.Duration) *Result {
	return runGuarded(parent, root, cmdName, args, timeout, false, RunOptions{})
}

// RunGuarded is Run with the P2 pre-edit verdict gate: when the command
// succeeds but its impact manifest touches HIGH-risk files, the tree is
// restored unless force is set — fail-closed, mirroring the existing
// restore-on-failure contract. Only user-facing edges (CLI kern sandbox,
// MCP kern_sandbox) use it; internal automation (execution worktrees, the
// verification engine) keeps the ungated Run.
func RunGuarded(parent context.Context, root string, cmdName string, args []string, timeout time.Duration, force bool) *Result {
	return runGuarded(parent, root, cmdName, args, timeout, force, RunOptions{StripGovernanceBypass: true})
}

// RunGuardedWithOptions is RunGuarded with per-run options. The untrusted-user
// env stripping is forced on (the caller of the user-facing sandbox must never
// hand arbitrary code the governance bypass), and the caller may add a write
// contract (WriteRoot) or loopback relaxation.
func RunGuardedWithOptions(parent context.Context, root string, cmdName string, args []string, timeout time.Duration, force bool, opts RunOptions) *Result {
	opts.StripGovernanceBypass = true
	return runGuarded(parent, root, cmdName, args, timeout, force, opts)
}

// sandboxChildEnv returns the sanitized environment for a sandboxed command
// with the KERN_SANDBOX_ACTIVE marker appended: it tells a child process it
// is running inside an active kern sandbox, so tests that cannot nest
// another sandbox (sandbox-exec on macOS — the confinement tests) can skip
// instead of failing. Appended AFTER StripSecrets so the marker can never
// be scrubbed. Used by both child-env construction sites in runGuarded (the
// plain wrap path and the Landlock trampoline path).
//
// stripGovernanceBypass drops the operator's break-glass vars (KERN_BYPASS,
// KERN_ENFORCE) from the child environment: the trusted internal consumers
// (kern verify / execution worktrees) inherit the operator's governance
// policy verbatim for policy parity (pinned by
// TestSanitizedEnvPropagatesGovernanceVars), but the user-facing
// arbitrary-command sandbox runs UNTRUSTED host code and must not receive
// the bypass — RunGuarded sets the flag.
func sandboxChildEnv(stripGovernanceBypass bool) []string {
	env := governance.StripSecrets(sanitizedEnv(), governance.DefaultSecretFilter())
	if stripGovernanceBypass {
		out := make([]string, 0, len(env))
		for _, kv := range env {
			if strings.HasPrefix(kv, "KERN_BYPASS=") || strings.HasPrefix(kv, "KERN_ENFORCE=") {
				continue
			}
			out = append(out, kv)
		}
		env = out
	}
	return append(env, "KERN_SANDBOX_ACTIVE=1")
}

// inheritIsolationNote is prepended to a guarded run's output when the run
// inherits the outer kern sandbox's network isolation instead of applying its
// own wrap (KERN_SANDBOX_ACTIVE=1; a nested sandbox-exec cannot apply a second
// Seatbelt profile on macOS). Surfaced in the output so the inheritance is
// never silent, and so the verification engine's isolation-skip matcher —
// which keys on the "refusing to run unisolated" refusal text — can never
// mistake an inherited run for a refused one.
const inheritIsolationNote = "note: already inside an active kern sandbox (KERN_SANDBOX_ACTIVE=1); inheriting outer network isolation — not re-isolating\n"

func runGuarded(parent context.Context, root string, cmdName string, args []string, timeout time.Duration, force bool, opts RunOptions) *Result {
	if parent == nil {
		parent = context.Background()
	}
	res := &Result{}
	start := time.Now()
	// Governance fail-closed gate (same contract as `kern exec` /
	// internal/script): sandboxed commands run arbitrary host code and must
	// never silently degrade to full network egress. The snapshot sandbox
	// does not (and cannot) isolate the command's network, so on hosts
	// without network isolation the run is REFUSED unless the local operator
	// explicitly opted in via KERN_ALLOW_UNISOLATED=1 (or the pre-existing
	// alias KERN_ALLOW_NET=1). The gate mirrors internal/script's deny-by-
	// default egress gate; internal consumers (execution worktrees, the
	// verification engine, MCP kern_sandbox) surface res.Err verbatim, so
	// they fail closed with the same clear error instead of degrading.
	// Nested-sandbox inheritance (F-S1): when this process is ALREADY inside
	// an active kern sandbox — the `kern verify` dogfood path — a nested
	// sandbox-exec cannot apply a second Seatbelt profile (macOS), so the
	// availability probe above legitimately reports unavailable. The child is
	// however ALREADY isolated by the OUTER profile, so refusing would fail
	// closed against a threat that does not exist. When KERN_SANDBOX_ACTIVE=1
	// (injected into every guarded child by sandboxChildEnv; read here from
	// the current process env) the run INHERITS the outer isolation: it
	// proceeds WITHOUT a second wrap and says so in its output.
	//
	// SECURITY: the marker is child-visible env, trivially spoofable, and
	// identical in power to the existing KERN_ALLOW_UNISOLATED=1 env gate —
	// an attacker who can set it could equally set that gate, so inheriting
	// adds no privilege: it only converts refuse-and-skip into inherit-and-run
	// for contexts that are already under a kern sandbox profile. (Optional
	// darwin hardening: verify the parent really is seatbelted via
	// sandbox_check(2) before trusting the marker — deliberately not
	// implemented.)
	inheritedIsolation := false
	if !isolationProbe() && !netEscapeHatchSet() {
		if os.Getenv("KERN_SANDBOX_ACTIVE") == "1" {
			inheritedIsolation = true
		} else {
			res.Network = &NetworkPolicy{Isolated: false, NetnsAvail: false, AllowNetEnv: false}
			res.Err = fmt.Errorf("network isolation not available on this platform (%s); refusing to run unisolated (fail-closed)\n"+
				"  to override and run without network isolation, set: export KERN_ALLOW_UNISOLATED=1 (or KERN_ALLOW_NET=1)\n"+
				"  to enable network isolation on Linux, run: sysctl -w kernel.unprivileged_userns_clone=1 (or use a Linux VM/container)", goruntime.GOOS)
			res.Duration = time.Since(start)
			return res
		}
	}
	snap, err := Snapshot(root)
	if err != nil {
		res.Err = fmt.Errorf("snapshot: %w", err)
		res.Duration = time.Since(start)
		return res
	}
	defer snap.Close()
	res.Snapshots = len(snap.files)
	// Surface skipped (over-cap) files immediately so callers know upfront
	// which files are not restore-protected by this snapshot.
	res.SkippedFiles = snap.skippedOverCap
	// Pre-image for the P2 verdict gate, captured before exec (guarded runs
	// only): the success-path assessment must see the tree as it was, with
	// deleted symbols still indexed. A load failure skips the gate
	// (fail-open on infra); the network gate above already fails closed on
	// its own threat.
	var gateIx *index.Index
	if !force {
		if ix, ierr := intel.ReadIndex(root); ierr == nil {
			gateIx = ix
		}
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	// Network isolation (F-S1): the availability gate above used to probe
	// CAPABILITY and then run the command via plain exec — full egress on
	// stock macOS. The probe validates exactly this wrap, so when isolation
	// is available (and not explicitly opted out of), run the command behind
	// it: sandbox-exec's deny-network Seatbelt profile on darwin, unshare's
	// user+net namespace on Linux. processgroup.Set below makes the timeout
	// kill reach the whole wrapper tree.
	netIsolated := false
	fsConfined := false
	c := exec.CommandContext(ctx, cmdName, args...)
	// An inherited run (KERN_SANDBOX_ACTIVE) already sits under the OUTER
	// sandbox's profile: applying our own wrap is impossible nested — a
	// second sandbox-exec cannot apply another Seatbelt profile and dies
	// with "sandbox_apply: Operation not permitted" — and redundant, since
	// egress is already blocked by the outer profile. Skip the wrap; the
	// inherit note and the Inherited+Isolated stamp record the inherited
	// posture instead.
	if !netEscapeHatchSet() && !inheritedIsolation {
		if prefix, ok := netIsolationPrefix(opts.AllowLoopbackBind, opts.WriteRoot); ok {
			// Linux Stage-1 FS confinement (M3): when Landlock is available,
			// re-exec this binary as a trampoline that applies the allowlist
			// and then runs the SAME unshare -> sh -> target chain below.
			// Landlock is per-thread and cannot be dropped, so it must be
			// applied in a fresh child, never in this process.
			if goruntime.GOOS == "linux" && fsConfinementEnabled() && landlock.LandlockAvailable(prefix) {
				childEnv := sandboxChildEnv(opts.StripGovernanceBypass)
				if exe, err := os.Executable(); err == nil {
					absRoot := root
					if !filepath.IsAbs(absRoot) {
						if a, aerr := filepath.Abs(absRoot); aerr == nil {
							absRoot = a
						}
					}
					if spec, merr := landlock.ChildSpecJSON(absRoot, cmdName, args, childEnv, prefix); merr == nil {
						c = exec.CommandContext(ctx, exe)
						c.Env = append(childEnv, landlock.ChildSpecEnv+"="+spec)
						netIsolated, fsConfined = true, true
					}
				}
			}
			if !fsConfined {
				wrapped := append(append([]string{}, prefix[1:]...), cmdName)
				wrapped = append(wrapped, args...)
				c = exec.CommandContext(ctx, prefix[0], wrapped...)
				netIsolated = true
			}
		}
	}
	c.Dir = root
	// Sanitize the environment so sandboxed commands cannot read or exfiltrate
	// secrets (API keys, tokens) from the operator's environment. Only a
	// whitelist of build/locale-safe vars is passed through.
	// The allowlist already drops secrets; StripSecrets is defense-in-depth so
	// any future allowlist additions cannot reintroduce secret-named vars.
	// The Landlock trampoline above already carries the sanitized env (plus
	// its own marker), so it is only set here for the plain wrap path. Both
	// paths go through sandboxChildEnv, which appends the KERN_SANDBOX_ACTIVE
	// marker so children know they are inside an active kern sandbox.
	if !fsConfined {
		c.Env = sandboxChildEnv(opts.StripGovernanceBypass)
	}
	// Run the command in its own process group so that on timeout the whole
	// group (the command and any grandchildren it spawns) is killed, not just
	// the direct child.
	processgroup.Set(c)
	out, err := c.CombinedOutput()
	res.Output = string(out)
	// record the run's network posture alongside the FS manifest so
	// the impact audit covers the network half too. Isolated reflects the
	// actual wrap above (F-S1), not assessNetwork's static default.
	res.Network = assessNetwork(string(out))
	res.Network.Isolated = netIsolated
	res.Network.FSConfined = fsConfined
	res.Network.LoopbackBindAllowed = opts.AllowLoopbackBind
	if inheritedIsolation {
		// The child ran under the OUTER kern sandbox profile (Seatbelt on
		// darwin / Landlock+netns on Linux) — egress was blocked by
		// inheritance, not by our own wrap. Record it on the policy and
		// surface the note in the output (never silent).
		res.Network.Isolated = true
		res.Network.Inherited = true
		res.Output = inheritIsolationNote + res.Output
	}
	res.Duration = time.Since(start)
	if ctx.Err() == context.DeadlineExceeded || ctx.Err() == context.Canceled {
		// The context kill only reaches the direct child; kill the process
		// group so any grandchildren (e.g. a build spawning subprocesses) also
		// die and cannot linger or mutate the tree after a timeout.
		processgroup.Kill(c)
	}
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		res.ExitCode = -1 // signal-killed, not a clean exit
		res.Err = fmt.Errorf("timed out after %s", timeout)
	case ctx.Err() == context.Canceled:
		res.ExitCode = -1
		res.Err = fmt.Errorf("cancelled")
	case err != nil:
		if ee, ok := err.(*exec.ExitError); ok {
			res.ExitCode = ee.ExitCode()
		} else {
			res.Err = err
		}
	}
	// Compute the impact manifest (created/modified/deleted vs the snapshot)
	// before the restore decision: a failed run's changes are about to be
	// rolled back, but they must still be auditable via res.Manifest. The
	// skipped count is surfaced through res.SkippedFiles for the summary.
	var skippedCount int
	res.Manifest, skippedCount = snap.Manifest()
	if skippedCount > 0 {
		log.Printf("WARNING: %d file(s) exceeded the snapshot cap and are excluded from the impact manifest; audit trail may be incomplete before rollback", skippedCount)
	}
	if res.ExitCode != 0 || res.Err != nil {
		// F7: files that exceeded the snapshot cap were never copied into the
		// snapshot, so if the failed run modified or deleted one of them,
		// rollback cannot restore its original contents. Detect this BEFORE
		// restoring and surface it as an error (rather than failing late inside
		// Restore or silently presenting an incomplete rollback as a complete
		// one): the caller can then decide whether to keep the change or
		// restore the file manually.
		if changed := snap.changedSkipped(); len(changed) > 0 {
			res.Err = fmt.Errorf("cannot safely roll back: file(s) %q exceeded the snapshot cap of %d bytes and were modified or deleted by the run, so their original contents cannot be restored (raise KERN_SANDBOX_MAX_SNAPSHOT_BYTES and re-run to snapshot them, or restore manually)", strings.Join(changed, ", "), snapshotCap())
			res.OK = false
			res.Restored = false
			res.Duration = time.Since(start)
			return res
		}
		if rerr := snap.Restore(); rerr != nil {
			res.Err = fmt.Errorf("%v (restore also failed: %v)", res.Err, rerr)
		} else {
			res.Restored = true
		}
		res.OK = false
		res.Duration = time.Since(start)
		return res
	}
	// P2 verdict gate on the success path: a command that ran clean but
	// rewrote hub files keeps its changes only with sanction. Assessed
	// against the pre-run index (captured before exec): after the run,
	// modified files would re-parse and deleted files would vanish from
	// any fresh index, so only the pre-image sees the true blast radius.
	if !force && len(res.Manifest) > 0 && gateIx != nil {
		var paths []string
		for _, c := range res.Manifest {
			paths = append(paths, c.Path)
		}
		if msg := intel.AssessEditFiles(gateIx, paths).Refusal("sandbox keep"); msg != "" {
			if changed := snap.changedSkipped(); len(changed) > 0 {
				res.Err = fmt.Errorf("%s (additionally unrestorable: %q exceeded the snapshot cap, original contents unavailable)", msg, strings.Join(changed, ", "))
				res.OK = false
				res.Restored = false
				res.Duration = time.Since(start)
				return res
			}
			if rerr := snap.Restore(); rerr != nil {
				res.Err = fmt.Errorf("%s (restore also failed: %v)", msg, rerr)
			} else {
				res.Err = errors.New(msg)
			}
			res.OK = false
			res.Restored = true
			res.Duration = time.Since(start)
			return res
		}
	}
	res.OK = true
	res.Duration = time.Since(start)
	return res
}

// Escape checks a path stays within root (defense against traversal).
// root is resolved to an absolute path first, so the check is correct whether
// the caller passed "." (the runSandbox default), a relative path, or an
// absolute one. Without this normalization a relative root like "." makes
// every file appear to "escape" (filepath.Clean(".")+"./" never matches
// "go.mod"), which caused Restore to refuse every file and then delete the
// entire working tree — a critical data-loss bug.
//
// Both sides are symlink-resolved (nearest existing ancestor) before the
// prefix check, so a symlink created during a sandboxed run cannot point a
// restore path outside the snapshot root: lexical Clean + prefix matching
// alone would let "root/link" restore to the link's target anywhere on disk
// (e.g. root/link -> /etc), which the rollback would then happily write to.
func Escape(root, p string) bool {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		absRoot = filepath.Clean(root)
	}
	rootResolved := fsutil.EvalSymlinksNearest(absRoot)
	clean := fsutil.EvalSymlinksNearest(filepath.Join(absRoot, p))
	return !strings.HasPrefix(clean, rootResolved+string(filepath.Separator))
}
