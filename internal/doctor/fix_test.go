package doctor

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDoctorFixGitExcludeAndIndex(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc Hello() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	actions := Fix(dir)
	if len(actions) < 2 {
		t.Fatalf("expected >= 2 fix actions, got %+v", actions)
	}
	for _, a := range actions {
		if !a.Applied {
			t.Fatalf("expected fix action %q to succeed, got %+v", a.Check, a)
		}
	}
	if f := checkGitExclude(dir); f.Level != "ok" {
		t.Fatalf("checkGitExclude after Fix = %+v, want ok", f)
	}
	if f := checkIndex(dir); f.Level != "ok" {
		t.Fatalf("checkIndex after Fix = %+v, want ok", f)
	}
	// Second Fix run should be a clean no-op.
	if again := Fix(dir); len(again) != 0 {
		t.Fatalf("expected idempotent second Fix(), got %+v", again)
	}
}
