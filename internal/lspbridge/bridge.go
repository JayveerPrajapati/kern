// Package lspbridge implements a zero-weight Language Server Protocol (LSP)
// client bridge. It connects over stdio to local language servers (such as
// gopls, pyright, vtsls, rust-analyzer, clangd, jdtls, etc.) to query exact
// compiler-grade type information, hover documentation, cross-file definitions,
// and references without bundling external compiler runtimes into kern.
package lspbridge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/JayveerPrajapati/kern/internal/fsutil"
)

// LanguageServerDef maps a language to candidate server commands.
type LanguageServerDef struct {
	Language string
	Commands [][]string
}

// DefaultServerRegistry maps file extensions and languages to known LSP server binaries.
var DefaultServerRegistry = map[string]LanguageServerDef{
	"go": {
		Language: "go",
		Commands: [][]string{{"gopls"}},
	},
	"python": {
		Language: "python",
		Commands: [][]string{
			{"pyright-langserver", "--stdio"},
			{"pylsp"},
			{"pyright"},
			{"jedi-language-server"},
		},
	},
	"typescript": {
		Language: "typescript",
		Commands: [][]string{
			{"vtsls", "--stdio"},
			{"typescript-language-server", "--stdio"},
		},
	},
	"javascript": {
		Language: "javascript",
		Commands: [][]string{
			{"vtsls", "--stdio"},
			{"typescript-language-server", "--stdio"},
		},
	},
	"rust": {
		Language: "rust",
		Commands: [][]string{{"rust-analyzer"}},
	},
	"c": {
		Language: "c",
		Commands: [][]string{{"clangd"}},
	},
	"cpp": {
		Language: "cpp",
		Commands: [][]string{{"clangd"}},
	},
	"java": {
		Language: "java",
		Commands: [][]string{{"jdtls"}},
	},
	"csharp": {
		Language: "csharp",
		Commands: [][]string{{"csharp-ls"}, {"OmniSharp"}},
	},
	"ruby": {
		Language: "ruby",
		Commands: [][]string{{"solargraph", "stdio"}},
	},
	"php": {
		Language: "php",
		Commands: [][]string{{"intelephense", "--stdio"}},
	},
	"json": {
		Language: "json",
		Commands: [][]string{{"vscode-json-language-server", "--stdio"}},
	},
	"yaml": {
		Language: "yaml",
		Commands: [][]string{{"yaml-language-server", "--stdio"}},
	},
	"bash": {
		Language: "bash",
		Commands: [][]string{{"bash-language-server", "start"}},
	},
}

// ExtToLanguage maps file extensions to language names.
var ExtToLanguage = map[string]string{
	".go":   "go",
	".py":   "python",
	".pyw":  "python",
	".ts":   "typescript",
	".tsx":  "typescript",
	".js":   "javascript",
	".jsx":  "javascript",
	".mjs":  "javascript",
	".cjs":  "javascript",
	".rs":   "rust",
	".c":    "c",
	".h":    "c",
	".cpp":  "cpp",
	".cxx":  "cpp",
	".cc":   "cpp",
	".hpp":  "cpp",
	".java": "java",
	".cs":   "csharp",
	".rb":   "ruby",
	".php":  "php",
	".json": "json",
	".yaml": "yaml",
	".yml":  "yaml",
	".sh":   "bash",
	".bash": "bash",
}

// DetectServer returns the best available language server command for the given file or language.
func DetectServer(fileOrLang string) (cmd []string, lang string, found bool) {
	ext := strings.ToLower(filepath.Ext(fileOrLang))
	if l, ok := ExtToLanguage[ext]; ok {
		lang = l
	} else if _, ok := DefaultServerRegistry[strings.ToLower(fileOrLang)]; ok {
		lang = strings.ToLower(fileOrLang)
	} else {
		lang = strings.ToLower(fileOrLang)
	}

	def, exists := DefaultServerRegistry[lang]
	if !exists {
		return nil, lang, false
	}

	for _, c := range def.Commands {
		if len(c) == 0 {
			continue
		}
		if _, err := exec.LookPath(c[0]); err == nil {
			return c, lang, true
		}
	}
	return nil, lang, false
}

