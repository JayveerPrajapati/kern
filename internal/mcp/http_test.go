package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/JayveerPrajapati/kern/internal/config"
	"github.com/JayveerPrajapati/kern/internal/docsearch"
)

// ageRE matches the relative-age stamp ("built 3s ago") embedded in index
// provenance text. The stamp ticks between two RPCs, so tests comparing
// response text across calls must normalize it first.
var ageRE = regexp.MustCompile(`built \d+s ago`)

func newHTTPServer() *Server {
	// Exercises the production constructor path (newServerCore) so tests
	// cover the exact field set the HTTP transport serves with — svc,
	// allowlist, and samplingSlots included. The pre-fix hand-rolled literal
	// skipped them, panicking svc-backed tools and ignoring KERN_TOOLS.
	s := newServerCore("http")
	// Phase 4.2: model an already-initialized session (the -32002
	// pre-initialize gate is pinned by TestPreInitializeRequestsRejected in
	// server_test.go).
	s.initialized.Store(true)
	return s
}

func doHTTP(t *testing.T, s *Server, method, ctype, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("MCP-Protocol-Version", protocolVersion)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	s.handleHTTP(rr, req)
	return rr
}

func TestHandleHTTPGetNotAllowed(t *testing.T) {
	t.Parallel()
	rr := doHTTP(t, newHTTPServer(), http.MethodGet, "application/json", "", nil)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rr.Code)
	}
}

func TestHandleHTTPGetSSEUnsupported(t *testing.T) {
	t.Parallel()
	rr := doHTTP(t, newHTTPServer(), http.MethodGet, "text/event-stream", "", map[string]string{"Accept": "text/event-stream"})
	if rr.Code != http.StatusNotImplemented {
		t.Fatalf("expected 501 for SSE, got %d", rr.Code)
	}
}

func TestHandleHTTPBadContentType(t *testing.T) {
	t.Parallel()
	rr := doHTTP(t, newHTTPServer(), http.MethodPost, "text/plain", `{}`, nil)
	if rr.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415, got %d", rr.Code)
	}
}

func TestHandleHTTPParseError(t *testing.T) {
	t.Parallel()
	body := "not json"
	rr := doHTTP(t, newHTTPServer(), http.MethodPost, "application/json", body, nil)
	// N3 (2026-10-26 black-box audit): a body that is not even JSON is a
	// transport-level failure — HTTP 400 with the JSON-RPC parse error in
	// the body. Well-formed JSON-RPC protocol errors keep the 200 convention.
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 (JSON-RPC error in body), got %d", rr.Code)
	}
	var errResp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	e := errResp["error"].(map[string]any)
	if int(e["code"].(float64)) != -32700 {
		t.Fatalf("expected parse-error code, got %v", e["code"])
	}
}

