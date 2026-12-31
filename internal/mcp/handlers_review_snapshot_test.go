package mcp

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHandleReview_SurfacesSemanticSnapshotDiff(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/rev\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package main\nfunc Helper() {}\nfunc main() { Helper() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"add", "."},
		{"commit", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	s := NewServer(bytes.NewBuffer(nil), io.Discard)
	// First call records baseline snapshot.
	if _, err := s.handleReview(context.Background(), map[string]any{"root": root, "no_cache": true}); err != nil {
		t.Fatalf("first handleReview: %v", err)
	}

	// Modify a.go: remove Helper and add NewHelper, invalidating session index.
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package main\nfunc NewHelper() {}\nfunc main() { NewHelper() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if sess := s.sessionFor(root); sess != nil {
		sess.Invalidate()
	}

	out, err := s.handleReview(context.Background(), map[string]any{"root": root, "no_cache": true})
	if err != nil {
		t.Fatalf("second handleReview: %v", err)
	}
	if !strings.Contains(out, "## Semantic Snapshot Diff") || !strings.Contains(out, "broken callers") {
		t.Fatalf("expected Semantic Snapshot Diff with broken callers in handleReview output, got:\n%s", out)
	}
}

func TestHandleVerify_SurfacesSemanticSnapshotDiff(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/verify\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package main\nfunc Helper() {}\nfunc main() { Helper() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"add", "."},
		{"commit", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	s := NewServer(bytes.NewBuffer(nil), io.Discard)
	// First call records baseline snapshot.
	if _, err := s.handleVerify(context.Background(), "v1", map[string]any{"root": root, "types": "architecture"}); err != nil {
		t.Fatalf("first handleVerify: %v", err)
	}

	// Modify a.go: remove Helper and add NewHelper, invalidating session index.
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package main\nfunc NewHelper() {}\nfunc main() { NewHelper() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if sess := s.sessionFor(root); sess != nil {
		sess.Invalidate()
	}

	out, err := s.handleVerify(context.Background(), "v2", map[string]any{"root": root, "types": "architecture"})
	if err != nil {
		t.Fatalf("second handleVerify: %v", err)
	}
	if !strings.Contains(out, "## Semantic Snapshot Diff") || !strings.Contains(out, "broken callers") {
		t.Fatalf("expected Semantic Snapshot Diff with broken callers in handleVerify output, got:\n%s", out)
	}
}
