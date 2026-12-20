package pii

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/JayveerPrajapati/kern/internal/accel"
)

// ScanSecretFiles returns the files (relative to root when given relative
// paths) that contain at least one secret/PII pattern match. When the
// optional Rust kern-accel sidecar is installed its parallel Aho-Corasick
// prefilter is used; otherwise a pure-Go walk masks each file with Mask and
// reports the ones where anything was replaced. Only file names cross the
// boundary — secret values never leave the process.
func ScanSecretFiles(root string, files []string) ([]string, error) {
	if accel.Enabled() && len(files) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		hits, err := accel.ScanSecrets(ctx, root, files)
		cancel()
		if err == nil {
			sort.Strings(hits)
			return hits, nil
		}
	}
	// Pure-Go fallback.
	paths := append([]string(nil), files...)
	if len(paths) == 0 && root != "" {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			info, ierr := d.Info()
			if ierr == nil && info.Size() <= 2<<20 {
				paths = append(paths, p)
			}
			return nil
		})
	}
	var hits []string
	for _, p := range paths {
		full := p
		if !filepath.IsAbs(full) && root != "" {
			full = filepath.Join(root, p)
		}
		raw, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		if res := Mask(string(raw)); res.Replaced > 0 {
			rel := p
			if root != "" && filepath.IsAbs(rel) {
				if r, err := filepath.Rel(root, rel); err == nil {
					rel = r
				}
			}
			hits = append(hits, filepath.ToSlash(rel))
		}
	}
	sort.Strings(hits)
	return hits, nil
}
