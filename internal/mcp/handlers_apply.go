package mcp

import (
	"context"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JayveerPrajapati/kern/internal/index"
	"github.com/JayveerPrajapati/kern/internal/intel"
	"github.com/JayveerPrajapati/kern/internal/lspbridge"
	mcpapply "github.com/JayveerPrajapati/kern/internal/mcp/apply"
	"github.com/JayveerPrajapati/kern/internal/whatif"
)

// editLSPDiagnosticsHook is an optional hook (overridable in tests) returning
// non-blocking LSP warnings for an edited file.
var editLSPDiagnosticsHook func(ctx context.Context, root, absPath string) []lspbridge.Diagnostic

func (s *Server) handleApply(ctx context.Context, args map[string]any) (string, error) {
	return mcpapply.Apply(ctx, mcpapply.Hooks{
		InvalidateSession: func(root string) {
			if sess := s.sessionFor(root); sess != nil {
				sess.Invalidate()
			}
		},
	}, args)
}

func (s *Server) handleEditSymbol(ctx context.Context, args map[string]any) (string, error) {
	symName := strings.TrimSpace(argString(args, "symbol"))
	replacement := argString(args, "replacement")
	if symName == "" {
		return "", fmt.Errorf("symbol is required")
	}
	if strings.TrimSpace(replacement) == "" {
		return "", fmt.Errorf("replacement is required")
	}
	root := resolveRoot(argString(args, "root"))
	ix, err := s.loadIndex(ctx, root)
	if err != nil {
		return "", err
	}
	fileHint := strings.TrimSpace(argString(args, "file"))
	paramsHint := strings.TrimSpace(argString(args, "params"))
	lineHint := 0
	if v, ok := args["line"].(float64); ok {
		lineHint = int(v)
	} else if v, ok := args["line"].(int); ok {
		lineHint = v
	}
	sym, err := findEditableSymbolOpts(ix, symName, fileHint, lineHint, paramsHint)
	if err != nil {
		return "", err
	}
	if sym.Line <= 0 || sym.End < sym.Line {
		return "", fmt.Errorf("symbol %q (%s) has no bounded line span (%d..%d)", symName, sym.File, sym.Line, sym.End)
	}
	absPath := filepath.Join(ix.Root, filepath.FromSlash(sym.File))
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", sym.File, err)
	}
	updated, err := spliceLineRange(string(raw), sym.Line, sym.End, replacement)
	if err != nil {
		return "", err
	}
	if err := validateEditedSource(sym.File, []byte(updated)); err != nil {
		return "", fmt.Errorf("syntax check failed for %s after replacing %s: %w", sym.File, sym.FullName(), err)
	}
	preview := editImpactPreview(ix, sym.FullName())
	applyArgs := map[string]any{
		"root": ix.Root,
		"edits": []any{
			map[string]any{"path": sym.File, "content": updated},
		},
	}
	if v, exists := args["dry_run"]; exists {
		applyArgs["dry_run"] = v
	}
	if v, exists := args["test"]; exists {
		applyArgs["test"] = v
	}
	out, err := s.handleApply(ctx, applyArgs)
	if err != nil {
		return "", err
	}
	var sections []string
	if preview != "" {
		sections = append(sections, preview)
	}
	sections = append(sections, out)
	if warns := collectEditLSPWarnings(ctx, ix.Root, absPath); len(warns) > 0 {
		sections = append(sections, "lsp warnings (non-blocking):\n"+strings.Join(warns, "\n"))
	}
	return strings.Join(sections, "\n"), nil
}

func collectEditLSPWarnings(ctx context.Context, root, absPath string) []string {
	var diags []lspbridge.Diagnostic
	if editLSPDiagnosticsHook != nil {
		diags = editLSPDiagnosticsHook(ctx, root, absPath)
	} else if os.Getenv("KERN_EDIT_LSP") == "1" {
		if cmd, _, found := lspbridge.DetectServer(absPath); found && len(cmd) > 0 {
			lctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			if client, err := lspbridge.StartClient(lctx, root, cmd); err == nil {
				if pulled, perr := client.PullDiagnostics(lctx, absPath); perr == nil {
					diags = pulled
				}
				_ = client.Close()
			}
			cancel()
		}
	}
	if len(diags) == 0 {
		return nil
	}
	out := make([]string, 0, len(diags))
	for _, d := range diags {
		src := d.Source
		if src == "" {
			src = "lsp"
		}
		out = append(out, fmt.Sprintf("  %s:%d:%d [%s/%s] %s", filepath.Base(absPath), d.Line, d.Col, src, d.SeverityLabel(), d.Message))
	}
	return out
}

