package mcp

import (
	"bufio"
	"encoding/json"
	"io"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func toTestFileURI(p string) string {
	slashed := filepath.ToSlash(p)
	if runtime.GOOS == "windows" && !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

func TestParseFileURI(t *testing.T) {
	dir := t.TempDir()
	uri := toTestFileURI(dir)
	got, ok := parseFileURI(uri)
	if !ok {
		t.Fatalf("parseFileURI(%q) returned false", uri)
	}
	if !strings.EqualFold(filepath.Clean(got), filepath.Clean(dir)) {
		t.Fatalf("parseFileURI(%q) = %q, want %q", uri, got, dir)
	}
	if _, ok := parseFileURI("https://example.com/repo"); ok {
		t.Fatalf("expected non-file URI to be rejected")
	}
}

func TestMCPRootsAutoDiscovery(t *testing.T) {
	t.Setenv("KERN_MCP_ROOTS", "")
	t.Setenv("KERN_ROOTS", "")

	clientToServerR, clientToServerW := io.Pipe()
	serverToClientR, serverToClientW := io.Pipe()

	srv := NewServer(clientToServerR, serverToClientW)
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve()
	}()
	defer func() {
		_ = clientToServerW.Close()
		_ = serverToClientR.Close()
		srv.Close()
		<-done
	}()

	reader := bufio.NewReader(serverToClientR)
	writeFrame := func(msg any) {
		b, err := json.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := clientToServerW.Write(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	readFrame := func() map[string]any {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			t.Fatalf("readFrame: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatalf("unmarshal frame: %v", err)
		}
		return m
	}

	writeFrame(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": protocolVersion,
			"clientInfo":      map[string]any{"name": "test-ide"},
			"capabilities":    map[string]any{"roots": map[string]any{"listChanged": true}},
		},
	})

	// Expect initialize response and server-initiated roots/list request (order may vary).
	var rootsReqID any
	for range 2 {
		f := readFrame()
		if m, _ := f["method"].(string); m == "roots/list" {
			rootsReqID = f["id"]
		}
	}
	if rootsReqID == nil {
		t.Fatalf("server did not send roots/list after initialize")
	}

	rootA := t.TempDir()
	writeFrame(map[string]any{
		"jsonrpc": "2.0",
		"id":      rootsReqID,
		"result": map[string]any{
			"roots": []map[string]any{{"uri": toTestFileURI(rootA), "name": "rootA"}},
		},
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		roots := srv.workspaceRoots()
		if len(roots) == 1 && strings.EqualFold(filepath.Clean(roots[0]), filepath.Clean(rootA)) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if roots := srv.workspaceRoots(); len(roots) != 1 || !strings.EqualFold(filepath.Clean(roots[0]), filepath.Clean(rootA)) {
		t.Fatalf("workspaceRoots after roots/list = %v, want [%s]", roots, rootA)
	}

	// Send notifications/roots/list_changed and reply with rootB.
	rootB := t.TempDir()
	writeFrame(map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/roots/list_changed",
	})
	f := readFrame()
	if f["method"] != "roots/list" {
		t.Fatalf("expected roots/list after list_changed, got %v", f)
	}
	writeFrame(map[string]any{
		"jsonrpc": "2.0",
		"id":      f["id"],
		"result": map[string]any{
			"roots": []map[string]any{{"uri": toTestFileURI(rootB), "name": "rootB"}},
		},
	})
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		roots := srv.workspaceRoots()
		if len(roots) == 1 && strings.EqualFold(filepath.Clean(roots[0]), filepath.Clean(rootB)) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("workspaceRoots after list_changed = %v, want [%s]", srv.workspaceRoots(), rootB)
}