// InstalledServers scans PATH and returns a list of detected, ready-to-use language servers.
func InstalledServers() map[string][]string {
	res := make(map[string][]string)
	for lang, def := range DefaultServerRegistry {
		for _, c := range def.Commands {
			if len(c) == 0 {
				continue
			}
			if p, err := exec.LookPath(c[0]); err == nil {
				res[lang] = append(res[lang], fmt.Sprintf("%s (%s)", strings.Join(c, " "), p))
			}
		}
	}
	return res
}

// Position is an LSP 0-based position.
type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// Range is an LSP 0-based range.
type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// Location represents a code location in a file.
type Location struct {
	URI   string `json:"uri"`
	File  string `json:"file,omitempty"`
	Line  int    `json:"line"` // 1-based for human convenience
	Col   int    `json:"col"`  // 1-based for human convenience
	Range Range  `json:"range"`
}

// HoverInfo holds type signature and documentation extracted from LSP hover.
type HoverInfo struct {
	Signature string `json:"signature,omitempty"`
	Doc       string `json:"doc,omitempty"`
	Raw       string `json:"raw"`
}

// SymbolInfo describes a document symbol.
type SymbolInfo struct {
	Name           string       `json:"name"`
	Kind           string       `json:"kind"`
	KindCode       int          `json:"kind_code"`
	Detail         string       `json:"detail,omitempty"`
	Range          Range        `json:"range"`
	SelectionRange Range        `json:"selection_range"`
	Children       []SymbolInfo `json:"children,omitempty"`
}

// QueryRequest specifies an LSP bridge query.
type QueryRequest struct {
	Root      string   `json:"root"`
	File      string   `json:"file"`
	Line      int      `json:"line"`                 // 1-based
	Column    int      `json:"column"`               // 1-based (optional, default 1)
	Action    string   `json:"action"`               // "definition", "hover", "references", "symbols", "servers"
	ServerCmd []string `json:"server_cmd,omitempty"` // optional custom command
}

// QueryResult encapsulates the query response.
type QueryResult struct {
	Action         string       `json:"action"`
	File           string       `json:"file,omitempty"`
	Language       string       `json:"language,omitempty"`
	LanguageServer string       `json:"language_server,omitempty"`
	Locations      []Location   `json:"locations,omitempty"`
	Hover          *HoverInfo   `json:"hover,omitempty"`
	Symbols        []SymbolInfo `json:"symbols,omitempty"`
	Available      any          `json:"available,omitempty"`
	Warning        string       `json:"warning,omitempty"`
	Error          string       `json:"error,omitempty"`
}

// Diagnostic is a normalized LSP diagnostic for a source file.
type Diagnostic struct {
	File     string `json:"file"`
	Line     int    `json:"line"`     // 1-indexed
	Col      int    `json:"col"`      // 1-indexed
	Severity int    `json:"severity"` // 1=Error, 2=Warning, 3=Info, 4=Hint
	Code     string `json:"code,omitempty"`
	Source   string `json:"source,omitempty"`
	Message  string `json:"message"`
}

// SeverityLabel returns a human-readable severity name.
func (d Diagnostic) SeverityLabel() string {
	switch d.Severity {
	case 1:
		return "error"
	case 2:
		return "warning"
	case 3:
		return "info"
	case 4:
		return "hint"
	default:
		return "error"
	}
}

const (
	maxOpenedFiles = 1024
	maxDiagFiles   = 512
)

type openedFile struct {
	version int
	modTime time.Time
	size    int64
}

// Client manages a long-lived connection to a local language server process over stdio.
type Client struct {
	root        string
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	stdout      io.ReadCloser
	reader      *bufio.Reader
	writeMu     sync.Mutex
	reqID       atomic.Int64
	pendingMu   sync.Mutex
	pending     map[int64]chan rpcResponse
	openedMu    sync.Mutex
	opened      map[string]openedFile // file -> version + content fingerprint
	diagMu      sync.RWMutex
	diags       map[string][]Diagnostic
	diagUpdated chan struct{}
	closing     atomic.Bool
	closed      atomic.Bool
	closeOnce   sync.Once
	closedCh    chan struct{}
}