// findEditableSymbol resolves a symbol name to exactly one declaration. A
// unique FullName (Receiver.Name) match wins; otherwise a bare Name must match
// exactly once. Ambiguous names are rejected with the candidate list instead of
// silently editing the first declaration in index order (which could mutate an
// unrelated package).
func findEditableSymbol(ix *index.Index, name string) (index.Symbol, error) {
	return findEditableSymbolOpts(ix, name, "", 0, "")
}

func findEditableSymbolOpts(ix *index.Index, name, fileHint string, lineHint int, paramsHint string) (index.Symbol, error) {
	if ix == nil {
		return index.Symbol{}, fmt.Errorf("symbol %q not found in index", name)
	}
	matchesHint := func(s index.Symbol) bool {
		if fileHint != "" && filepath.ToSlash(s.File) != filepath.ToSlash(fileHint) && !strings.HasSuffix(filepath.ToSlash(s.File), "/"+filepath.ToSlash(fileHint)) {
			return false
		}
		if lineHint > 0 && (lineHint < s.Line || lineHint > s.End) {
			return false
		}
		if paramsHint != "" && !strings.Contains(strings.Join(s.Params, ", "), paramsHint) {
			return false
		}
		return true
	}
	var fullMatches, nameMatches []index.Symbol
	seen := map[string]bool{}
	appendUnique := func(dst *[]index.Symbol, s index.Symbol) {
		if !matchesHint(s) {
			return
		}
		k := fmt.Sprintf("%s:%d:%d:%s", s.File, s.Line, s.End, s.FullName())
		if seen[k] {
			return
		}
		seen[k] = true
		*dst = append(*dst, s)
	}
	for _, s := range ix.Symbols {
		if s.FullName() == name {
			appendUnique(&fullMatches, s)
		}
	}
	if len(fullMatches) == 1 {
		return fullMatches[0], nil
	}
	if len(fullMatches) > 1 {
		return index.Symbol{}, ambiguousSymbolError(name, fullMatches)
	}
	seen = map[string]bool{}
	for _, s := range ix.Symbols {
		if s.Name == name {
			appendUnique(&nameMatches, s)
		}
	}
	switch len(nameMatches) {
	case 0:
		return index.Symbol{}, fmt.Errorf("symbol %q not found in index", name)
	case 1:
		return nameMatches[0], nil
	default:
		return index.Symbol{}, ambiguousSymbolError(name, nameMatches)
	}
}

func ambiguousSymbolError(name string, matches []index.Symbol) error {
	limit := len(matches)
	if limit > 8 {
		limit = 8
	}
	cands := make([]string, 0, limit)
	for _, m := range matches[:limit] {
		cands = append(cands, fmt.Sprintf("%s (%s:%d)", m.FullName(), m.File, m.Line))
	}
	more := ""
	if len(matches) > limit {
		more = fmt.Sprintf(", ... +%d more", len(matches)-limit)
	}
	return fmt.Errorf("symbol %q is ambiguous: %d declarations match [%s%s]; pass a qualified Receiver.Name or narrow the symbol", name, len(matches), strings.Join(cands, ", "), more)
}

// validateEditedSource rejects syntactically invalid edits before the
// transactional apply path runs. Go files are parsed with go/parser (the AST
// gate); other C-like source files get a delimiter-balance check that ignores
// comments and string literals. Unknown/other languages pass through and rely
// on kern_apply's build/test gate.
func validateEditedSource(file string, src []byte) error {
	ext := strings.ToLower(filepath.Ext(file))
	if ext == ".go" {
		fset := token.NewFileSet()
		if _, err := parser.ParseFile(fset, file, src, parser.AllErrors); err != nil {
			return err
		}
		return nil
	}
	if checked, err := index.ValidateSyntax(file, src); checked {
		return err
	}
	switch ext {
	case ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".java", ".kt", ".kts",
		".c", ".h", ".cc", ".cpp", ".cxx", ".hpp", ".cs", ".swift", ".scala",
		".dart", ".php", ".rs", ".py":
		return checkDelimiterBalance(src, ext == ".rs")
	}
	return nil
}

type delimFrame struct {
	ch   byte
	line int
}

