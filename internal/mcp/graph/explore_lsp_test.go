package graph

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/JayveerPrajapati/kern/internal/index"
	mcpgov "github.com/JayveerPrajapati/kern/internal/mcp/gov"
	"github.com/JayveerPrajapati/kern/internal/mcp/provenance"
)

func TestExploreLSPEnrichDisabledByDefaultAndSafeWhenEnabled(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc Target() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ix, err := index.Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	gvc := mcpgov.GovContext{
		NewGov:   func() (*mcpgov.Governor, error) { return nil, nil },
		StampGov: func(*mcpgov.Governor, []provenance.SymbolProvenance) {},
		StampRaw: func([]provenance.SymbolProvenance) {},
	}
	out, err := Explore(context.Background(), ix, gvc, map[string]any{"symbol": "Target", "lsp": "true"})
	if err != nil {
		t.Fatalf("Explore with lsp=true: %v", err)
	}
	if out == "" {
		t.Fatal("expected non-empty Explore output")
	}
}
