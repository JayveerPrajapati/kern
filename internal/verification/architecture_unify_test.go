package verification

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayveerPrajapati/kern/internal/index"
)

func setupArchFixtureRepo(t *testing.T) (string, *index.Index) {
	t.Helper()
	root := t.TempDir()
	for _, rel := range []string{"web", "db", "svc"} {
		if err := os.MkdirAll(filepath.Join(root, rel), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/arch\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "web", "handler.go"), []byte("package web\n\nimport \"example.com/arch/db\"\n\nfunc Handle() { db.Query() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "svc", "service.go"), []byte("package svc\n\nimport \"example.com/arch/db\"\n\nfunc Run() { db.Query() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "db", "store.go"), []byte("package db\n\nfunc Query() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ix, err := index.Build(root)
	if err != nil {
		t.Fatalf("index.Build: %v", err)
	}
	return root, ix
}

func TestVerifyArchitecture_BoundariesOnly(t *testing.T) {
	root, ix := setupArchFixtureRepo(t)
	if err := os.MkdirAll(filepath.Join(root, ".kern"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".kern", "boundaries.json"), []byte(`{"rules":[{"from":"web","to":"db","action":"forbid"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := NewEngineWithIndex(root, ix)
	res := eng.VerifyArchitecture()
	if res.OK || len(res.Violations) == 0 {
		t.Fatalf("expected boundaries.json violation, got %+v", res)
	}
}

func TestVerifyArchitecture_ArchitectureYAMLOnly_AndSeverity(t *testing.T) {
	root, ix := setupArchFixtureRepo(t)
	if err := os.MkdirAll(filepath.Join(root, ".kern"), 0o755); err != nil {
		t.Fatal(err)
	}
	yamlCfg := `version: "1"
rules:
  - id: no-web-db
    from: "web/**"
    to: "db/**"
    action: forbid
    severity: warning
`
	if err := os.WriteFile(filepath.Join(root, ".kern", "architecture.yaml"), []byte(yamlCfg), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := NewEngineWithIndex(root, ix)
	res := eng.VerifyArchitecture()
	if !res.OK {
		t.Fatalf("warning-only architecture.yaml should keep OK=true, got %+v", res)
	}
	if len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], "[no-web-db]") {
		t.Fatalf("expected warning with [no-web-db], got %+v", res.Warnings)
	}

	t.Setenv("KERN_VERIFY_STRICT", "1")
	strictRes := eng.VerifyArchitecture()
	if strictRes.OK || len(strictRes.Violations) == 0 {
		t.Fatalf("strict mode should promote warning to violation, got %+v", strictRes)
	}
}

func TestVerifyArchitecture_BothConfigsEvaluated(t *testing.T) {
	root, ix := setupArchFixtureRepo(t)
	if err := os.MkdirAll(filepath.Join(root, ".kern"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".kern", "boundaries.json"), []byte(`{"rules":[{"from":"web","to":"db","action":"forbid"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	yamlCfg := `version: "1"
rules:
  - id: no-svc-db
    from: "svc/**"
    to: "db/**"
    action: forbid
    severity: error
`
	if err := os.WriteFile(filepath.Join(root, ".kern", "architecture.yaml"), []byte(yamlCfg), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := NewEngineWithIndex(root, ix)
	res := eng.VerifyArchitecture()
	if res.OK || len(res.Violations) < 2 {
		t.Fatalf("expected violations from both boundaries.json and architecture.yaml, got %+v", res)
	}
}
