// Package code produces compact, symbolic summaries of source files and
// projects so agents get the structure without re-reading every line.
package code

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/JayveerPrajapati/kern/internal/filecache"
	"github.com/JayveerPrajapati/kern/internal/fsutil"
)

// Symbol is a single named declaration in a file.
type Symbol struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Line   int    `json:"line"`
	Params string `json:"params,omitempty"`
}

// Summary is the compact representation of one file.
type Summary struct {
	Path      string   `json:"path"`
	Hash      string   `json:"hash"`
	Language  string   `json:"language"`
	Symbols   []Symbol `json:"symbols"`
	Lines     int      `json:"lines"`
	Truncated bool     `json:"truncated,omitempty"`
}

var patterns = map[string][]struct {
	kind *regexp.Regexp
	name *regexp.Regexp
}{
	"go": {
		{regexp.MustCompile(`^func\s+`), regexp.MustCompile(`^func\s+(?:\([^)]*\)\s*)?([A-Za-z_]\w*)(?:\s*\(|\s*\{|\s+[A-Za-z_])`)},
		{regexp.MustCompile(`^type\s+`), regexp.MustCompile(`^type\s+([A-Za-z_]\w*)`)},
		{regexp.MustCompile(`^const\s*\(`), nil},
		{regexp.MustCompile(`^const\s+[A-Za-z_]\w*\s*=`), regexp.MustCompile(`^const\s+([A-Za-z_]\w*)\s*=`)},
		{regexp.MustCompile(`^var\s*\(`), nil},
		{regexp.MustCompile(`^var\s+[A-Za-z_]\w*\s*=`), regexp.MustCompile(`^var\s+([A-Za-z_]\w*)\s*=`)},
	},
	"python": {
		{regexp.MustCompile(`^\s*(?:async\s+)?def\s+`), regexp.MustCompile(`^\s*(?:async\s+)?def\s+([A-Za-z_]\w*)`)},
		{regexp.MustCompile(`^\s*class\s+`), regexp.MustCompile(`^\s*class\s+([A-Za-z_]\w*)`)},
	},
	"js": {
		{regexp.MustCompile(`(?:^|\s)(?:export\s+)?(?:function|async\s+function)\s+`), regexp.MustCompile(`(?:export\s+)?(?:async\s+)?function\s+([A-Za-z_$]\w*)`)},
		{regexp.MustCompile(`(?:^|\s)(?:export\s+)?class\s+`), regexp.MustCompile(`(?:export\s+)?class\s+([A-Za-z_$]\w*)`)},
		{regexp.MustCompile(`const\s+[A-Za-z_$]\w*\s*=\s*(?:async\s*)?\(`), regexp.MustCompile(`const\s+([A-Za-z_$]\w*)\s*=`)},
		{regexp.MustCompile(`^import\s+`), nil},
	},
	"java": {
		{regexp.MustCompile(`^\s*(?:public|private|protected|static|final|abstract|synchronized|\s)*[A-Za-z_][\w<>\[\], ]*\s+[A-Za-z_]\w*\s*\(`), regexp.MustCompile(`([A-Za-z_]\w*)\s*\([^)]*\)\s*(?:throws[^{]*)?\{`)},
		{regexp.MustCompile(`^\s*(?:public|abstract|final|private|protected)?\s*(?:class|interface|enum)\s+`), regexp.MustCompile(`(?:class|interface|enum)\s+([A-Za-z_]\w*)`)},
	},
	"c": {
		{regexp.MustCompile(`^[A-Za-z_][\w\s\*\[\]]+\([^;]*\)\s*\{`), regexp.MustCompile(`\b([A-Za-z_]\w*)\s*\([^;]*\)\s*\{`)},
		{regexp.MustCompile(`^(?:typedef|struct|enum|union)\s+`), regexp.MustCompile(`^(?:typedef\s+)?(?:struct|enum|union)\s+([A-Za-z_]\w*)`)},
	},
	"rust": {
		{regexp.MustCompile(`^\s*(?:pub\s+)?fn\s+`), regexp.MustCompile(`(?:pub\s+)?fn\s+([A-Za-z_]\w*)`)},
		{regexp.MustCompile(`^\s*(?:pub\s+)?(?:struct|enum|trait|impl)\s+`), regexp.MustCompile(`(?:pub\s+)?(?:struct|enum|trait|impl)\s+([A-Za-z_]\w*)`)},
	},
	"ruby": {
		{regexp.MustCompile(`^\s*def\s+`), regexp.MustCompile(`^\s*def\s+(?:self\.)?([A-Za-z_]\w*[!?]?)`)},
		{regexp.MustCompile(`^\s*class\s+`), regexp.MustCompile(`^\s*class\s+([A-Za-z_]\w*)`)},
	},
	"shell": {
		{regexp.MustCompile(`^\s*(?:function\s+)?[A-Za-z_]\w*\s*\(\)`), regexp.MustCompile(`(?:function\s+)?([A-Za-z_]\w*)\s*\(\)`)},
		{regexp.MustCompile(`^\s*[A-Za-z_]\w*=\(\)`), regexp.MustCompile(`^\s*([A-Za-z_]\w*)=\(\)`)},
	},
	"yaml": {
		{regexp.MustCompile(`^[A-Za-z_][\w-]*:`), regexp.MustCompile(`^([A-Za-z_][\w-]*):`)},
	},
	"css": {
		{regexp.MustCompile(`^@(?:keyframes|media|font-face|supports|page)\s+`), regexp.MustCompile(`^@(?:keyframes|media|font-face|supports|page)\s+([A-Za-z_-][\w-]*)`)},
		{regexp.MustCompile(`^\.[A-Za-z_-]`), regexp.MustCompile(`^\.([A-Za-z_-][\w-]*)`)},
		{regexp.MustCompile(`^#[A-Za-z_-]`), regexp.MustCompile(`^#([A-Za-z_-][\w-]*)`)},
	},
}

