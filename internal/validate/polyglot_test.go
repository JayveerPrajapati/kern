package validate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetectAllKind_PolyglotMonorepoAndScoping(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/poly\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"web","scripts":{"lint":"echo ok","test":"echo ok"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte(`<project></project>`), 0o644); err != nil {
		t.Fatal(err)
	}

	cands := detectCandidates(root)
	seen := map[string]bool{}
	for _, c := range cands {
		seen[c.Name] = true
	}
	for _, want := range []string{"go build", "go vet", "npm test", "npm run lint", "maven test"} {
		if !seen[want] {
			t.Fatalf("expected candidate %q in polyglot monorepo, got %v", want, seen)
		}
	}

	// Scope lint detection to Go-only changed files.
	goOnly, err := DetectAllKind(root, "lint", "cmd/main.go")
	if err != nil {
		t.Fatalf("DetectAllKind(go): %v", err)
	}
	if len(goOnly) != 1 || goOnly[0].Cmd != "go" {
		t.Fatalf("expected only go vet when scoped to cmd/main.go, got %+v", goOnly)
	}
}