// checkDelimiterBalance verifies (), [] and {} are balanced, skipping comments
// and quoted strings. When skipSingleQuote is true (Rust), single quotes are
// ignored so lifetimes like 'a cannot swallow surrounding brackets.
func checkDelimiterBalance(src []byte, skipSingleQuote bool) error {
	const (
		stateCode = iota
		stateLineComment
		stateBlockComment
		stateString
	)
	var stack []delimFrame
	state := stateCode
	var quote byte
	escape := false
	prevSlash := false
	line := 1

	for i := 0; i < len(src); i++ {
		c := src[i]
		if c == '\n' {
			line++
			prevSlash = false
			if state == stateLineComment {
				state = stateCode
				continue
			}
			if state == stateString && quote != '`' {
				state = stateCode
				escape = false
				continue
			}
		}
		switch state {
		case stateLineComment:
			continue
		case stateBlockComment:
			if prevSlash && c == '/' {
				state = stateCode
				prevSlash = false
				continue
			}
			prevSlash = c == '*'
			continue
		case stateString:
			if escape {
				escape = false
				continue
			}
			if c == '\\' && quote != '`' {
				escape = true
				continue
			}
			if c == quote {
				state = stateCode
			}
			continue
		}

		if prevSlash {
			prevSlash = false
			if c == '/' {
				state = stateLineComment
				continue
			}
			if c == '*' {
				state = stateBlockComment
				continue
			}
		}
		switch c {
		case '/':
			prevSlash = true
		case '"', '`':
			state = stateString
			quote = c
			escape = false
		case '\'':
			if skipSingleQuote {
				continue
			}
			state = stateString
			quote = c
			escape = false
		case '(', '{', '[':
			stack = append(stack, delimFrame{c, line})
		case ')', '}', ']':
			want := byte('(')
			if c == '}' {
				want = '{'
			} else if c == ']' {
				want = '['
			}
			if len(stack) == 0 {
				return fmt.Errorf("unmatched %q at line %d", c, line)
			}
			top := stack[len(stack)-1]
			if top.ch != want {
				return fmt.Errorf("mismatched %q at line %d (opened %q at line %d)", c, line, top.ch, top.line)
			}
			stack = stack[:len(stack)-1]
		}
	}
	if len(stack) > 0 {
		top := stack[len(stack)-1]
		return fmt.Errorf("unclosed %q at line %d", top.ch, top.line)
	}
	return nil
}

// editImpactPreview produces a deterministic read-only blast-radius preview of
// changing the symbol by signature before the edit is applied.
func editImpactPreview(ix *index.Index, target string) string {
	if ix == nil || target == "" {
		return ""
	}
	g := intel.FromIndex(ix)
	imp := whatif.Simulate(&g, whatif.Change{Kind: whatif.ChangeSignature, Target: target})
	var b strings.Builder
	fmt.Fprintf(&b, "Impact preview (%s): affected=%d files=%d risk=%s", target, len(imp.Affected), len(imp.Files), imp.Risk)
	if imp.Recommendation != "" {
		fmt.Fprintf(&b, " recommendation=%s", imp.Recommendation)
	}
	if len(imp.Affected) > 0 {
		limit := len(imp.Affected)
		if limit > 5 {
			limit = 5
		}
		fmt.Fprintf(&b, " affected: %s", strings.Join(imp.Affected[:limit], ", "))
		if len(imp.Affected) > limit {
			fmt.Fprintf(&b, " (+%d more)", len(imp.Affected)-limit)
		}
	}
	if len(imp.Files) > 0 {
		limit := len(imp.Files)
		if limit > 5 {
			limit = 5
		}
		fmt.Fprintf(&b, " files: %s", strings.Join(imp.Files[:limit], ", "))
		if len(imp.Files) > limit {
			fmt.Fprintf(&b, " (+%d more)", len(imp.Files)-limit)
		}
	}
	b.WriteString("\n")
	return b.String()
}

func spliceLineRange(src string, startLine, endLine int, replacement string) (string, error) {
	eol := "\n"
	if strings.Contains(src, "\r\n") {
		eol = "\r\n"
	}
	norm := strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	if startLine < 1 || endLine > len(lines) || startLine > endLine {
		return "", fmt.Errorf("line span %d..%d out of bounds (file has %d lines)", startLine, endLine, len(lines))
	}
	repNorm := strings.TrimRight(strings.ReplaceAll(replacement, "\r\n", "\n"), "\n")
	repLines := strings.Split(repNorm, "\n")

	out := make([]string, 0, len(lines)-(endLine-startLine+1)+len(repLines))
	out = append(out, lines[:startLine-1]...)
	out = append(out, repLines...)
	out = append(out, lines[endLine:]...)
	return strings.Join(out, eol), nil
}