// TestHandleHTTPParseErrorBeforeVersionGate pins the F10 ordering: a
// malformed body sent WITHOUT the MCP-Protocol-Version header must answer
// -32700, not a misleading 412 — the body cannot parse, so there is no
// version to negotiate. (A batch array — valid JSON, wrong shape — answers
// -32600 here, the same precedence.)
func TestHandleHTTPParseErrorBeforeVersionGate(t *testing.T) {
	t.Parallel()
	s := newHTTPServer()
	for name, tc := range map[string]struct {
		body  string
		code  int // JSON-RPC error code expected in the body
		httpS int // HTTP status expected
	}{
		"malformed": {"not json", -32700, http.StatusBadRequest}, // N3: not even JSON
		"batch":     {`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, -32600, http.StatusOK},
	} {
		rr := doHTTP(t, s, http.MethodPost, "application/json", tc.body, map[string]string{"MCP-Protocol-Version": ""})
		if rr.Code != tc.httpS {
			t.Fatalf("%s: expected HTTP %d, got %d", name, tc.httpS, rr.Code)
		}
		var resp map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s: unmarshal: %v", name, err)
		}
		e := resp["error"].(map[string]any)
		if int(e["code"].(float64)) != tc.code {
			t.Fatalf("%s: expected %d, got %+v", name, tc.code, resp)
		}
	}
}

func TestHandleHTTPSingleRequest(t *testing.T) {
	t.Parallel()
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`
	rr := doHTTP(t, newHTTPServer(), http.MethodPost, "application/json", body, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp["jsonrpc"] != "2.0" {
		t.Fatalf("bad jsonrpc: %v", resp)
	}
	res := resp["result"].(map[string]any)
	if res["protocolVersion"] != protocolVersion {
		t.Fatalf("bad protocolVersion: %v", res["protocolVersion"])
	}
}

func TestHandleHTTPBatchRequestRejected(t *testing.T) {
	t.Parallel()
	body := `[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","id":2,"method":"ping"}]`
	rr := doHTTP(t, newHTTPServer(), http.MethodPost, "application/json", body, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 (JSON-RPC error in body), got %d", rr.Code)
	}
	var resp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal batch error: %v", err)
	}
	e := resp["error"].(map[string]any)
	// A batch array is valid JSON with a wrong-typed envelope — an invalid
	// request (-32600), not a parse error (W1+W7, 2026-10-26 black-box audit).
	if int(e["code"].(float64)) != -32600 {
		t.Fatalf("expected -32600 for batch, got %+v", resp)
	}
}

// TestHandleHTTPWrongShapeIsInvalidRequest pins W1+W7 (2026-10-26 black-box
// audit): a body of valid JSON whose top level is not an object answers
// -32600 with a sanitized message — never a -32700 parse error.
func TestHandleHTTPWrongShapeIsInvalidRequest(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"number": `42`,
		"bool":   `true`,
		"string": `"hello"`,
	} {
		rr := doHTTP(t, newHTTPServer(), http.MethodPost, "application/json", body, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: expected 200 (JSON-RPC error in body), got %d", name, rr.Code)
		}
		var resp map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s: unmarshal: %v", name, err)
		}
		e := resp["error"].(map[string]any)
		if int(e["code"].(float64)) != -32600 {
			t.Fatalf("%s: expected -32600 for wrong-shape body, got %+v", name, resp)
		}
		if msg, _ := e["message"].(string); strings.Contains(msg, "rpcRequest") || strings.Contains(msg, "Go value") {
			t.Fatalf("%s: message leaks Go type names: %s", name, msg)
		}
	}
}

func TestHandleHTTPNotificationAcceptedNoBody(t *testing.T) {
	t.Parallel()
	body := `{"jsonrpc":"2.0","method":"notifications/initialized"}`
	rr := doHTTP(t, newHTTPServer(), http.MethodPost, "application/json", body, nil)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for notification, got %d", rr.Code)
	}
	if strings.TrimSpace(rr.Body.String()) != "" {
		t.Fatalf("notification body should be empty, got %q", rr.Body.String())
	}
}

func TestHandleHTTPUnknownMethod(t *testing.T) {
	t.Parallel()
	body := `{"jsonrpc":"2.0","id":3,"method":"bogus/method"}`
	rr := doHTTP(t, newHTTPServer(), http.MethodPost, "application/json", body, nil)
	var resp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	e := resp["error"].(map[string]any)
	if int(e["code"].(float64)) != -32601 {
		t.Fatalf("expected method-not-found, got %v", e)
	}
}

func TestHandleHTTPMissingProtocolVersion(t *testing.T) {
	t.Parallel()
	body := `{"jsonrpc":"2.0","id":5,"method":"initialize","params":{}}`
	rr := doHTTP(t, newHTTPServer(), http.MethodPost, "application/json", body, map[string]string{"MCP-Protocol-Version": ""})
	if rr.Code != http.StatusPreconditionFailed {
		t.Fatalf("expected 412 for missing protocol version, got %d", rr.Code)
	}
	if v := rr.Header().Get("MCP-Protocol-Version"); v != protocolVersion {
		t.Fatalf("expected MCP-Protocol-Version echoed, got %q", v)
	}
	if body := rr.Body.String(); !strings.Contains(body, "missing MCP-Protocol-Version header") {
		t.Fatalf("an absent header must answer the missing-header message (R4), got: %q", body)
	}
}

