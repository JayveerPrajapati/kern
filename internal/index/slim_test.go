package index

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIndex_SlimModeQueriesSQLiteAndReleasesMaps(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/slim\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc helper() {}\nfunc main() { helper() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ix, err := Build(root)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if err := ix.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	t.Setenv("KERN_INDEX_SLIM", "1")
	loaded, err := Load(root)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer func() { _ = loaded.Close() }()
	if !loaded.Slim {
		t.Fatal("expected Slim=true when KERN_INDEX_SLIM=1 and index.sqlite exists")
	}
	if loaded.Callers != nil || loaded.AliasCallers != nil || loaded.InheritedBy != nil {
		t.Fatalf("expected reverse maps released in Slim mode")
	}
	callers := loaded.LookupCallers("helper")
	if len(callers) == 0 || callers[0] != "main" {
		t.Fatalf("LookupCallers(helper) = %v, want [main]", callers)
	}
	if got := loaded.CallersOf("helper"); len(got) == 0 || got[0] != "main" {
		t.Fatalf("CallersOf(helper) = %v, want [main]", got)
	}
	if got := loaded.CallersOfName("helper"); len(got) == 0 || got[0] != "main" {
		t.Fatalf("CallersOfName(helper) = %v, want [main]", got)
	}
}
