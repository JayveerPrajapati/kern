// Package accel provides an optional bridge to the kern-accel Rust sidecar
// binary over line-delimited JSON stdio. When kern-accel is absent, callers
// fall back transparently to pure-Go implementations.
package accel

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/JayveerPrajapati/kern/internal/version"
)

// DefaultCallTimeout bounds a single sidecar request. A wedged sidecar is
// killed and marked dead rather than blocking a tool call indefinitely.
const DefaultCallTimeout = 30 * time.Second

// Request is one NDJSON RPC frame sent to kern-accel.
type Request struct {
	ID        uint64              `json:"id"`
	Op        string              `json:"op"`
	Root      string              `json:"root,omitempty"`
	DB        string              `json:"db,omitempty"`
	Model     string              `json:"model,omitempty"`
	Query     []float32           `json:"query,omitempty"`
	TopK      int                 `json:"top_k,omitempty"`
	Files     []string            `json:"files,omitempty"`
	Texts     []string            `json:"texts,omitempty"`
	Edges     []EffectEdge        `json:"edges,omitempty"`
	Sinks     map[string][]string `json:"sinks,omitempty"`
	SinceMs   uint64              `json:"since_ms,omitempty"`
	TextQuery string              `json:"text_query,omitempty"`
	Patterns  []string            `json:"patterns,omitempty"`
	Targets   []string            `json:"targets,omitempty"`
	MaxDepth  int                 `json:"max_depth,omitempty"`
}

// FileEntry is returned by dirty_files.
type FileEntry struct {
	Path    string `json:"path"`
	MtimeMs uint64 `json:"mtime_ms"`
	Size    uint64 `json:"size"`
}

// TextMatch is returned by search_text.
type TextMatch struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// SecPrefilterMatch is returned by sec_scan_prefilter.
type SecPrefilterMatch struct {
	Path  string `json:"path"`
	Lines []int  `json:"lines"`
}

// BlastOutput is returned by blast_radius.
type BlastOutput struct {
	Impacted    []string       `json:"impacted"`
	DepthByNode map[string]int `json:"depth_by_node"`
}

// CommunityOutput is returned by communities.
type CommunityOutput struct {
	Communities [][]string `json:"communities"`
}

// EffectEdge is one directed call edge for effect_propagate.
type EffectEdge struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Opaque bool   `json:"opaque,omitempty"`
}

// EffectOutput is the transitive effect propagation result from kern-accel.
type EffectOutput struct {
	Effects map[string][]string `json:"effects"`
	Traces  map[string]string   `json:"traces"`
}

