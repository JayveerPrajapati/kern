package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayveerPrajapati/kern/internal/mcp/provenance"
)

// TestMultiRootImpactFederation verifies kern_impact fans out across all
// plausible workspace roots when no explicit root is given, tagging each slice
// with the repository directory name.
func TestMultiRootImpactFederation(t *testing.T) {
	t.Setenv("KERN_MCP_PERMISSIVE", "1")
	t.Setenv("KERN_MCP_NO_CONFINE", "1")
	rootA := t.TempDir()
	rootB := t.TempDir()
	for _, r := range []string{rootA, rootB} {
		if err := os.MkdirAll(filepath.Join(r, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(rootA, "a.go"), []byte("package a\n\nfunc Shared() {}\n\nfunc UsesA() { Shared() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootB, "b.go"), []byte("package b\n\nfunc Shared() {}\n\nfunc UsesB() { Shared() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s := NewServer(strings.NewReader(""), os.Stdout)
	defer s.Close()
	s.mu.Lock()
	s.roots = []string{rootA, rootB}
	s.mu.Unlock()

	if fr := s.federatedRoots(map[string]any{}); len(fr) != 2 {
		t.Fatalf("federatedRoots() = %v, want both roots", fr)
	}
	if fr := s.federatedRoots(map[string]any{"root": rootA}); fr != nil {
		t.Fatalf("federatedRoots(rootA) = %v, want nil for explicit root", fr)
	}

	out, err := s.handleImpact(context.Background(), map[string]any{"change": "Shared"})
	if err != nil {
		t.Fatalf("handleImpact multi-root: %v", err)
	}
	wantA := "## [" + filepath.Base(rootA) + "]"
	wantB := "## [" + filepath.Base(rootB) + "]"
	if !strings.Contains(out, wantA) || !strings.Contains(out, wantB) {
		t.Fatalf("expected both root-tagged impact sections (%q, %q), got:\n%s", wantA, wantB, out)
	}
}

// TestStructuredContentDeclaresSymbolsAndAllDefaultTools verifies every
// default-surface tool advertises an OutputSchema, and buildStructuredContent
// always emits the schema-declared symbols key (empty array when absent).
func TestStructuredContentDeclaresSymbolsAndAllDefaultTools(t *testing.T) {
	for name := range defaultTools {
		tool, ok := toolByName[name]
		if !ok {
			t.Fatalf("default tool %s missing from catalog", name)
		}
		if tool.OutputSchema == nil {
			t.Errorf("default tool %s has no OutputSchema", name)
			continue
		}
		props, _ := tool.OutputSchema["properties"].(map[string]any)
		if _, ok := props["symbols"]; !ok {
			t.Errorf("default tool %s OutputSchema missing symbols property", name)
		}
	}
	sc := buildStructuredContent("kern_search", "line1\n", nil)
	if sc == nil {
		t.Fatal("buildStructuredContent returned nil")
	}
	syms, ok := sc["symbols"]
	if !ok {
		t.Fatal("symbols key missing from structuredContent")
	}
	if arr, ok := syms.([]provenance.SymbolProvenance); !ok || len(arr) != 0 {
		t.Fatalf("expected empty symbols slice, got %T %v", syms, syms)
	}
	// kern_unregistered or unknown keys are filtered: no undeclared keys.
	if _, leaked := sc["provenance"]; leaked {
		t.Fatal("undeclared key leaked into structuredContent")
	}
}

// TestExploreSchemaAdvertisesLSP verifies the lsp input property is exposed on
// kern_explore so clients can discover lazy LSP enrichment.
func TestExploreSchemaAdvertisesLSP(t *testing.T) {
	tool, ok := toolByName["kern_explore"]
	if !ok {
		t.Fatal("kern_explore missing from catalog")
	}
	props, _ := tool.InputSchema["properties"].(map[string]any)
	if _, ok := props["lsp"]; !ok {
		t.Fatal("kern_explore input schema missing lsp property")
	}
}