// TestHandleHTTPInitializeWithoutHeader pins the spec-conformant handshake: a
// client sends the FIRST request (initialize) with the version in the body
// params and no MCP-Protocol-Version header, and must be accepted (200 +
// serverInfo) instead of 412'd.
func TestHandleHTTPInitializeWithoutHeader(t *testing.T) {
	t.Parallel()
	body := `{"jsonrpc":"2.0","id":9,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`
	rr := doHTTP(t, newHTTPServer(), http.MethodPost, "application/json", body, map[string]string{"MCP-Protocol-Version": ""})
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for initialize without header, got %d: %s", rr.Code, rr.Body.String())
	}
	if v := rr.Header().Get("MCP-Protocol-Version"); v != "2025-06-18" {
		t.Fatalf("expected MCP-Protocol-Version echoed from body, got %q", v)
	}
	var resp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	res := resp["result"].(map[string]any)
	if res["protocolVersion"] != "2025-06-18" {
		t.Fatalf("bad negotiated protocolVersion: %v", res["protocolVersion"])
	}
	if _, ok := res["serverInfo"]; !ok {
		t.Fatalf("expected serverInfo in initialize result, got %+v", res)
	}
}

// TestHandleHTTPNonInitializeWithoutHeader: a non-initialize request without
// the MCP-Protocol-Version header has nothing to negotiate with and must still
// be rejected with 412.
func TestHandleHTTPNonInitializeWithoutHeader(t *testing.T) {
	t.Parallel()
	body := `{"jsonrpc":"2.0","id":10,"method":"tools/list"}`
	rr := doHTTP(t, newHTTPServer(), http.MethodPost, "application/json", body, map[string]string{"MCP-Protocol-Version": ""})
	if rr.Code != http.StatusPreconditionFailed {
		t.Fatalf("expected 412 for non-initialize without protocol version, got %d", rr.Code)
	}
	if v := rr.Header().Get("MCP-Protocol-Version"); v != protocolVersion {
		t.Fatalf("expected MCP-Protocol-Version echoed, got %q", v)
	}
	if body := rr.Body.String(); !strings.Contains(body, "missing MCP-Protocol-Version header") {
		t.Fatalf("an absent header must answer the missing-header message (R4), got: %q", body)
	}
}

func TestHandleHTTPBadProtocolVersion(t *testing.T) {
	t.Parallel()
	body := `{"jsonrpc":"2.0","id":6,"method":"initialize","params":{}}`
	rr := doHTTP(t, newHTTPServer(), http.MethodPost, "application/json", body, map[string]string{"MCP-Protocol-Version": "2030-01-01"})
	if rr.Code != http.StatusPreconditionFailed {
		t.Fatalf("expected 412 for wrong protocol version, got %d", rr.Code)
	}
	if body := rr.Body.String(); !strings.Contains(body, "unsupported MCP protocol version") {
		t.Fatalf("a present-but-unsupported header must answer the unsupported-version message (R4), got: %q", body)
	}
}

func TestHandleHTTPSLegacyProtocolVersionAccepted(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"2024-11-05", "2025-03-26"} {
		body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + v + `"}}`
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("MCP-Protocol-Version", v)
		rr := httptest.NewRecorder()
		newHTTPServer().handleHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200 for protocol version %s, got %d", v, rr.Code)
		}
		var resp map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal body: %v", err)
		}
		if got := resp["result"].(map[string]any)["protocolVersion"]; got != v {
			t.Fatalf("expected negotiated protocolVersion %s, got %v", v, got)
		}
	}
}

func TestHandleHTTPRemoteOriginRejected(t *testing.T) {
	t.Parallel()
	body := `{"jsonrpc":"2.0","id":7,"method":"initialize","params":{}}`
	rr := doHTTP(t, newHTTPServer(), http.MethodPost, "application/json", body, map[string]string{"Origin": "https://evil.example"})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for remote origin, got %d", rr.Code)
	}
}