// goBlockOpenRE matches the opener of a const/var declaration block. The block
// members are captured as individual const/var symbols so a secret
// declared inside a block is not hidden from the symbolic summary.
var goBlockOpenRE = regexp.MustCompile(`^(const|var)\s*\($`)

// goBlockMemberRE matches a single declaration line inside a const/var block.
var goBlockMemberRE = regexp.MustCompile(`^([A-Za-z_]\w*)\s*=`)

// DetectLanguage returns the language key for a file extension.
func DetectLanguage(path string) string {
	switch strings.ToLower(strings.TrimPrefix(filepathExt(path), ".")) {
	case "go":
		return "go"
	case "py":
		return "python"
	case "js", "mjs", "cjs", "jsx", "ts", "tsx":
		return "js"
	case "java":
		return "java"
	case "c", "h", "cc", "cpp", "cxx", "hpp":
		return "c"
	case "rs":
		return "rust"
	case "rb":
		return "ruby"
	case "sh", "bash":
		return "shell"
	case "yaml", "yml":
		return "yaml"
	case "css":
		return "css"
	case "html", "htm":
		return "html"
	}
	return ""
}

func filepathExt(path string) string {
	i := strings.LastIndexByte(path, '.')
	if i < 0 {
		return ""
	}
	return path[i:]
}

// Summarize extracts symbols from file content. maxSymbols caps output.
func Summarize(path string, content []byte, maxSymbols int) Summary {
	if maxSymbols <= 0 {
		maxSymbols = 200
	}
	lang := DetectLanguage(path)
	lines := strings.Split(string(content), "\n")
	sum := Summary{
		Path:     path,
		Hash:     hashBytes(content),
		Language: lang,
		Lines:    len(lines),
	}
	if lang == "" || len(patterns[lang]) == 0 {
		return sum
	}
	blockKind := "" // "const"/"var" while inside a Go declaration block (F-005).
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if lang == "go" && blockKind != "" {
			if trimmed == ")" {
				blockKind = ""
				continue
			}
			if m := goBlockMemberRE.FindStringSubmatch(trimmed); m != nil {
				sum.Symbols = append(sum.Symbols, Symbol{Kind: blockKind, Name: m[1], Line: i + 1})
				continue
			}
			continue
		}
		if lang == "go" {
			if m := goBlockOpenRE.FindStringSubmatch(trimmed); m != nil {
				blockKind = m[1]
				continue
			}
		}
		for _, p := range patterns[lang] {
			if p.kind.MatchString(trimmed) {
				if p.name == nil {
					sum.Symbols = append(sum.Symbols, Symbol{Kind: "block", Name: trimmed, Line: i + 1})
				} else if m := p.name.FindStringSubmatch(line); m != nil {
					kind := "decl"
					if strings.HasPrefix(trimmed, "const") {
						kind = "const"
					} else if strings.HasPrefix(trimmed, "var") {
						kind = "var"
					} else if strings.HasPrefix(trimmed, "func") || strings.Contains(trimmed, "function") {
						kind = "func"
					} else if strings.Contains(trimmed, "class") || strings.Contains(trimmed, "struct") || strings.Contains(trimmed, "type") {
						kind = "type"
					}
					name := m[1]
					if lang == "go" && kind == "func" && strings.HasPrefix(trimmed, "func (") {
						if recv := goReceiverType(trimmed); recv != "" {
							name = recv + "." + name
						}
					}
					sum.Symbols = append(sum.Symbols, Symbol{Kind: kind, Name: name, Line: i + 1, Params: paramSnippet(line)})
				}
				break
			}
		}
		if len(sum.Symbols) >= maxSymbols {
			sum.Truncated = true
			break
		}
	}
	sort.SliceStable(sum.Symbols, func(a, b int) bool {
		if sum.Symbols[a].Kind != sum.Symbols[b].Kind {
			return sum.Symbols[a].Kind < sum.Symbols[b].Kind
		}
		return sum.Symbols[a].Line < sum.Symbols[b].Line
	})
	return sum
}

