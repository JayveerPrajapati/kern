package accel

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestAccelOps_DifferentialWithGo(t *testing.T) {
	// Skip only if kern-accel binary is not built locally yet; when built (e.g.
	// rust/kern-accel/target/release/kern-accel.exe), run full live sidecar RPC.
	cand := filepath.Join("..", "..", "rust", "kern-accel", "target", "release", "kern-accel.exe")
	candUnix := filepath.Join("..", "..", "rust", "kern-accel", "target", "release", "kern-accel")
	if abs, err := filepath.Abs(cand); err == nil {
		if _, err := os.Stat(abs); err == nil {
			t.Setenv("PATH", filepath.Dir(abs)+string(os.PathListSeparator)+os.Getenv("PATH"))
		}
	} else if absUnix, err := filepath.Abs(candUnix); err == nil {
		if _, err := os.Stat(absUnix); err == nil {
			t.Setenv("PATH", filepath.Dir(absUnix)+string(os.PathListSeparator)+os.Getenv("PATH"))
		}
	}
	if BinaryPath() == "" {
		t.Skip("kern-accel release binary not built; skipping live sidecar differential test")
	}
	t.Setenv("KERN_ACCEL_SKIP_VERSION_CHECK", "1")
	defer CloseShared()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\nconst tok = \"AKIA1234567890\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "b.go"), []byte("package b\nfunc ok() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	dirty, err := DirtyFiles(ctx, root, 0, nil)
	if err != nil || len(dirty) != 2 {
		t.Fatalf("DirtyFiles = %+v, err=%v", dirty, err)
	}

	hits, err := SearchText(ctx, root, "AKIA", nil, 10)
	if err != nil || len(hits) != 1 || hits[0].Path != "a.go" {
		t.Fatalf("SearchText = %+v, err=%v", hits, err)
	}

	secHits, err := SecScanPrefilter(ctx, root, nil, []string{"AKIA"})
	if err != nil || len(secHits) != 1 || secHits[0].Path != "a.go" {
		t.Fatalf("SecScanPrefilter = %+v, err=%v", secHits, err)
	}

	edges := []EffectEdge{
		{From: "a", To: "b"},
		{From: "b", To: "c"},
		{From: "x", To: "?c", Opaque: true},
	}
	br, err := BlastRadius(ctx, edges, []string{"c"}, 5)
	if err != nil || !reflect.DeepEqual(br.Impacted, []string{"a", "b"}) {
		t.Fatalf("BlastRadius = %+v, err=%v", br, err)
	}

	cm, err := Communities(ctx, edges)
	if err != nil || len(cm.Communities) == 0 {
		t.Fatalf("Communities = %+v, err=%v", cm, err)
	}
}
