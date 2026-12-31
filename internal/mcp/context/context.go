// Package context owns the context-family MCP tool bodies (kern_compact_file,
// kern_buddy, kern_onboard, kern_project_map, kern_pack, kern_fit_context) as
// plain functions. Compact and Onboard take a Hooks bundle (workspace roots
// + session index loading) injected by the mcp adapter; the rest are
// Server-independent.
package context

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JayveerPrajapati/kern/internal/accel"
	"github.com/JayveerPrajapati/kern/internal/brief"
	"github.com/JayveerPrajapati/kern/internal/clip"
	"github.com/JayveerPrajapati/kern/internal/code"
	kernctx "github.com/JayveerPrajapati/kern/internal/context"
	"github.com/JayveerPrajapati/kern/internal/fit"
	"github.com/JayveerPrajapati/kern/internal/fsutil"
	"github.com/JayveerPrajapati/kern/internal/index"
	"github.com/JayveerPrajapati/kern/internal/intel"
	"github.com/JayveerPrajapati/kern/internal/mcp/mcpargs"
	"github.com/JayveerPrajapati/kern/internal/pack"
	"github.com/JayveerPrajapati/kern/internal/verification"
)

// Hooks carries the kernel callbacks Compact and Onboard need: the workspace
// roots Compact consults to resolve a bare absolute path, and the session
// index loader Onboard uses to refresh the project index. Neither handler
// touches the service layer or platform cache, so no other hooks are needed.
type Hooks struct {
	LoadIndex func(ctx context.Context, root string) (*index.Index, error)
	Roots     func() []string
}

// Compact renders a symbolic summary of a source file (or the whole file with
// tier=full, signatures with tier=folded). A bare absolute path is resolved
// against the workspace roots so the file can be read without a root
// argument.
func Compact(ctx context.Context, h Hooks, args map[string]any) (string, error) {
	path := mcpargs.ArgString(args, "path")
	if path == "" {
		return "", fmt.Errorf("path is required")
	}
	root := mcpargs.ArgString(args, "root")
	if root == "" && filepath.IsAbs(path) {
		if cwd, err := os.Getwd(); err == nil && within(cwd, path) {
			root = cwd
		} else if h.Roots != nil {
			for _, r := range h.Roots() {
				if r != "/" && within(r, path) {
					root = r
					break
				}
			}
		}
	}
	abs, err := rootedPath(root, path)
	if err != nil {
		return "", err
	}
	// F5: never serve credential-shaped files to a connected agent. The
	// blocklist is conservative (fsutil.LooksLikeCredentialFile); the
	// operator can read the file directly, an agent cannot be trusted with
	// its contents even inside the workspace root.
	if fsutil.LooksLikeCredentialFile(abs) {
		return "", fmt.Errorf("refusing to read %s: credential-shaped filename %q — kern does not serve credential file contents to connected agents", path, filepath.Base(abs))
	}
	content, err := code.ReadFile(abs)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", path, err)
	}
	// The default tier preserves the historical behavior: a symbolic
	// summary. tier=full returns the whole file, tier=folded returns
	// signatures with bodies elided (each elision counts the removed
	// lines, so the agent can request the full file knowing what it
	// missed).
	tier := code.TierSummary
	if v := mcpargs.ArgString(args, "tier"); v != "" {
		t, terr := code.ParseTier(v)
		if terr != nil {
			return "", terr
		}
		tier = t
	}
	if mcpargs.ArgBool(args, "terse_code") || mcpargs.ArgBool(args, "terse") {
		content = kernctx.PruneCode(abs, content, true)
	}
	out := code.RenderTier(abs, content, tier)
	// The summary model returns "" for non-indexable input as the machine
	// "serve raw" signal. An agent calling this tool directly would see an
	// empty successful response, so explain it here (the CLI mirror keeps the
	// empty string for the interception fallback).
	if tier == code.TierSummary && strings.TrimSpace(out) == "" {
		out = code.NotIndexableNote(path, content)
	}
	return out, nil
}

// buddyWarmWG tracks Buddy's background index warms so callers that own the
// root's lifetime (tests, short-lived embedders) can join them via
// buddyWarmWG.Wait before tearing the root down — a warm that races its
// root's removal leaves the persist path writing into a half-deleted tree
// (sqlite disk-I/O error + a JSON-cache fallback that recreates .kern).
type buddyCacheEntry struct {
	stamp    string
	digest   string
	lastUsed time.Time
}