// goReceiverType extracts the receiver type name (without pointer '*') from
// a Go method signature like `func (c *Client) IndexDelta(...)`.
func goReceiverType(sig string) string {
	rest, ok := strings.CutPrefix(sig, "func (")
	if !ok {
		return ""
	}
	end := strings.IndexByte(rest, ')')
	if end < 0 {
		return ""
	}
	fields := strings.Fields(rest[:end])
	if len(fields) == 0 {
		return ""
	}
	typ := strings.TrimPrefix(fields[len(fields)-1], "*")
	if i := strings.IndexByte(typ, '['); i >= 0 {
		typ = typ[:i]
	}
	return typ
}

// Render renders a summary as compact text for agent consumption.
//
// An undetectable language returns the EMPTY string. That is a machine signal,
// not a display bug: the interception surfaces (the opencode plugin and
// kern-guard.sh) serve a raw read precisely when `kern compact` yields nothing.
// When a human needs an explanation, presentation layers call
// NotIndexableNote instead.
func (s Summary) Render() string {
	if s.Language == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(s.Path)
	b.WriteString(" [")
	b.WriteString(s.Language)
	b.WriteString(", ")
	b.WriteString(strconv.Itoa(s.Lines))
	b.WriteString(" lines, ")
	b.WriteString(strconv.Itoa(len(s.Symbols)))
	b.WriteString(" symbols]\n")
	for _, sym := range s.Symbols {
		b.WriteString("  ")
		b.WriteString(sym.Kind)
		b.WriteString(" ")
		b.WriteString(sym.Name)
		b.WriteString(" :")
		b.WriteString(strconv.Itoa(sym.Line))
		if sym.Params != "" {
			b.WriteString(" ")
			b.WriteString(sym.Params)
		}
		b.WriteString("\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// NotIndexableNote is the human-facing explanation Render deliberately does not
// emit. Presentation layers (the `kern compact` CLI, the kern_compact_file MCP
// handler) print it when a summary renders empty, so an operator can tell
// "no symbols" from "tool broken" while the machine signal stays empty.
func NotIndexableNote(path string, content []byte) string {
	lines := len(strings.Split(string(content), "\n"))
	return fmt.Sprintf("%s [no symbol summary — not indexable code (no detectable language), %d lines]", path, lines)
}

func paramSnippet(line string) string {
	idx := strings.IndexByte(line, '(')
	if idx < 0 {
		return ""
	}
	end := strings.IndexByte(line[idx:], ')')
	if end < 0 {
		return ""
	}
	p := strings.TrimSpace(line[idx : idx+end+1])
	if len(p) > 80 {
		p = p[:77] + "..."
	}
	return p
}

func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// MaxReadFileBytes is the largest file allowed to be loaded for summarization (10MB).
const MaxReadFileBytes = 10 * 1024 * 1024

// ReadFile reads a file for summarization, verifying that it is a regular file
// within the size bound. Unchanged files (same size:mtime stat) are served
// from the shared file-content cache; only a miss reads the disk. All tiers
// (full/folded/summary) render AFTER the read, so every tier benefits.
func ReadFile(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if fi.Size() > MaxReadFileBytes {
		return nil, fmt.Errorf("%s exceeds maximum size (%d bytes > %d)", path, fi.Size(), MaxReadFileBytes)
	}
	// The stat above IS the cache's freshness check: pass it through so a hit
	// costs no extra syscall and the stored entry is tagged with the version
	// the bytes were read under.
	if b, ok := filecache.Default.Get(path, fi); ok {
		return b, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// Credential-shaped files are refused by the compact tool before they
	// reach the cache; the same guard here keeps them out of the shared cache
	// for every other read path.
	if !fsutil.LooksLikeCredentialFile(path) {
		filecache.Default.Put(path, b, fi)
	}
	return b, nil
}

// ReadAllLines is a small helper used by the project walker.
func ReadAllLines(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	return lines, sc.Err()
}