// alive reports whether the client is neither closing nor closed.
func (c *Client) alive() bool {
	return c != nil && !c.closing.Load() && !c.closed.Load()
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int64           `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// StartClient spawns the language server process and completes initialize handshake.
func StartClient(ctx context.Context, root string, serverCmd []string) (*Client, error) {
	if len(serverCmd) == 0 {
		return nil, errors.New("empty server command")
	}

	absRoot, err := filepath.Abs(root)
	if err != nil {
		absRoot = root
	}

	cmd := exec.CommandContext(ctx, serverCmd[0], serverCmd[1:]...)
	cmd.Dir = absRoot
	// The LSP server inherits only a minimal environment (PATH/HOME/TMPDIR +
	// the Go toolchain vars when set) — never the full operator environment
	// (secrets). Same boundary internal/refactor and internal/mutation enforce
	// for spawned child processes.
	cmd.Env = fsutil.MinimalExecEnv()

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start %v: %w", serverCmd, err)
	}

	c := &Client{
		root:        absRoot,
		cmd:         cmd,
		stdin:       stdin,
		stdout:      stdout,
		reader:      bufio.NewReader(stdout),
		pending:     make(map[int64]chan rpcResponse),
		opened:      make(map[string]openedFile),
		diags:       make(map[string][]Diagnostic),
		diagUpdated: make(chan struct{}),
		closedCh:    make(chan struct{}),
	}

	go c.listen()

	// Perform initialize handshake
	initParams := map[string]any{
		"processId": os.Getpid(),
		"rootUri":   pathToURI(absRoot),
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"hover": map[string]any{
					"contentFormat": []string{"markdown", "plaintext"},
				},
				"definition": map[string]any{
					"linkSupport": true,
				},
				"references":     map[string]any{},
				"documentSymbol": map[string]any{"hierarchicalDocumentSymbolSupport": true},
			},
		},
		"workspaceFolders": []map[string]any{
			{
				"uri":  pathToURI(absRoot),
				"name": filepath.Base(absRoot),
			},
		},
	}

	var initResp json.RawMessage
	if err := c.Call(ctx, "initialize", initParams, &initResp); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("lsp initialize: %w", err)
	}

	_ = c.Notify("initialized", map[string]any{})
	return c, nil
}

// Call sends a JSON-RPC request and unmarshals the result.
func (c *Client) Call(ctx context.Context, method string, params any, result any) error {
	if c.closing.Load() || c.closed.Load() {
		return errors.New("lsp client closed")
	}
	return c.call(ctx, method, params, result)
}

// call is the internal request path used by Close during graceful shutdown.
func (c *Client) call(ctx context.Context, method string, params any, result any) error {
	if c.closed.Load() {
		return errors.New("lsp client closed")
	}

	id := c.reqID.Add(1)
	respCh := make(chan rpcResponse, 1)

	c.pendingMu.Lock()
	c.pending[id] = respCh
	c.pendingMu.Unlock()

	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
	}()

	req := rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}

	if err := c.send(req); err != nil {
		return err
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case resp, ok := <-respCh:
		if !ok {
			return errors.New("lsp server connection terminated")
		}
		if resp.Error != nil {
			return fmt.Errorf("lsp error %d: %s", resp.Error.Code, resp.Error.Message)
		}
		if result != nil && len(resp.Result) > 0 && string(resp.Result) != "null" {
			return json.Unmarshal(resp.Result, result)
		}
		return nil
	}
}

// Notify sends a JSON-RPC notification.
func (c *Client) Notify(method string, params any) error {
	if c.closing.Load() || c.closed.Load() {
		return errors.New("lsp client closed")
	}
	return c.notify(method, params)
}

func (c *Client) notify(method string, params any) error {
	if c.closed.Load() {
		return errors.New("lsp client closed")
	}
	notif := rpcNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}
	return c.send(notif)
}

func (c *Client) send(msg any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(data))
	if _, err := io.WriteString(c.stdin, header); err != nil {
		return err
	}
	if _, err := c.stdin.Write(data); err != nil {
		return err
	}
	return nil
}

func (c *Client) listen() {
	defer func() {
		// The stream is unusable: mark the client dead so the pool never
		// hands it out again, fail all in-flight requests, and reap the
		// language server process so it cannot linger as a zombie.
		c.closing.Store(true)
		c.closed.Store(true)
		c.pendingMu.Lock()
		for _, ch := range c.pending {
			close(ch)
		}
		c.pending = make(map[int64]chan rpcResponse)
		c.pendingMu.Unlock()
		if c.cmd != nil && c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
			_ = c.cmd.Wait()
		}
		if c.closedCh != nil {
			select {
			case <-c.closedCh:
			default:
				close(c.closedCh)
			}
		}
	}()

	for {
		msg, err := readLSPMessage(c.reader)
		if err != nil {
			return
		}

		var resp rpcResponse
		if err := json.Unmarshal(msg, &resp); err == nil && resp.ID != 0 {
			c.pendingMu.Lock()
			ch, ok := c.pending[resp.ID]
			c.pendingMu.Unlock()
			if ok {
				ch <- resp
			}
			continue
		}

		var notif struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(msg, &notif); err == nil && notif.Method == "textDocument/publishDiagnostics" {
			c.handlePublishDiagnostics(notif.Params)
		}
	}
}

type lspRawDiagnostic struct {
	Range struct {
		Start struct {
			Line      int `json:"line"`
			Character int `json:"character"`
		} `json:"start"`
	} `json:"range"`
	Severity int             `json:"severity"`
	Code     json.RawMessage `json:"code"`
	Source   string          `json:"source"`
	Message  string          `json:"message"`
}

func (c *Client) handlePublishDiagnostics(raw json.RawMessage) {
	var params struct {
		URI         string             `json:"uri"`
		Diagnostics []lspRawDiagnostic `json:"diagnostics"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.URI == "" {
		return
	}
	p := normalizeDiagPath(uriToPath(params.URI))
	out := make([]Diagnostic, 0, len(params.Diagnostics))
	for _, d := range params.Diagnostics {
		code := strings.Trim(string(d.Code), `"`)
		if code == "null" {
			code = ""
		}
		sev := d.Severity
		if sev == 0 {
			sev = 1
		}
		out = append(out, Diagnostic{
			File:     p,
			Line:     d.Range.Start.Line + 1,
			Col:      d.Range.Start.Character + 1,
			Severity: sev,
			Code:     code,
			Source:   d.Source,
			Message:  d.Message,
		})
	}
	c.diagMu.Lock()
	if c.diags == nil {
		c.diags = make(map[string][]Diagnostic)
	}
	if _, exists := c.diags[p]; !exists && len(c.diags) >= maxDiagFiles {
		for k := range c.diags {
			if k != p {
				delete(c.diags, k)
				break
			}
		}
	}
	c.diags[p] = out
	if c.diagUpdated != nil {
		close(c.diagUpdated)
	}
	c.diagUpdated = make(chan struct{})
	c.diagMu.Unlock()
}

func normalizeDiagPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if filepath.Separator == '\\' {
		p = strings.ToLower(p)
	}
	return p
}

// Diagnostics returns a copy of the latest cached diagnostics for filePath.
func (c *Client) Diagnostics(filePath string) []Diagnostic {
	if c == nil {
		return nil
	}
	key := normalizeDiagPath(filePath)
	c.diagMu.RLock()
	defer c.diagMu.RUnlock()
	src := c.diags[key]
	if len(src) == 0 {
		return nil
	}
	out := make([]Diagnostic, len(src))
	copy(out, src)
	return out
}

// AllDiagnostics returns a snapshot copy of all cached diagnostics keyed by file path.
func (c *Client) AllDiagnostics() map[string][]Diagnostic {
	if c == nil {
		return nil
	}
	c.diagMu.RLock()
	defer c.diagMu.RUnlock()
	out := make(map[string][]Diagnostic, len(c.diags))
	for k, v := range c.diags {
		cp := make([]Diagnostic, len(v))
		copy(cp, v)
		out[k] = cp
	}
	return out
}

// PullDiagnostics requests diagnostics via textDocument/diagnostic (LSP 3.17)
// and falls back to cached publishDiagnostics notifications.
func (c *Client) PullDiagnostics(ctx context.Context, filePath string) ([]Diagnostic, error) {
	if c == nil {
		return nil, errors.New("nil lsp client")
	}
	if err := c.EnsureDidOpen(filePath); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(filePath)
	if err != nil {
		abs = filePath
	}
	c.diagMu.RLock()
	ch := c.diagUpdated
	c.diagMu.RUnlock()

	var pullResp struct {
		Items []lspRawDiagnostic `json:"items"`
	}
	err = c.Call(ctx, "textDocument/diagnostic", map[string]any{
		"textDocument": map[string]any{
			"uri": pathToURI(abs),
		},
	}, &pullResp)
	if err == nil && len(pullResp.Items) > 0 {
		norm := normalizeDiagPath(abs)
		out := make([]Diagnostic, 0, len(pullResp.Items))
		for _, d := range pullResp.Items {
			code := strings.Trim(string(d.Code), `"`)
			if code == "null" {
				code = ""
			}
			sev := d.Severity
			if sev == 0 {
				sev = 1
			}
			out = append(out, Diagnostic{
				File:     norm,
				Line:     d.Range.Start.Line + 1,
				Col:      d.Range.Start.Character + 1,
				Severity: sev,
				Code:     code,
				Source:   d.Source,
				Message:  d.Message,
			})
		}
		return out, nil
	}
	if existing := c.Diagnostics(abs); len(existing) > 0 {
		return existing, nil
	}
	if ch != nil {
		timer := time.NewTimer(250 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ch:
		case <-timer.C:
		case <-ctx.Done():
		}
	}
	return c.Diagnostics(abs), nil
}

