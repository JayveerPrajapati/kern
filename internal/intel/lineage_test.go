package intel

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFileLineageIntentClassification(t *testing.T) {
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test User")

	p := filepath.Join(dir, "app.go")
	if err := os.WriteFile(p, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "app.go")
	runGit("commit", "-m", "feat: initial app")

	if err := os.WriteFile(p, []byte("package main\n\nfunc Fast() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "app.go")
	runGit("commit", "-m", "perf: optimize hot loop")

	lineage, err := FileLineage(dir, "app.go", 5)
	if err != nil {
		t.Fatalf("FileLineage: %v", err)
	}
	if len(lineage) != 2 {
		t.Fatalf("expected 2 commits, got %d", len(lineage))
	}
	if lineage[0].Intent != "perf" || lineage[1].Intent != "feat" {
		t.Fatalf("unexpected intents: %+v", lineage)
	}
}
