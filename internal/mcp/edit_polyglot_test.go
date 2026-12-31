package mcp

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayveerPrajapati/kern/internal/index"
	"github.com/JayveerPrajapati/kern/internal/lspbridge"
)

func TestValidateEditedSource_Polyglot(t *testing.T) {
	cases := []struct {
		name    string
		file    string
		valid   string
		invalid string
	}{
		{
			name:    "go",
			file:    "main.go",
			valid:   "package main\nfunc ok() int { return 1 }\n",
			invalid: "package main\nfunc bad( { return 1 }\n",
		},
		{
			name:    "java",
			file:    "App.java",
			valid:   "class App { int ok() { return 1; } }\n",
			invalid: "class App { int bad( { return 1; } }\n",
		},
		{
			name:    "python",
			file:    "app.py",
			valid:   "def ok():\n    return 1\n",
			invalid: "def bad(:\n    return 1\n",
		},
		{
			name:    "typescript",
			file:    "app.ts",
			valid:   "export function ok(x: number): number { return x + 1; }\n",
			invalid: "export function bad(x: number): number { return ; ; ; }\nexport const = ;\n",
		},
		{
			name:    "rust",
			file:    "lib.rs",
			valid:   "pub fn ok(x: i32) -> i32 { x + 1 }\n",
			invalid: "pub fn bad(x: i32 -> i32 { x + }\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateEditedSource(tc.file, []byte(tc.valid)); err != nil {
				t.Fatalf("valid %s rejected: %v", tc.file, err)
			}
			if tc.name == "typescript" {
				if checked, _ := index.ValidateSyntax(tc.file, []byte(tc.valid)); !checked {
					t.Skip("semantic TypeScript syntax validation requires tree-sitter")
				}
			}
			if err := validateEditedSource(tc.file, []byte(tc.invalid)); err == nil {
				t.Fatalf("invalid %s should have been rejected", tc.file)
			}
		})
	}
}

func TestHandleEditSymbol_NonBlockingLSPWarning(t *testing.T) {
	root := t.TempDir()
	src := "package main\n\nfunc Hello() string {\n\treturn \"hi\"\n}\n"
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/edit\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	origHook := editLSPDiagnosticsHook
	defer func() { editLSPDiagnosticsHook = origHook }()
	editLSPDiagnosticsHook = func(ctx context.Context, r, absPath string) []lspbridge.Diagnostic {
		return []lspbridge.Diagnostic{
			{File: absPath, Line: 3, Col: 6, Severity: 2, Source: "gopls", Message: "unused return value"},
		}
	}

	srv := NewServer(bytes.NewBuffer(nil), io.Discard)
	out, err := srv.handleEditSymbol(context.Background(), map[string]any{
		"root":        root,
		"symbol":      "Hello",
		"replacement": "func Hello() string {\n\treturn \"hello\"\n}",
	})
	if err != nil {
		t.Fatalf("handleEditSymbol should not block on LSP warning: %v", err)
	}
	if !strings.Contains(out, "lsp warnings (non-blocking)") || !strings.Contains(out, "unused return value") {
		t.Fatalf("expected non-blocking LSP warning in output, got:\n%s", out)
	}
}

func TestFindEditableSymbolOpts_DisambiguatesOverloads(t *testing.T) {
	ix := &index.Index{
		Symbols: []index.Symbol{
			{Name: "Process", File: "a.java", Line: 5, End: 10, Params: []string{"int x"}},
			{Name: "Process", File: "a.java", Line: 12, End: 18, Params: []string{"String s"}},
		},
	}
	if _, err := findEditableSymbol(ix, "Process"); err == nil {
		t.Fatal("expected ambiguous error without file/line/params hint")
	}
	sym, err := findEditableSymbolOpts(ix, "Process", "a.java", 14, "")
	if err != nil {
		t.Fatalf("findEditableSymbolOpts with line hint failed: %v", err)
	}
	if sym.Line != 12 {
		t.Fatalf("expected overload at line 12, got line %d", sym.Line)
	}
	sym2, err := findEditableSymbolOpts(ix, "Process", "a.java", 0, "String s")
	if err != nil || sym2.Line != 12 {
		t.Fatalf("findEditableSymbolOpts with params hint = %+v, err=%v", sym2, err)
	}
}