const maxBuddyCacheEntries = 8

var (
	buddyWarmWG     sync.WaitGroup
	buddyCacheMu    sync.RWMutex
	buddyCacheStore = map[string]buddyCacheEntry{}
)

// BuddyWarmWait blocks until all background index warms initiated by Buddy have completed.
func BuddyWarmWait() {
	buddyWarmWG.Wait()
}

func clipReflect(s string, max int) string {
	return clip.ClipReflect(s, max)
}

func buddyTreeStamp(root string) string {
	h := sha256.New()
	for _, rel := range []string{
		filepath.Join(".git", "HEAD"),
		filepath.Join(".git", "index"),
		filepath.Join(".kern", "index.sqlite"),
		filepath.Join(".kern", "config.json"),
	} {
		p := filepath.Join(root, rel)
		if info, err := os.Stat(p); err == nil {
			h.Write([]byte(rel))
			h.Write([]byte(strconv.FormatInt(info.ModTime().UnixNano(), 10)))
			h.Write([]byte(strconv.FormatInt(info.Size(), 10)))
		}
	}
	if accel.Enabled() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if files, err := accel.DirtyFiles(ctx, root, 0, nil); err == nil {
			h.Write([]byte("df:" + strconv.Itoa(len(files))))
		}
		cancel()
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Buddy builds a session digest for the root (index warm-up happens after
// building when missing/stale so there is zero SQLite contention). no_memory
// skips the digest's "Project memory" and "Recent session activity" sections.
func Buddy(ctx context.Context, args map[string]any) (string, error) {
	start := time.Now()
	root := mcpargs.ArgString(args, "root")
	if root == "" {
		cwd, _ := os.Getwd()
		root = cwd
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		absRoot = root
	}
	noMem := mcpargs.ArgBool(args, "no_memory")
	cacheKey := fmt.Sprintf("%s\x00%t", filepath.Clean(absRoot), noMem)
	stamp := buddyTreeStamp(absRoot)

	if os.Getenv("KERN_BUDDY_NO_CACHE") != "1" {
		buddyCacheMu.Lock()
		ent, ok := buddyCacheStore[cacheKey]
		if ok && ent.stamp == stamp && ent.digest != "" {
			ent.lastUsed = time.Now()
			buddyCacheStore[cacheKey] = ent
			buddyCacheMu.Unlock()
			return ent.digest + fmt.Sprintf("\ntimings: cache_hit=%s", time.Since(start).Round(time.Millisecond)), nil
		}
		buddyCacheMu.Unlock()
	}

	buildStart := time.Now()
	out, err := brief.BuildWithOptions(root, brief.Options{NoMemory: noMem})
	if err != nil {
		return "", err
	}
	buildDur := time.Since(buildStart).Round(time.Millisecond)

	// Warm in the background only AFTER BuildWithOptions finishes so we never
	// contend with BuildWithOptions on SQLite/disk I/O.
	if ix, ierr := index.Load(root); ierr != nil || ix == nil || ix.Stale() {
		buddyWarmWG.Add(1)
		go func() {
			defer buddyWarmWG.Done()
			if werr := brief.Warm(root); werr != nil {
				fmt.Fprintf(os.Stderr, "kern: buddy: could not warm index for %q: %v\n", clipReflect(root, 160), clipReflect(werr.Error(), 512))
			}
		}()
	}

	buddyCacheMu.Lock()
	if _, exists := buddyCacheStore[cacheKey]; !exists && len(buddyCacheStore) >= maxBuddyCacheEntries {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range buddyCacheStore {
			if oldestKey == "" || v.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.lastUsed
			}
		}
		if oldestKey != "" {
			delete(buddyCacheStore, oldestKey)
		}
	}
	buddyCacheStore[cacheKey] = buddyCacheEntry{stamp: buddyTreeStamp(absRoot), digest: out, lastUsed: time.Now()}
	buddyCacheMu.Unlock()

	return out + fmt.Sprintf("\ntimings: total=%s build=%s", time.Since(start).Round(time.Millisecond), buildDur), nil
}

// Onboard registers the root in the repo registry, refreshes its index and
// reports the AGENTS.md wiring status.
func Onboard(ctx context.Context, h Hooks, args map[string]any) (string, error) {
	root := mcpargs.ArgString(args, "root")
	if root == "" {
		root, _ = os.Getwd()
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}
	abs = filepath.Clean(abs)

	var lb strings.Builder

	// 1. Register the repo if not already present in the registry.
	registered := ""
	reg, rerr := intel.LoadRepos()
	if rerr != nil {
		registered = "error: " + rerr.Error()
	} else {
		already := false
		for _, r := range reg.Repos {
			if filepath.Clean(r.Root) == abs {
				already = true
				break
			}
		}
		if already {
			registered = "present"
		} else if aerr := reg.Add(abs, ""); aerr != nil {
			registered = "error: " + aerr.Error()
		} else if serr := reg.Save(); serr != nil {
			registered = "added (save error: " + serr.Error() + ")"
		} else {
			registered = "added"
		}
	}

	// 2. Ensure the index is built/refreshed (loadIndex auto-builds if
	// stale or missing — do NOT build manually here).
	indexed := ""
	timing := ""
	t0 := time.Now()
	prev, _ := index.Load(abs)
	ix, ierr := h.LoadIndex(ctx, abs)
	elapsed := time.Since(t0)
	if ierr != nil {
		indexed = "error: " + ierr.Error()
	} else {
		edges := 0
		for _, callees := range ix.Calls {
			edges += len(callees)
		}
		staleFiles := 0
		if prev == nil {
			staleFiles = len(ix.FileHashes)
		} else if ix.ReusedResults() > 0 {
			staleFiles = len(ix.FileHashes) - ix.ReusedResults()
		} else if prev.Stale() {
			staleFiles = len(ix.FileHashes)
		}
		indexed = fmt.Sprintf("%d symbols, %d call edges, %d files", len(ix.Symbols), edges, len(ix.FileHashes))
		timing = fmt.Sprintf("stale files: %d, rebuild: %.1fs", staleFiles, elapsed.Seconds())
	}

	// 3. AGENTS.md wiring, only if the file is missing. setup.Wire cannot
	// be called from the MCP package (internal/setup's tests import
	// internal/mcp, which would create an import cycle), so report the
	// missing file and direct the caller to `kern setup` / `kern onboard`.
	wired := ""
	if _, serr := os.Stat(filepath.Join(abs, "AGENTS.md")); errors.Is(serr, fs.ErrNotExist) {
		wired = "missing — run kern setup (or kern onboard) to write it"
	} else {
		wired = "present"
	}

	fmt.Fprintf(&lb, "root:       %s\n", abs)
	fmt.Fprintf(&lb, "registered: %s\n", registered)
	fmt.Fprintf(&lb, "indexed:    %s\n", indexed)
	if timing != "" {
		fmt.Fprintf(&lb, "timing:     %s\n", timing)
	}
	fmt.Fprintf(&lb, "AGENTS.md:  %s\n", wired)
	fmt.Fprintf(&lb, "next:       explore the repo with kern_explore / kern_graph, or run kern_buddy for a session digest\n")
	return lb.String(), nil
}

// ProjectMap renders the project file map, optionally capped at max_files.
func ProjectMap(ctx context.Context, args map[string]any) (string, error) {
	root, err := mcpargs.ArgRoot(args)
	if err != nil {
		return "", err
	}
	if root == "" {
		cwd, _ := os.Getwd()
		root = cwd
	}
	// Default to 0 (unlimited) so the full project map is returned; a
	// caller can still cap it with max_files. Previously hardcoded to 500,
	// which silently truncated repos larger than that (e.g. 758 files).
	maxFiles := 0
	if v := mcpargs.ArgString(args, "max_files"); v != "" {
		n, err := mcpargs.AtoiArg(v, maxFiles)
		if err != nil {
			return "", err
		}
		maxFiles = n
	}
	p, err := code.BuildProject(root, maxFiles, 200)
	if err != nil {
		return "", err
	}
	return p.Render(), nil
}

// Pack bundles a context pack: full source by default, tier=folded for
// signatures, graph=true for the call-graph snapshot.
func Pack(ctx context.Context, args map[string]any) (string, error) {
	root, err := mcpargs.ArgRoot(args)
	if err != nil {
		return "", err
	}
	if root == "" {
		cwd, _ := os.Getwd()
		root = cwd
	}
	opts := pack.Options{}
	if v := mcpargs.ArgString(args, "max_tokens"); v != "" {
		n, err := mcpargs.AtoiArg(v, opts.MaxTokens)
		if err != nil {
			return "", err
		}
		opts.MaxTokens = n
	} else {
		opts.MaxTokens = 8000
	}
	if v := mcpargs.ArgString(args, "instructions"); v != "" {
		opts.SkipInstructions = v == "false"
	}
	// Content tier: fold=true is shorthand for tier=folded. Default (no
	// args) packs full source, exactly as before.
	if mcpargs.ArgString(args, "fold") == "true" {
		opts.Tier = code.TierFolded
	} else if v := mcpargs.ArgString(args, "tier"); v != "" {
		t, err := code.ParseTier(v)
		if err != nil {
			return "", err
		}
		opts.Tier = t
	}
	// Graph mode: pack the call-graph snapshot (adjacency + signatures +
	// fingerprint) instead of file contents. symbol selects the subgraph;
	// an empty symbol packs the whole graph. symbol is ignored when
	// graph=false (files mode is unaffected, documented in the tool def).
	if mcpargs.ArgString(args, "graph") == "true" {
		opts.GraphSymbol = mcpargs.ArgString(args, "symbol")
		gb, err := pack.BuildGraph(root, opts)
		if err != nil {
			return "", err
		}
		return gb.Render(), nil
	}
	b, err := pack.Build(root, opts)
	if err != nil {
		return "", err
	}
	if mcpargs.ArgString(args, "format") == "json" {
		return b.JSON()
	}
	return b.Render(), nil
}

// FitContext fits a code context (files, symbols, query) into a token budget.
func FitContext(ctx context.Context, args map[string]any) (string, error) {
	root := mcpargs.ArgString(args, "root")
	if root == "" {
		cwd, _ := os.Getwd()
		root = cwd
	}
	maxTokens := 8000
	if v := mcpargs.ArgString(args, "max_tokens"); v != "" {
		if n, err := mcpargs.AtoiArg(v, maxTokens); err == nil {
			maxTokens = n
		}
	}
	var files []string
	if v := mcpargs.ArgString(args, "files"); v != "" {
		for _, f := range strings.Split(v, ",") {
			if trimmed := strings.TrimSpace(f); trimmed != "" {
				files = append(files, trimmed)
			}
		}
	}
	var symbols []string
	if v := mcpargs.ArgString(args, "symbols"); v != "" {
		for _, sym := range strings.Split(v, ",") {
			if trimmed := strings.TrimSpace(sym); trimmed != "" {
				symbols = append(symbols, trimmed)
			}
		}
	}
	query := mcpargs.ArgString(args, "query")

	res, err := fit.FitContext(ctx, fit.Request{
		Root:      root,
		MaxTokens: maxTokens,
		Files:     files,
		Symbols:   symbols,
		Query:     query,
	})
	if err != nil {
		return "", err
	}
	if mcpargs.ArgString(args, "format") == "json" {
		return res.RenderJSON(), nil
	}
	return res.Content, nil
}

// within reports whether child is parent or a descendant of parent. Unlike
// verification.WithinAbs it also rejects an absolute rel path (e.g. a different
// drive root on Windows). Mirrors the mcp adapter's helper so bare absolute
// paths resolve against workspace roots identically.
func within(parent, child string) bool {
	if !verification.WithinAbs(parent, child) {
		return false
	}
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return !filepath.IsAbs(rel)
}

// rootedPath resolves p for a file-reading tool. When root is given, the path
// must stay inside it (rejecting "..", absolute paths outside, and symlink
// escapes). A rootless call may only reference a path relative to the current
// working directory: an absolute path is rejected outright, since otherwise a
// caller could pass e.g. path=/etc/shadow and read any file on the system
// outside the confined workspace. Mirrors the mcp adapter's rootedPath.
func rootedPath(root, p string) (string, error) {
	return fsutil.RootedPath(root, p)
}

// withinRoot resolves file against root (absolute paths are used as-is) and
// requires the result to stay inside root, rejecting `..` escapes, absolute
// paths that point outside the project boundary, and symlink escapes (a
// symlink inside the project that points outside). It returns the resolved
// absolute path. Mirrors the mcp adapter's withinRoot.
func withinRoot(root, file string) (string, error) {
	return fsutil.WithinRoot(root, file)
}
