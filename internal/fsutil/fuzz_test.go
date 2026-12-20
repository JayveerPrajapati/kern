package fsutil

import (
	"path/filepath"
	"strings"
	"testing"
)

// FuzzWithinRoot checks that WithinRoot never panics on arbitrary candidate
// paths and never returns a resolved path outside the given root.
func FuzzWithinRoot(f *testing.F) {
	f.Add("a/b/c.go")
	f.Add("../etc/passwd")
	f.Add("../../../../windows/system32/cmd.exe")
	f.Add("/etc/passwd")
	f.Add(`..\secret.txt`)
	f.Add("dir/./sub/../file.go")
	f.Add("")
	f.Add(".")
	f.Add("a\x00b")

	root := f.TempDir()
	rRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		rRoot = root
	}

	f.Fuzz(func(t *testing.T, candidate string) {
		got, err := WithinRoot(root, candidate)
		if err != nil {
			return
		}
		rel, rerr := filepath.Rel(rRoot, got)
		if rerr != nil {
			t.Fatalf("WithinRoot(%q, %q) returned %q which cannot be made relative to %q: %v", root, candidate, got, rRoot, rerr)
		}
		if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Fatalf("WithinRoot(%q, %q) escaped root: got=%q rel=%q", root, candidate, got, rel)
		}
	})
}