// EnsureDidOpen ensures the file is synchronized with the language server.
// An already-open file whose size or mtime changed is resent as a
// textDocument/didChange with an incremented version.
func (c *Client) EnsureDidOpen(filePath string) error {
	abs, err := filepath.Abs(filePath)
	if err != nil {
		abs = filePath
	}
	info, err := os.Stat(abs)
	if err != nil {
		return err
	}
	modTime, size := info.ModTime(), info.Size()

	c.openedMu.Lock()
	defer c.openedMu.Unlock()

	prev, isOpen := c.opened[abs]
	if isOpen && prev.modTime.Equal(modTime) && prev.size == size {
		return nil
	}

	content, err := os.ReadFile(abs)
	if err != nil {
		return err
	}

	if isOpen {
		version := prev.version + 1
		params := map[string]any{
			"textDocument": map[string]any{
				"uri":     pathToURI(abs),
				"version": version,
			},
			"contentChanges": []map[string]any{
				{"text": string(content)},
			},
		}
		if err := c.Notify("textDocument/didChange", params); err != nil {
			return err
		}
		c.opened[abs] = openedFile{version: version, modTime: modTime, size: size}
		return nil
	}

	ext := strings.ToLower(filepath.Ext(abs))
	langID := ExtToLanguage[ext]
	if langID == "" {
		langID = "plaintext"
	}

	params := map[string]any{
		"textDocument": map[string]any{
			"uri":        pathToURI(abs),
			"languageId": langID,
			"version":    1,
			"text":       string(content),
		},
	}

	if err := c.Notify("textDocument/didOpen", params); err != nil {
		return err
	}
	if len(c.opened) >= maxOpenedFiles {
		for k := range c.opened {
			if k != abs {
				delete(c.opened, k)
				break
			}
		}
	}
	c.opened[abs] = openedFile{version: 1, modTime: modTime, size: size}
	return nil
}

// Definition queries textDocument/definition.
func (c *Client) Definition(ctx context.Context, file string, line, col int) ([]Location, error) {
	if err := c.EnsureDidOpen(file); err != nil {
		return nil, err
	}

	abs, _ := filepath.Abs(file)
	params := map[string]any{
		"textDocument": map[string]any{
			"uri": pathToURI(abs),
		},
		"position": Position{
			Line:      max(0, line-1),
			Character: max(0, col-1),
		},
	}

	var raw json.RawMessage
	if err := c.Call(ctx, "textDocument/definition", params, &raw); err != nil {
		return nil, err
	}

	return parseLocations(raw, c.root)
}

// Hover queries textDocument/hover.
func (c *Client) Hover(ctx context.Context, file string, line, col int) (*HoverInfo, error) {
	if err := c.EnsureDidOpen(file); err != nil {
		return nil, err
	}

	abs, _ := filepath.Abs(file)
	params := map[string]any{
		"textDocument": map[string]any{
			"uri": pathToURI(abs),
		},
		"position": Position{
			Line:      max(0, line-1),
			Character: max(0, col-1),
		},
	}

	var raw struct {
		Contents any `json:"contents"`
	}
	if err := c.Call(ctx, "textDocument/hover", params, &raw); err != nil {
		return nil, err
	}

	if raw.Contents == nil {
		return nil, nil
	}

	return parseHover(raw.Contents), nil
}