// Response is one NDJSON RPC reply from kern-accel.
type Response struct {
	ID     uint64          `json:"id"`
	OK     bool            `json:"ok"`
	Error  string          `json:"error,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

// VecMatch is one vector-search hit returned by the sidecar.
type VecMatch struct {
	SymbolRowID int64   `json:"symbol_rowid"`
	Name        string  `json:"name"`
	File        string  `json:"file"`
	Line        int     `json:"line"`
	Score       float64 `json:"score"`
}

// IndexedSymbol is one declaration extracted by the sidecar indexer.
type IndexedSymbol struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Line     int    `json:"line"`
	End      int    `json:"end"`
	Receiver string `json:"receiver"`
	Language string `json:"language"`
}

// IndexedFile is the sidecar's per-file index delta.
type IndexedFile struct {
	Path    string          `json:"path"`
	Symbols []IndexedSymbol `json:"symbols"`
}

// BinaryPath locates kern-accel next to the running executable or on PATH.
func BinaryPath() string {
	name := "kern-accel"
	if runtime.GOOS == "windows" {
		name = "kern-accel.exe"
	}
	if exe, err := os.Executable(); err == nil {
		cand := filepath.Join(filepath.Dir(exe), name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}

// PingResult is the handshake payload returned by kern-accel's ping op.
type PingResult struct {
	Status  string `json:"status"`
	Engine  string `json:"engine"`
	Version string `json:"version"`
}

// Available reports whether a kern-accel binary is present on this host.
func Available() bool { return BinaryPath() != "" }

// RequireEnabled returns nil when kern-accel is explicitly disabled or present
// on disk, and an actionable error when the required sidecar is missing.
func RequireEnabled() error {
	if os.Getenv("KERN_ACCEL") == "0" || os.Getenv("KERN_ACCEL_DISABLE") == "1" {
		return nil
	}
	if BinaryPath() == "" {
		return fmt.Errorf("accel: kern-accel binary not found next to kern or on PATH — re-run install script or run 'make build' (set KERN_ACCEL=0 to bypass)")
	}
	return nil
}

// VerifyVersion checks that actual matches expected when expected is a tagged
// semver release (dev/commit builds skip strict equality).
func VerifyVersion(expected, actual string) error {
	exp := strings.TrimPrefix(strings.TrimSpace(expected), "v")
	act := strings.TrimPrefix(strings.TrimSpace(actual), "v")
	// Per SemVer 2.0.0, build metadata (+sha, +dirty, etc.) does not affect
	// version compatibility (Cargo's CARGO_PKG_VERSION omits it).
	if i := strings.IndexByte(exp, '+'); i >= 0 {
		exp = exp[:i]
	}
	if i := strings.IndexByte(act, '+'); i >= 0 {
		act = act[:i]
	}
	if exp == "" || exp == "dev" || strings.Contains(exp, "(dev)") || strings.Count(exp, ".") < 2 {
		return nil
	}
	if act == "" {
		return fmt.Errorf("accel: kern-accel did not report a version (expected %s) — re-run install script", expected)
	}
	if exp != act {
		return fmt.Errorf("accel: kern-accel version mismatch: expected %s, found %s — re-run install script or rebuild kern-accel", expected, actual)
	}
	return nil
}

// Enabled reports whether the accelerator should be used: the binary is
// present and not explicitly disabled via KERN_ACCEL=0 /
// KERN_ACCEL_DISABLE=1.
func Enabled() bool {
	if !Available() {
		return false
	}
	return os.Getenv("KERN_ACCEL") != "0" && os.Getenv("KERN_ACCEL_DISABLE") != "1"
}

// Client talks to a kern-accel process (or an in-memory io.Writer/io.Reader pair in tests).
type Client struct {
	mu        sync.Mutex
	rpcMu     sync.Mutex // serializes request/response turns on the stream
	in        io.WriteCloser
	out       *bufio.Reader
	outCloser io.Closer
	cmd       *exec.Cmd
	seq       atomic.Uint64
	timeout   time.Duration
	dead      bool
}

// NewPipeClient wraps an existing reader/writer pair for testing or custom transports.
func NewPipeClient(w io.WriteCloser, r io.Reader) *Client {
	var closer io.Closer
	if c, ok := r.(io.Closer); ok {
		closer = c
	}
	return &Client{in: w, out: bufio.NewReader(r), outCloser: closer}
}

// Start spawns BinaryPath() as a stdio sidecar.
func Start() (*Client, error) {
	bin := BinaryPath()
	if bin == "" {
		return nil, fmt.Errorf("accel: kern-accel binary not found")
	}
	cmd := exec.Command(bin)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &Client{in: stdin, out: bufio.NewReader(stdout), outCloser: stdout, cmd: cmd}, nil
}

// SetTimeout overrides the per-call response deadline on this client.
func (c *Client) SetTimeout(d time.Duration) {
	c.mu.Lock()
	c.timeout = d
	c.mu.Unlock()
}

// Call sends req and decodes the correlated NDJSON response using the
// client's configured timeout (DefaultCallTimeout when unset).
func (c *Client) Call(req Request) (*Response, error) {
	return c.CallContext(context.Background(), req)
}

// CallContext sends req and waits for its NDJSON response. On context
// cancellation or timeout the sidecar process is killed (when spawned) and
// the client is marked dead so later calls fail fast instead of hanging on a
// desynchronized stream.
func (c *Client) CallContext(ctx context.Context, req Request) (*Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.ID == 0 {
		req.ID = c.seq.Add(1)
	}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	// Serialize request/response turns, but do NOT hold c.mu while waiting
	// on the pipe: Close and concurrent state changes must still be able to
	// mark the client dead and tear down the sidecar.
	c.rpcMu.Lock()
	defer c.rpcMu.Unlock()

	c.mu.Lock()
	if c.dead {
		c.mu.Unlock()
		return nil, fmt.Errorf("accel: sidecar client is closed")
	}
	timeout := c.timeout
	in := c.in
	out := c.out
	c.mu.Unlock()
	if timeout <= 0 {
		timeout = DefaultCallTimeout
	}
	if in == nil || out == nil {
		c.markDead()
		return nil, fmt.Errorf("accel: sidecar transport is unavailable")
	}
	if _, err := in.Write(append(b, '\n')); err != nil {
		c.markDead()
		return nil, err
	}

	type readResult struct {
		line []byte
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		line, rerr := out.ReadBytes('\n')
		ch <- readResult{line, rerr}
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		c.markDead()
		return nil, fmt.Errorf("accel: %s cancelled: %w", req.Op, ctx.Err())
	case <-timer.C:
		c.markDead()
		return nil, fmt.Errorf("accel: %s timed out after %s", req.Op, timeout)
	case res := <-ch:
		if res.err != nil {
			c.markDead()
			return nil, res.err
		}
		var resp Response
		if err := json.Unmarshal(res.line, &resp); err != nil {
			return nil, err
		}
		if !resp.OK {
			return &resp, fmt.Errorf("accel: %s", resp.Error)
		}
		return &resp, nil
	}
}

// markDead tears down a stuck sidecar and marks the client dead. It also
// closes the stdout reader so a timed-out read goroutine is unblocked.
func (c *Client) markDead() {
	c.mu.Lock()
	c.failLocked()
	c.mu.Unlock()
}

// failLocked tears down a stuck sidecar: kill the process when spawned,
// close both pipe ends, and mark the client dead. Caller must hold c.mu.
func (c *Client) failLocked() {
	c.dead = true
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	if c.in != nil {
		_ = c.in.Close()
	}
	if c.outCloser != nil {
		_ = c.outCloser.Close()
	}
}

func (c *Client) isDead() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dead
}

// Close closes the sidecar stdin and waits for process exit if spawned,
// killing the process if it does not exit promptly.
func (c *Client) Close() error {
	c.mu.Lock()
	c.dead = true
	in := c.in
	out := c.outCloser
	cmd := c.cmd
	c.mu.Unlock()
	var err error
	if in != nil {
		err = in.Close()
	}
	if cmd != nil {
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			<-done
		}
	}
	if out != nil {
		_ = out.Close()
	}
	return err
}

// callAndDecode sends req and unmarshals the response result into out.
func (c *Client) callAndDecode(ctx context.Context, req Request, out any) error {
	resp, err := c.CallContext(ctx, req)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if len(resp.Result) == 0 {
		return fmt.Errorf("accel: %s returned empty result", req.Op)
	}
	if err := json.Unmarshal(resp.Result, out); err != nil {
		return fmt.Errorf("accel: decode %s result: %w", req.Op, err)
	}
	return nil
}

// Ping performs a versioned health handshake with the sidecar.
func (c *Client) Ping(ctx context.Context) (*PingResult, error) {
	var out PingResult
	if err := c.callAndDecode(ctx, Request{Op: "ping"}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// IndexDelta requests parallel symbol extraction for the given non-Go files
// under root. An empty files slice walks the root.
func (c *Client) IndexDelta(ctx context.Context, root, db string, files []string) ([]IndexedFile, error) {
	var out []IndexedFile
	err := c.callAndDecode(ctx, Request{Op: "index_delta", Root: root, DB: db, Files: files}, &out)
	return out, err
}

// EmbedBatch requests embeddings for texts from model. The sidecar returns
// one vector per input text.
func (c *Client) EmbedBatch(ctx context.Context, model string, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	var out [][]float32
	err := c.callAndDecode(ctx, Request{Op: "embed_batch", Model: model, Texts: texts}, &out)
	if err != nil {
		return nil, err
	}
	if len(out) != len(texts) {
		return nil, fmt.Errorf("accel: embed_batch returned %d vectors for %d texts", len(out), len(texts))
	}
	return out, nil
}

// VecSearch delegates int8 cosine vector search to the sidecar's SQLite pass.
func (c *Client) VecSearch(ctx context.Context, db, model string, query []float32, topK int) ([]VecMatch, error) {
	var out []VecMatch
	err := c.callAndDecode(ctx, Request{Op: "vec_search", DB: db, Model: model, Query: query, TopK: topK}, &out)
	return out, err
}

// ScanSecrets asks the sidecar to prefilter files containing secret patterns.
func (c *Client) ScanSecrets(ctx context.Context, root string, files []string) ([]string, error) {
	out := []string{}
	err := c.callAndDecode(ctx, Request{Op: "scan_pii", Root: root, Files: files}, &out)
	return out, err
}

var (
	sharedMu sync.Mutex
	shared   *Client
)

// sharedClient returns the lazily started process-wide sidecar client.
func sharedClient() (*Client, error) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if shared != nil {
		if !shared.isDead() {
			return shared, nil
		}
		_ = shared.Close()
		shared = nil
	}
	c, err := Start()
	if err != nil {
		return nil, err
	}
	if os.Getenv("KERN_ACCEL_SKIP_VERSION_CHECK") != "1" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		ping, perr := c.Ping(ctx)
		cancel()
		if perr != nil {
			_ = c.Close()
			return nil, perr
		}
		if verr := VerifyVersion(version.Version, ping.Version); verr != nil {
			_ = c.Close()
			return nil, verr
		}
	}
	shared = c
	return shared, nil
}

// CloseShared shuts down the process-wide sidecar client, if one was started.
func CloseShared() {
	sharedMu.Lock()
	c := shared
	shared = nil
	sharedMu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

// IndexDelta is the package-level convenience wrapper over the shared sidecar.
func IndexDelta(ctx context.Context, root, db string, files []string) ([]IndexedFile, error) {
	c, err := sharedClient()
	if err != nil {
		return nil, err
	}
	return c.IndexDelta(ctx, root, db, files)
}

// EmbedBatch is the package-level convenience wrapper over the shared sidecar.
func EmbedBatch(ctx context.Context, model string, texts []string) ([][]float32, error) {
	c, err := sharedClient()
	if err != nil {
		return nil, err
	}
	return c.EmbedBatch(ctx, model, texts)
}

// VecSearch is the package-level convenience wrapper over the shared sidecar.
func VecSearch(ctx context.Context, db, model string, query []float32, topK int) ([]VecMatch, error) {
	c, err := sharedClient()
	if err != nil {
		return nil, err
	}
	return c.VecSearch(ctx, db, model, query, topK)
}

// ScanSecrets is the package-level convenience wrapper over the shared sidecar.
func ScanSecrets(ctx context.Context, root string, files []string) ([]string, error) {
	c, err := sharedClient()
	if err != nil {
		return nil, err
	}
	return c.ScanSecrets(ctx, root, files)
}

// EffectPropagate computes transitive effects over call edges via kern-accel.
func EffectPropagate(ctx context.Context, edges []EffectEdge, sinks map[string][]string) (*EffectOutput, error) {
	c, err := sharedClient()
	if err != nil {
		return nil, err
	}
	var out EffectOutput
	if err := c.callAndDecode(ctx, Request{Op: "effect_propagate", Edges: edges, Sinks: sinks}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DirtyFiles walks root in parallel via kern-accel and returns files newer than sinceMs.
func DirtyFiles(ctx context.Context, root string, sinceMs uint64, files []string) ([]FileEntry, error) {
	c, err := sharedClient()
	if err != nil {
		return nil, err
	}
	var out []FileEntry
	if err := c.callAndDecode(ctx, Request{Op: "dirty_files", Root: root, SinceMs: sinceMs, Files: files}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SearchText performs a parallel Aho-Corasick text search via kern-accel.
func SearchText(ctx context.Context, root, query string, files []string, maxMatches int) ([]TextMatch, error) {
	c, err := sharedClient()
	if err != nil {
		return nil, err
	}
	var out []TextMatch
	if err := c.callAndDecode(ctx, Request{Op: "search_text", Root: root, TextQuery: query, Files: files, TopK: maxMatches}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SecScanPrefilter runs a parallel Aho-Corasick prefilter for security scanning.
func SecScanPrefilter(ctx context.Context, root string, files, patterns []string) ([]SecPrefilterMatch, error) {
	c, err := sharedClient()
	if err != nil {
		return nil, err
	}
	var out []SecPrefilterMatch
	if err := c.callAndDecode(ctx, Request{Op: "sec_scan_prefilter", Root: root, Files: files, Patterns: patterns}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// BlastRadius computes reverse-BFS impact via kern-accel's cached adjacency graph.
func BlastRadius(ctx context.Context, edges []EffectEdge, targets []string, maxDepth int) (*BlastOutput, error) {
	c, err := sharedClient()
	if err != nil {
		return nil, err
	}
	var out BlastOutput
	if err := c.callAndDecode(ctx, Request{Op: "blast_radius", Edges: edges, Targets: targets, MaxDepth: maxDepth}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Communities computes connected components via kern-accel's cached adjacency graph.
func Communities(ctx context.Context, edges []EffectEdge) (*CommunityOutput, error) {
	c, err := sharedClient()
	if err != nil {
		return nil, err
	}
	var out CommunityOutput
	if err := c.callAndDecode(ctx, Request{Op: "communities", Edges: edges}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
