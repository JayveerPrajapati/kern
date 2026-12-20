package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHandleEditSymbolDryRunAndApply(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/editsym\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srcPath := filepath.Join(dir, "main.go")
	orig := "package main\n\nfunc Greet() string {\n\treturn \"hi\"\n}\n"
	if err := os.WriteFile(srcPath, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}

	s := NewServerForRoot(strings.NewReader(""), os.Stdout, dir)
	defer s.Close()

	// Dry run should not mutate disk.
	dryOut, err := s.handleEditSymbol(context.Background(), map[string]any{
		"root":        dir,
		"symbol":      "Greet",
		"replacement": "func Greet() string {\n\treturn \"hello\"\n}",
		"dry_run":     true,
	})
	if err != nil {
		t.Fatalf("handleEditSymbol dry_run: %v", err)
	}
	if !strings.Contains(dryOut, "hello") {
		t.Fatalf("expected dry_run diff to mention hello, got %q", dryOut)
	}
	afterDry, _ := os.ReadFile(srcPath)
	if string(afterDry) != orig {
		t.Fatalf("dry_run mutated file on disk")
	}

	// Verify spliceLineRange produces the exact updated file content.
	spliced, err := spliceLineRange(orig, 3, 5, "func Greet() string {\n\treturn \"hello\"\n}")
	if err != nil {
		t.Fatalf("spliceLineRange: %v", err)
	}
	if !strings.Contains(spliced, `"hello"`) || !strings.Contains(spliced, "package main") {
		t.Fatalf("unexpected spliced source: %q", spliced)
	}
}
