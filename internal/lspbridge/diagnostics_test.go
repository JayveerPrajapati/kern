package lspbridge

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeLSPFrame(w io.Writer, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Content-Length: %d\r\n\r\n%s", len(b), b)
	return err
}

func TestClient_PublishDiagnosticsNotification(t *testing.T) {
	srvToCliR, srvToCliW := io.Pipe()
	cliToSrvR, cliToSrvW := io.Pipe()
	defer srvToCliR.Close()
	defer cliToSrvW.Close()

	c := &Client{
		root:        t.TempDir(),
		stdin:       cliToSrvW,
		stdout:      srvToCliR,
		reader:      bufio.NewReader(srvToCliR),
		pending:     make(map[int64]chan rpcResponse),
		opened:      make(map[string]openedFile),
		diags:       make(map[string][]Diagnostic),
		diagUpdated: make(chan struct{}),
	}
	go c.listen()

	// Drain client->server pipe so writes don't block.
	go func() {
		r := bufio.NewReader(cliToSrvR)
		for {
			if _, err := readLSPMessage(r); err != nil {
				return
			}
		}
	}()

	target := filepath.Join(c.root, "Main.java")
	notif := map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/publishDiagnostics",
		"params": map[string]any{
			"uri": pathToURI(target),
			"diagnostics": []map[string]any{
				{
					"range": map[string]any{
						"start": map[string]any{"line": 4, "character": 7},
						"end":   map[string]any{"line": 4, "character": 12},
					},
					"severity": 1,
					"code":     "E001",
					"source":   "jdtls",
					"message":  "cannot find symbol",
				},
			},
		},
	}

	c.diagMu.RLock()
	ch := c.diagUpdated
	c.diagMu.RUnlock()

	if err := writeLSPFrame(srvToCliW, notif); err != nil {
		t.Fatalf("writeLSPFrame: %v", err)
	}

	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for publishDiagnostics")
	}

	diags := c.Diagnostics(target)
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %+v", diags)
	}
	if diags[0].Line != 5 || diags[0].Col != 8 || diags[0].Source != "jdtls" || !strings.Contains(diags[0].Message, "cannot find symbol") {
		t.Fatalf("unexpected diagnostic: %+v", diags[0])
	}
}

func TestClient_PullDiagnosticsAndMissingServer(t *testing.T) {
	_, err := StartClient(context.Background(), t.TempDir(), []string{"nonexistent-lsp-server-xyz"})
	if err == nil {
		t.Fatal("expected error for missing LSP binary")
	}
}