// References queries textDocument/references.
func (c *Client) References(ctx context.Context, file string, line, col int) ([]Location, error) {
	if err := c.EnsureDidOpen(file); err != nil {
		return nil, err
	}

	abs, _ := filepath.Abs(file)
	params := map[string]any{
		"textDocument": map[string]any{
			"uri": pathToURI(abs),
		},
		"position": Position{
			Line:      max(0, line-1),
			Character: max(0, col-1),
		},
		"context": map[string]any{
			"includeDeclaration": true,
		},
	}

	var raw json.RawMessage
	if err := c.Call(ctx, "textDocument/references", params, &raw); err != nil {
		return nil, err
	}

	return parseLocations(raw, c.root)
}

// DocumentSymbols queries textDocument/documentSymbol.
func (c *Client) DocumentSymbols(ctx context.Context, file string) ([]SymbolInfo, error) {
	if err := c.EnsureDidOpen(file); err != nil {
		return nil, err
	}

	abs, _ := filepath.Abs(file)
	params := map[string]any{
		"textDocument": map[string]any{
			"uri": pathToURI(abs),
		},
	}

	var raw json.RawMessage
	if err := c.Call(ctx, "textDocument/documentSymbol", params, &raw); err != nil {
		return nil, err
	}

	return parseDocumentSymbols(raw)
}

// Close gracefully shuts down the language server. The listen goroutine owns
// cmd.Wait and marks the client closed/reaped; Close sends the LSP shutdown
// handshake first (using the internal call path so the closing flag does not
// block it), then waits briefly for the process to exit and kills it if not.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		c.closing.Store(true)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		if !c.closed.Load() {
			_ = c.call(ctx, "shutdown", nil, nil)
			_ = c.notify("exit", nil)
		}
		if c.stdin != nil {
			_ = c.stdin.Close()
		}

		if c.closedCh != nil {
			select {
			case <-c.closedCh:
				return
			case <-time.After(500 * time.Millisecond):
			}
			if c.cmd != nil && c.cmd.Process != nil {
				_ = c.cmd.Process.Kill()
			}
			if c.stdout != nil {
				_ = c.stdout.Close()
			}
			select {
			case <-c.closedCh:
			case <-time.After(500 * time.Millisecond):
			}
			return
		}
		if c.stdout != nil {
			_ = c.stdout.Close()
		}
	})
	return nil
}

const (
	poolMaxClients = 8
	poolIdleTTL    = 10 * time.Minute
	poolReapEvery  = time.Minute
)

type pooledClient struct {
	client   *Client
	lastUsed time.Time
}

// Pool maintains a bounded set of LSP clients per (root, command), reusing
// live clients and closing idle or dead ones.
type Pool struct {
	mu      sync.Mutex
	clients map[string]*pooledClient
	max     int
	idleTTL time.Duration
	once    sync.Once
}

// DefaultPool is the process-wide LSP client pool.
var DefaultPool = &Pool{
	clients: make(map[string]*pooledClient),
}

func (p *Pool) maxClients() int {
	if p.max > 0 {
		return p.max
	}
	return poolMaxClients
}

func (p *Pool) idleTTLVal() time.Duration {
	if p.idleTTL > 0 {
		return p.idleTTL
	}
	return poolIdleTTL
}

func (p *Pool) startReaper() {
	p.once.Do(func() {
		go func() {
			ticker := time.NewTicker(poolReapEvery)
			defer ticker.Stop()
			for now := range ticker.C {
				p.reapIdle(now)
			}
		}()
	})
}

func (p *Pool) reapIdle(now time.Time) {
	ttl := p.idleTTLVal()
	p.mu.Lock()
	var stale []*Client
	for key, e := range p.clients {
		if e == nil || !e.client.alive() || now.Sub(e.lastUsed) > ttl {
			if e != nil {
				stale = append(stale, e.client)
			}
			delete(p.clients, key)
		}
	}
	p.mu.Unlock()
	for _, c := range stale {
		if c != nil {
			_ = c.Close()
		}
	}
}

