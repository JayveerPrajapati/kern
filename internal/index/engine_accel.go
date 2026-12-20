package index

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JayveerPrajapati/kern/internal/accel"
)

// accelIndexDelta is a seam for tests: production delegates to the sidecar.
var accelIndexDelta = accel.IndexDelta

// mergeAccelDelta asks the optional Rust sidecar for foreign-language symbol
// deltas when it is installed, then merges them into files kern's pure-Go
// extractors left empty. Go symbols stay owned by go/ast. Returns the number
// of symbols merged; errors are non-fatal (the pure-Go index stands).
func mergeAccelDelta(ix *Index) int {
	if ix == nil || ix.Root == "" || !accel.Enabled() {
		return 0
	}
	var files []string
	for rel := range ix.FileHashes {
		ext := strings.ToLower(filepath.Ext(rel))
		if ext == "" || ext == ".go" || ext == ".mod" || ext == ".sum" {
			continue
		}
		if len(ix.SymbolsByFile[rel]) == 0 {
			files = append(files, rel)
		}
	}
	if len(files) == 0 {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	delta, err := accelIndexDelta(ctx, ix.Root, filepath.Join(ix.Root, ".kern", "index.sqlite"), files)
	if err != nil || len(delta) == 0 {
		if os.Getenv("KERN_ACCEL_DEBUG") == "1" && err != nil {
			println("[kern] accel index_delta skipped:", err.Error())
		}
		return 0
	}
	merged := mergeAccelFiles(ix, delta)
	if merged > 0 {
		ix.reindexByFile()
		ix.buildProseVocab()
	}
	return merged
}

// mergeAccelFiles adds sidecar symbols for files that currently carry no
// symbols in the index. It is pure (no I/O) so it can be tested without a
// sidecar binary.
func mergeAccelFiles(ix *Index, delta []accel.IndexedFile) int {
	if ix == nil || len(delta) == 0 {
		return 0
	}
	existing := map[string]int{}
	for rel, syms := range ix.SymbolsByFile {
		existing[rel] = len(syms)
	}
	if len(existing) == 0 {
		for _, s := range ix.Symbols {
			existing[s.File]++
		}
	}
	merged := 0
	for _, f := range delta {
		rel := filepath.ToSlash(strings.TrimSpace(f.Path))
		if rel == "" || existing[rel] > 0 || len(f.Symbols) == 0 {
			continue
		}
		seen := map[string]bool{}
		for _, sym := range f.Symbols {
			name := strings.TrimSpace(sym.Name)
			if name == "" || sym.Line <= 0 {
				continue
			}
			key := name + "\x00" + sym.Kind + "\x00" + itoa(sym.Line)
			if seen[key] {
				continue
			}
			seen[key] = true
			kind := sym.Kind
			if kind == "" {
				kind = "func"
			}
			lang := sym.Language
			if lang == "" {
				lang = strings.TrimPrefix(filepath.Ext(rel), ".")
			}
			ix.Symbols = append(ix.Symbols, Symbol{
				Kind:       kind,
				Name:       name,
				Receiver:   sym.Receiver,
				File:       rel,
				Line:       sym.Line,
				End:        sym.End,
				Lang:       lang,
				Confidence: "EXTRACTED",
			})
			merged++
		}
		existing[rel] = len(f.Symbols)
	}
	return merged
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
