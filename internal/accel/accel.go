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
	"sync"
	"sync/atomic"
	"time"
)

// DefaultCallTimeout bounds a single sidecar request. A wedged sidecar is
// killed and marked dead rather than blocking a tool call indefinitely.
const DefaultCallTimeout = 30 * time.Second

// Request is one NDJSON RPC frame sent to kern-accel.
type Request struct {
	ID    uint64    `json:"id"`
	Op    string    `json:"op"`
	Root  string    `json:"root,omitempty"`
	DB    string    `json:"db,omitempty"`
	Model string    `json:"model,omitempty"`
	Query []float32 `json:"query,omitempty"`
	TopK  int       `json:"top_k,omitempty"`
	Files []string  `json:"files,omitempty"`
	Texts []string  `json:"texts,omitempty"`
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

// Available reports whether a kern-accel binary is present on this host.
func Available() bool { return BinaryPath() != "" }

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
	mu      sync.Mutex
	in      io.WriteCloser
	out     *bufio.Reader
	cmd     *exec.Cmd
	seq     atomic.Uint64
	timeout time.Duration
	dead    bool
}

// NewPipeClient wraps an existing reader/writer pair for testing or custom transports.
func NewPipeClient(w io.WriteCloser, r io.Reader) *Client {
	return &Client{in: w, out: bufio.NewReader(r)}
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
	return &Client{in: stdin, out: bufio.NewReader(stdout), cmd: cmd}, nil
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
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dead {
		return nil, fmt.Errorf("accel: sidecar client is closed")
	}
	if req.ID == 0 {
		req.ID = c.seq.Add(1)
	}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		c.failLocked()
		return nil, err
	}

	type readResult struct {
		line []byte
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		line, rerr := c.out.ReadBytes('\n')
		ch <- readResult{line, rerr}
	}()

	timeout := c.timeout
	if timeout <= 0 {
		timeout = DefaultCallTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		c.failLocked()
		return nil, fmt.Errorf("accel: %s cancelled: %w", req.Op, ctx.Err())
	case <-timer.C:
		c.failLocked()
		return nil, fmt.Errorf("accel: %s timed out after %s", req.Op, timeout)
	case res := <-ch:
		if res.err != nil {
			c.failLocked()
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

// failLocked tears down a stuck sidecar: kill the process when spawned and
// mark the client dead. Caller must hold c.mu.
func (c *Client) failLocked() {
	c.dead = true
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	if c.in != nil {
		_ = c.in.Close()
	}
}

// Close closes the sidecar stdin and waits for process exit if spawned,
// killing the process if it does not exit promptly.
func (c *Client) Close() error {
	c.mu.Lock()
	c.dead = true
	in := c.in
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
		return shared, nil
	}
	c, err := Start()
	if err != nil {
		return nil, err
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
