package lsp

import (
	"context"
	"testing"
)

func TestResolveSymbolReferencesInvalidInputs(t *testing.T) {
	if locs, srv := ResolveSymbolReferences(context.Background(), "", "a.go", 1, 1); locs != nil || srv != "" {
		t.Fatalf("expected nil, empty for empty root, got %v %q", locs, srv)
	}
	if locs, srv := ResolveSymbolReferences(context.Background(), t.TempDir(), "", 1, 1); locs != nil || srv != "" {
		t.Fatalf("expected nil, empty for empty file, got %v %q", locs, srv)
	}
	if locs, srv := ResolveSymbolReferences(context.Background(), t.TempDir(), "a.go", 0, 1); locs != nil || srv != "" {
		t.Fatalf("expected nil, empty for line 0, got %v %q", locs, srv)
	}
}