func TestHandleHTTPSameHostOriginAllowed(t *testing.T) {
	t.Parallel()
	body := `{"jsonrpc":"2.0","id":8,"method":"ping"}`
	rr := doHTTP(t, newHTTPServer(), http.MethodPost, "application/json", body, map[string]string{"Origin": "http://127.0.0.1:5173"})
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for loopback origin, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestWriteHTTPErrorIsJSON(t *testing.T) {
	t.Parallel()
	rr := httptest.NewRecorder()
	writeHTTPError(rr, errorResponse(nil, -1, "boom"))
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("expected json content-type, got %q", ct)
	}
	if !strings.Contains(rr.Body.String(), "boom") {
		t.Fatalf("expected error body, got %q", rr.Body.String())
	}
	if !strings.HasSuffix(rr.Body.String(), "\n") {
		t.Fatal("expected trailing newline")
	}
}

func TestHandleHTTPOversizeBodyRejected(t *testing.T) {
	t.Parallel()
	// The handler limits reads to maxHTTPBodyBytes (16 MiB). A body smaller
	// than the limit must still succeed (smoke that the LimitReader path is
	// wired).
	big := `{"jsonrpc":"2.0","id":4,"method":"initialize","params":{}}`
	rr := doHTTP(t, newHTTPServer(), http.MethodPost, "application/json", big, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for small body, got %d", rr.Code)
	}
	// A body EXCEEDING the cap must be rejected with 413 Content Too Large
	// (F5, production-readiness audit 2026-10-17) — not silently truncated
	// into a misleading -32700 parse error.
	oversize := "{" + strings.Repeat("x", maxHTTPBodyBytes+1) + "}"
	rr = doHTTP(t, newHTTPServer(), http.MethodPost, "application/json", oversize, nil)
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversize body, got %d (body: %.120s)", rr.Code, rr.Body.String())
	}
}

func TestHandleHTTPDocFetchEndToEnd(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("KERN_ALLOW_LOOPBACK_FETCH", "1")
	doc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html><head><title>React Hooks</title></head><body><h1>useState</h1><p>useState manages component state in function components.</p></body></html>")
	}))
	defer doc.Close()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "local.md"), []byte("local project notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The root passed to kern_doc (action=fetch) lives outside the process
	// cwd, so the server's workspace must be extended to include it
	// (confinement). The KERN_MCP_ROOTS gate must be aligned with the same
	// root (it fails closed to the process cwd when unset).
	t.Setenv("KERN_ROOTS", root)
	t.Setenv("KERN_MCP_ROOTS", root)

	args, _ := json.Marshal(map[string]any{"action": "fetch", "url": doc.URL, "root": root, "name": "react"})
	body := `{"jsonrpc":"2.0","id":99,"method":"tools/call","params":{"name":"kern_doc","arguments":` + string(args) + `}}`
	rr := doHTTP(t, newHTTPServer(), http.MethodPost, "application/json", body, map[string]string{"Origin": "http://localhost:5173"})
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	text, isErr := toolResultText(t, resp)
	if isErr {
		t.Fatalf("isError result: %s", text)
	}
	if !strings.Contains(text, "React Hooks") || !strings.Contains(text, "useState") {
		t.Fatalf("expected fetched page in result, got: %s", text)
	}
	ix := docsearch.Load(root)
	if ix == nil {
		t.Fatal("index not persisted after HTTP fetch")
	}
	found := false
	for _, d := range ix.Docs {
		if d.Chunk.File == "fetch/react.md" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("fetch/react.md missing from persisted index")
	}
}

// TestHandleHTTPIndexToolNoPanic is a regression test for the HTTP transport
// panic where an index-loading tool call crashed with "assignment to entry in
// nil map" in Server.commit (s.commits was nil because the HTTP constructor
// omitted it). Driving an index tool over HTTP must return a valid result with
// no panic.
func TestHandleHTTPIndexToolNoPanic(t *testing.T) {
	if testing.Short() {
		t.Skip("builds full index; skipped with -short")
	}
	root := fixtureRoot(t)
	// Point the workspace at a real repo so kern_search loads an index, and
	// align the KERN_MCP_ROOTS gate with the same root (the gate fails closed
	// to the process cwd when unset).
	t.Setenv("KERN_ROOTS", root)
	t.Setenv("KERN_MCP_ROOTS", root)
	s := newHTTPServer()

	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kern_search","arguments":{"root":` + strconv.Quote(root) + `,"query":"NewServer","limit":1}}}`
	rr := doHTTP(t, s, http.MethodPost, "application/json", body, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (body: %s)", rr.Code, rr.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v (raw: %s)", err, rr.Body.String())
	}
	if _, isErr := toolResultText(t, resp); isErr {
		t.Fatalf("index tool over HTTP returned an error result: %s", rr.Body.String())
	}
	// The structured provenance must include a commit (this exact path
	// panicked). The one-line text stamp is omitted for a fully-fresh
	// in-sync git fixture (QA 2026-10-19), so assert on the envelope field.
	res := resp["result"].(map[string]any)
	prov, _ := res["provenance"].(map[string]any)
	idx, _ := prov["index"].(map[string]any)
	if commit, _ := idx["git_commit"].(string); commit == "" {
		t.Fatalf("expected provenance commit stamp, got: %s", rr.Body.String())
	}
}

