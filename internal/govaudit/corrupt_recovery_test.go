package govaudit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayveerPrajapati/kern/internal/storage"
)

func findAuditFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return files
}

// TestCorruptAuditEntryFailsClosed verifies that tampering or corrupting a
// persisted audit entry on disk is caught fail-closed by VerifyChainReport
// (never silently accepted and never panicking).
func TestCorruptAuditEntryFailsClosed(t *testing.T) {
	overrideAuditChainSecret(t)
	dir := t.TempDir()
	store := storage.NewLocal(dir)
	l := NewAuditLog().WithStore(store)

	l.Record(entry("", "agent-1"))
	l.Record(entry("", "agent-2"))
	l.Record(entry("", "agent-3"))
	if !l.VerifyChain() {
		t.Fatal("fresh audit chain must verify before corruption")
	}

	files := findAuditFiles(t, dir)
	if len(files) == 0 {
		t.Fatal("expected at least one persisted audit file")
	}

	// Corrupt the second persisted entry's payload in place.
	var target string
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if strings.Contains(string(raw), "agent-2") {
			target = f
			mutated := strings.Replace(string(raw), "agent-2", "tampered-agent-2", 1)
			if err := os.WriteFile(f, []byte(mutated), 0o600); err != nil {
				t.Fatalf("write corrupted audit file %s: %v", f, err)
			}
			break
		}
	}
	if target == "" {
		t.Fatalf("could not locate persisted entry for agent-2 in %v", files)
	}

	reloaded := NewAuditLog().WithStore(store)
	if _, err := reloaded.Replay(); err == nil {
		if reloaded.VerifyChain() {
			t.Fatal("VerifyChain() returned true after persisted audit entry was tampered")
		}
		brk, count := reloaded.VerifyChainReport()
		if brk < 0 {
			t.Fatalf("VerifyChainReport() = (%d, %d), want broken index >= 0", brk, count)
		}
	}
}

// TestTruncatedAuditEntryFailsClosed verifies that deleting or truncating a
// persisted entry on disk breaks chain verification cleanly without panicking.
func TestTruncatedAuditEntryFailsClosed(t *testing.T) {
	overrideAuditChainSecret(t)
	dir := t.TempDir()
	store := storage.NewLocal(dir)
	l := NewAuditLog().WithStore(store)

	l.Record(entry("", "a"))
	l.Record(entry("", "b"))
	l.Record(entry("", "c"))
	if !l.VerifyChain() {
		t.Fatal("fresh audit chain must verify before truncation")
	}

	files := findAuditFiles(t, dir)
	var target string
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if strings.Contains(string(raw), `"b"`) {
			target = f
			half := len(raw) / 2
			if err := os.WriteFile(f, raw[:half], 0o600); err != nil {
				t.Fatalf("truncate %s: %v", f, err)
			}
			break
		}
	}
	if target == "" {
		t.Fatalf("could not locate persisted entry for agent b in %v", files)
	}

	reloaded := NewAuditLog().WithStore(store)
	if _, err := reloaded.Replay(); err == nil {
		if reloaded.VerifyChain() {
			t.Fatal("VerifyChain() returned true after persisted audit entry was truncated")
		}
		brk, _ := reloaded.VerifyChainReport()
		if brk < 0 {
			t.Fatalf("VerifyChainReport() = %d, want broken index >= 0", brk)
		}
	}
}
