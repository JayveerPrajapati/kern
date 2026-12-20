package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeEditFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/editsymtest\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestHandleEditSymbolRejectsAmbiguousName verifies that a bare symbol name
// matching multiple declarations is rejected with candidate details instead of
// silently editing the first match.
func TestHandleEditSymbolRejectsAmbiguousName(t *testing.T) {
	dir := writeEditFixture(t, map[string]string{
		"main.go": "package main\n\ntype A struct{}\n\nfunc (A) Greet() string { return \"a\" }\n\ntype B struct{}\n\nfunc (B) Greet() string { return \"b\" }\n",
	})
	s := NewServerForRoot(strings.NewReader(""), os.Stdout, dir)
	defer s.Close()

	orig, err := os.ReadFile(filepath.Join(dir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.handleEditSymbol(context.Background(), map[string]any{
		"root":        dir,
		"symbol":      "Greet",
		"replacement": "func (A) Greet() string { return \"changed\" }",
		"dry_run":     true,
	})
	if err == nil {
		t.Fatal("expected ambiguous symbol error, got nil")
	}
	if !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), "A.Greet") || !strings.Contains(err.Error(), "B.Greet") {
		t.Fatalf("unexpected ambiguity error: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "main.go"))
	if string(after) != string(orig) {
		t.Fatal("ambiguous edit mutated the file")
	}
}

// TestHandleEditSymbolRejectsInvalidGoSyntax verifies the go/parser gate
// blocks syntactically broken replacements before apply runs.
func TestHandleEditSymbolRejectsInvalidGoSyntax(t *testing.T) {
	dir := writeEditFixture(t, map[string]string{
		"main.go": "package main\n\nfunc Greet() string {\n\treturn \"hi\"\n}\n",
	})
	s := NewServerForRoot(strings.NewReader(""), os.Stdout, dir)
	defer s.Close()

	orig, err := os.ReadFile(filepath.Join(dir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.handleEditSymbol(context.Background(), map[string]any{
		"root":        dir,
		"symbol":      "Greet",
		"replacement": "func Greet() string {\n\treturn \"broken\"\n",
	})
	if err == nil {
		t.Fatal("expected syntax error for unbalanced replacement, got nil")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "syntax") {
		t.Fatalf("expected syntax error message, got: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "main.go"))
	if string(after) != string(orig) {
		t.Fatal("invalid edit mutated the file")
	}
}

// TestHandleEditSymbolIncludesImpactPreview verifies the deterministic
// whatif blast-radius summary is prepended to a successful edit response.
func TestHandleEditSymbolIncludesImpactPreview(t *testing.T) {
	dir := writeEditFixture(t, map[string]string{
		"lib.go":  "package main\n\nfunc Helper() string {\n\treturn \"v1\"\n}\n",
		"main.go": "package main\n\nfunc Run() string {\n\treturn Helper()\n}\n",
	})
	s := NewServerForRoot(strings.NewReader(""), os.Stdout, dir)
	defer s.Close()

	out, err := s.handleEditSymbol(context.Background(), map[string]any{
		"root":        dir,
		"symbol":      "Helper",
		"replacement": "func Helper() string {\n\treturn \"v2\"\n}",
		"dry_run":     true,
	})
	if err != nil {
		t.Fatalf("handleEditSymbol dry run: %v", err)
	}
	if !strings.Contains(out, "Impact preview (Helper):") {
		t.Fatalf("expected impact preview line in output, got:\n%s", out)
	}
	if !strings.Contains(out, "affected=") {
		t.Fatalf("expected affected count in impact preview, got:\n%s", out)
	}
}