// GetOrStart retrieves an existing live client or starts a new one. The
// handshake runs outside the pool lock so one slow server cannot block other
// roots, and the pool stays bounded by evicting the least-recently-used entry.
func (p *Pool) GetOrStart(ctx context.Context, root string, cmd []string) (*Client, error) {
	p.startReaper()
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	key := fmt.Sprintf("%s::%s", root, strings.Join(cmd, " "))
	now := time.Now()

	p.mu.Lock()
	if p.clients == nil {
		p.clients = make(map[string]*pooledClient)
	}
	if e, ok := p.clients[key]; ok {
		if e != nil && e.client.alive() {
			e.lastUsed = now
			c := e.client
			p.mu.Unlock()
			return c, nil
		}
		delete(p.clients, key)
	}
	p.mu.Unlock()

	c, err := StartClient(ctx, root, cmd)
	if err != nil {
		return nil, err
	}

	var toClose []*Client
	p.mu.Lock()
	if p.clients == nil {
		p.clients = make(map[string]*pooledClient)
	}
	if e, ok := p.clients[key]; ok && e != nil && e.client.alive() {
		// Another goroutine started the same server while we handshook;
		// keep theirs and discard ours.
		toClose = append(toClose, c)
		e.lastUsed = now
		c = e.client
	} else {
		if len(p.clients) >= p.maxClients() {
			var evictKey string
			var oldest time.Time
			for k, e := range p.clients {
				if e == nil {
					evictKey = k
					continue
				}
				if evictKey == "" || e.lastUsed.Before(oldest) {
					evictKey, oldest = k, e.lastUsed
				}
			}
			if evictKey != "" {
				if e := p.clients[evictKey]; e != nil {
					toClose = append(toClose, e.client)
				}
				delete(p.clients, evictKey)
			}
		}
		p.clients[key] = &pooledClient{client: c, lastUsed: now}
	}
	p.mu.Unlock()

	for _, old := range toClose {
		if old != nil {
			_ = old.Close()
		}
	}
	return c, nil
}

// Query executes a high-level LSP query using auto-detected or explicit language servers.
func Query(ctx context.Context, req QueryRequest) (*QueryResult, error) {
	if req.Root == "" {
		req.Root = "."
	}
	if req.Column <= 0 {
		req.Column = 1
	}
	if req.Line <= 0 {
		req.Line = 1
	}

	action := strings.ToLower(req.Action)
	if action == "" {
		action = "definition"
	}

	if action == "servers" {
		return &QueryResult{
			Action:    "servers",
			Available: InstalledServers(),
		}, nil
	}

	var cmd []string
	var lang string
	if len(req.ServerCmd) > 0 {
		cmd = req.ServerCmd
		lang = "custom"
	} else {
		var found bool
		cmd, lang, found = DetectServer(req.File)
		if !found {
			return &QueryResult{
				Action:   action,
				File:     req.File,
				Language: lang,
				Warning:  fmt.Sprintf("No language server installed for %s (language: %s). Install language server (e.g. gopls, pyright, vtsls, rust-analyzer) for compiler-precision queries.", req.File, lang),
			}, nil
		}
	}

	client, err := DefaultPool.GetOrStart(ctx, req.Root, cmd)
	if err != nil {
		return &QueryResult{
			Action:         action,
			File:           req.File,
			Language:       lang,
			LanguageServer: strings.Join(cmd, " "),
			Error:          fmt.Sprintf("Failed to launch language server %v: %v", cmd, err),
		}, nil
	}

	res := &QueryResult{
		Action:         action,
		File:           req.File,
		Language:       lang,
		LanguageServer: strings.Join(cmd, " "),
	}

	switch action {
	case "definition":
		locs, err := client.Definition(ctx, req.File, req.Line, req.Column)
		if err != nil {
			res.Error = err.Error()
		} else {
			res.Locations = locs
		}
	case "hover":
		h, err := client.Hover(ctx, req.File, req.Line, req.Column)
		if err != nil {
			res.Error = err.Error()
		} else {
			res.Hover = h
		}
	case "references":
		locs, err := client.References(ctx, req.File, req.Line, req.Column)
		if err != nil {
			res.Error = err.Error()
		} else {
			res.Locations = locs
		}
	case "symbols", "document_symbols":
		syms, err := client.DocumentSymbols(ctx, req.File)
		if err != nil {
			res.Error = err.Error()
		} else {
			res.Symbols = syms
		}
	default:
		res.Error = fmt.Sprintf("unsupported LSP action %q (choose from: definition, hover, references, symbols, servers)", action)
	}

	return res, nil
}

// Helpers moved to locations.go and protocol.go