// TestDaemonModeServesMultipleClients (C5 daemon mode): one long-lived
// MCP-over-HTTP daemon serves N clients with ONE shared in-memory index —
// the "10 agents, one repo: the index updates once, memory stays flat"
// story. Two clients initialize and call kern_search against the same daemon
// process and receive consistent results from the same session.
func TestDaemonModeServesMultipleClients(t *testing.T) {
	// The served ledger (B1) keys on agent_id|task and cannot distinguish
	// two anonymous clients of one daemon server — client B's identical
	// search would be answered with the session pointer instead of the
	// shared-index payload this test pins. The shared-index contract is
	// exercised with the session-dedup layer off.
	t.Setenv("KERN_SERVED_LEDGER", "0")
	root := mcpProject(t)
	// The daemon's confinement gate fails closed to the process cwd; scope it
	// to the fixture so the daemon is allowed to serve its own workspace. The
	// config package caches per-root values (a prior test may have cached the
	// unset env), so Reset is required to pick the env up.
	t.Setenv("KERN_MCP_ROOTS", root)
	t.Setenv("KERN_ROOTS", root) // the daemon's workspace: it serves ITS repo
	config.Reset()

	// Bind a free loopback port ONCE and hand the listener to the daemon.
	// (The listen-close-rebind pattern races under parallel -race runs: the
	// OS reuses the just-freed port for another test's server.)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }() // error-return path: ownership reverts
	addr := ln.Addr().String()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = ServeHTTPContextWithTLSOn(ctx, ln, nil) }() // daemon lives with the test

	client := &http.Client{Timeout: 2 * time.Second}
	// Wait for readiness.
	deadline := time.Now().Add(15 * time.Second)
	for {
		resp, err := client.Get("http://" + addr + "/health")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon never became ready")
		}
		time.Sleep(50 * time.Millisecond)
	}

	rpc := func(id int, method, params string) map[string]any {
		t.Helper()
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":{%s}}`, id, method, params)
		req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", "2025-06-18")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("rpc %d %s: %v", id, method, err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("rpc %d %s: status %d: %s", id, method, resp.StatusCode, raw)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("rpc %d %s: decode: %v (%s)", id, method, err, raw)
		}
		if e, ok := out["error"].(map[string]any); ok {
			t.Fatalf("rpc %d %s error: %v", id, method, e)
		}
		return out
	}

	// Two clients initialize against the same daemon.
	for _, id := range []int{1, 2} {
		res := rpc(id, "initialize", `"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"daemon-test-client"}`)
		_ = res
	}

	// Both call kern_search on the shared index; results must agree.
	params := fmt.Sprintf(`"name":"kern_search","arguments":{"query":"Greet","root":%q}`, root)
	outA := rpc(3, "tools/call", params)
	outB := rpc(4, "tools/call", params)
	textA := outA["result"].(map[string]any)["content"]
	textB := outB["result"].(map[string]any)["content"]
	if !strings.Contains(fmt.Sprint(textA), "Greet") {
		t.Fatalf("client A search did not find Greet: %v", textA)
	}
	// The shared index is provenance-stamped with a RELATIVE age ("built
	// 0s ago") that ticks between the two RPCs; comparing raw text makes
	// the assertion flake whenever the calls straddle a second boundary.
	// Normalize the age before comparing so the check asserts what it
	// means to: both clients see the same shared index (same symbols,
	// counts, commit), not the same rendering instant.
	norm := func(v any) string {
		return ageRE.ReplaceAllString(fmt.Sprint(v), "built Ns ago")
	}
	if norm(textA) != norm(textB) {
		t.Fatalf("clients disagree on the shared index:\nA: %v\nB: %v", textA, textB)
	}
}

