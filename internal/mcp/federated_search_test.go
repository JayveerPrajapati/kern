package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMultiRootSearchFederationAndSelfHealingMiss(t *testing.T) {
	t.Setenv("KERN_MCP_PERMISSIVE", "1")
	t.Setenv("KERN_MCP_NO_CONFINE", "1")
	rootA := t.TempDir()
	rootB := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootA, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootA, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(rootB, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootB, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootA, "a.go"), []byte("package a\n\nfunc AlphaShared() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootB, "b.go"), []byte("package b\n\nfunc BetaShared() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s := NewServer(strings.NewReader(""), os.Stdout)
	defer s.Close()
	s.mu.Lock()
	s.roots = []string{rootA, rootB}
	s.mu.Unlock()

	out, err := s.handleSearch(context.Background(), map[string]any{"query": "Shared"})
	if err != nil {
		t.Fatalf("handleSearch multi-root: %v", err)
	}
	if !strings.Contains(out, "AlphaShared") || !strings.Contains(out, "BetaShared") {
		t.Fatalf("expected symbols from both roots, got:\n%s", out)
	}

	miss, err := s.handleSearch(context.Background(), map[string]any{"root": rootA, "query": "NonExistentXYZ"})
	if err != nil {
		t.Fatalf("handleSearch miss: %v", err)
	}
	if !strings.Contains(miss, "Tip:") && !strings.Contains(miss, "Did you mean:") {
		t.Fatalf("expected self-healing hint on miss, got %q", miss)
	}
}
