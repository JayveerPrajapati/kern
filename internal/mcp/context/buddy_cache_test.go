package context

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBuddy_WarmCacheUnder500ms(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"go.mod":        "module example.com/buddyfixture\n\ngo 1.22\n",
		"main.go":       "package main\n\nimport \"example.com/buddyfixture/pkg\"\n\nfunc main() { _ = pkg.Greet(\"world\") }\n",
		"pkg/helper.go": "package pkg\n\nfunc Greet(name string) string { return \"hi \" + name }\n",
	}
	for rel, body := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// First call warms the index in the background; wait for Warm to finish
	// (which updates .kern/index.sqlite and therefore buddyTreeStamp), then
	// populate the digest cache against the warmed index.
	if _, err := Buddy(context.Background(), map[string]any{"root": root, "no_memory": true}); err != nil {
		t.Fatalf("initial Buddy: %v", err)
	}
	BuddyWarmWait()
	if _, err := Buddy(context.Background(), map[string]any{"root": root, "no_memory": true}); err != nil {
		t.Fatalf("populate Buddy cache: %v", err)
	}
	BuddyWarmWait()

	// Warm call must hit digest cache in <500ms.
	start := time.Now()
	out, err := Buddy(context.Background(), map[string]any{"root": root, "no_memory": true})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("warm Buddy: %v", err)
	}
	if !strings.Contains(out, "timings: cache_hit=") {
		t.Fatalf("expected cache_hit timing line, got tail:\n%s", out[max(0, len(out)-200):])
	}
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("warm Buddy took %v, want <500ms", elapsed)
	}
}