// TestHandleHTTPServiceBackedTool verifies the HTTP transport serves
// svc-backed tools (kern_memory add/list actions). Before the newServerCore
// fix the HTTP Server was built via a struct literal that left svc nil,
// panicking these handlers and killing the connection.
func TestHandleHTTPServiceBackedTool(t *testing.T) {
	// The gate fails closed to the process cwd; the temp dir is outside it.
	t.Setenv("KERN_MCP_NO_CONFINE", "1")
	dir := t.TempDir()
	t.Setenv("KERN_ROOTS", dir)
	s := newHTTPServer()
	add := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kern_memory","arguments":{"action":"add","lesson":"http transport svc-backed regression guard","root":` + strconv_quote(dir) + `}}}`
	rr := doHTTP(t, s, http.MethodPost, "application/json", add, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("add: status = %d, body = %s", rr.Code, rr.Body.String())
	}
	list := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"kern_memory","arguments":{"action":"list","root":` + strconv_quote(dir) + `}}}`
	rr = doHTTP(t, s, http.MethodPost, "application/json", list, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("list: status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "http transport svc-backed regression guard") {
		t.Fatalf("list: lesson missing from response: %s", rr.Body.String())
	}
}

// TestHandleHTTPAllowlistEnforced verifies KERN_TOOLS gates execution on the
// HTTP transport, not just advertisement. Before the newServerCore fix the
// HTTP Server's nil allowlist made toolAllowed pass everything.
func TestHandleHTTPAllowlistEnforced(t *testing.T) {
	t.Setenv("KERN_TOOLS", "kern_search")
	s := newHTTPServer()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kern_memory","arguments":{"action":"list"}}}`
	rr := doHTTP(t, s, http.MethodPost, "application/json", body, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "not allowed") {
		t.Fatalf("expected KERN_TOOLS denial, got: %s", rr.Body.String())
	}
}

// strconv_quote JSON-quotes dir without pulling fmt in twice.
func strconv_quote(s string) string { return strconv.Quote(s) }

// TestServeHTTPContextTCPAddrServesHealth covers the ADDR-based TCP bind path
// of transport.ServeListener (ServeHTTPContext → ServeListener with an explicit
// loopback TCP address), which the *On listener-handoff seam bypasses. A
// listen+close+rebind is used to discover a free port; a parallel port steal
// surfaces as a bind error inside ServeListener, and the scenario retries with
// a fresh port instead of flaking the way the two racing TLS tests did.
func TestServeHTTPContextTCPAddrServesHealth(t *testing.T) {
	t.Setenv("KERN_PRELOAD", "0") // hermetic: serve-start preload must not build an index
	client := &http.Client{Timeout: 2 * time.Second}
	for attempt := 0; attempt < 10; attempt++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- ServeHTTPContext(ctx, addr) }()

		// Wait for readiness over plain HTTP.
		healthy := false
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case err := <-done:
				// Bind failed (port stolen by a parallel test): retry fresh.
				cancel()
				ln2, lerr := net.Listen("tcp", "127.0.0.1:0")
				if lerr != nil {
					t.Fatal(lerr)
				}
				addr = ln2.Addr().String()
				_ = ln2.Close()
				ctx, cancel = context.WithCancel(context.Background())
				done = make(chan error, 1)
				go func() { done <- ServeHTTPContext(ctx, addr) }()
				if err == nil {
					t.Fatalf("ServeHTTPContext returned nil without serving on %s", addr)
				}
				continue
			default:
			}
			resp, err := client.Get("http://" + addr + "/health")
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					healthy = true
					break
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		cancel()
		if healthy {
			return
		}
	}
	t.Fatal("TCP addr-based server never became ready over 10 attempts")
}
