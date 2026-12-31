package langparse

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strings"
)

// stripLine removes comments, string literals and triple-quoted spans from a
// line, returning the code that remains. State carried across lines (an open
// block comment or triple string) lives in st. Scanning is left-to-right so a
// comment opener inside a string (var s = "/*") or vice-versa is consumed by
// its real container and never starts a bogus span.
func stripLine(ln string, spec *langSpec, st *stripState) string {
	// Finish a block comment opened on a previous line.
	if st.inBlock {
		j := strings.Index(ln, "*/")
		if j < 0 {
			return ""
		}
		ln = ln[j+2:]
		st.inBlock = false
	}
	// Finish a triple string opened on a previous line.
	if spec.triple && st.inTriple != "" {
		j := strings.Index(ln, st.inTriple)
		if j < 0 {
			return ""
		}
		ln = ln[j+len(st.inTriple):]
		st.inTriple = ""
	}
	// Finish a Ruby heredoc opened on a previous line. The terminator
	// must appear on its own line (trimmed). Everything inside the heredoc
	// body is dropped so def/class rules never match fake code.
	if spec.heredoc && st.inHeredoc != "" {
		if strings.TrimSpace(ln) == st.inHeredoc {
			st.inHeredoc = ""
			return ""
		}
		return ""
	}
	// Finish a Rust raw string opened on a previous line. Raw-string bodies
	// are data, not code — without this, code samples embedded in test
	// fixtures (r#" ... impl A { ... } ... "#) are extracted as real
	// declarations and collide on the fail-loud duplicate gate.
	if spec.rawStr && st.inRaw != "" {
		j := strings.Index(ln, st.inRaw)
		if j < 0 {
			return ""
		}
		ln = ln[j+len(st.inRaw):]
		st.inRaw = ""
	}
	blockEnd := spec.blockEnd
	if blockEnd == "" {
		blockEnd = "*/"
	}
	var b strings.Builder
	i := 0
	start := 0 // start of code not yet appended
	drop := func(end int) {
		b.WriteString(ln[start:i])
		i = end
		start = end
	}
	finish := func() string {
		b.WriteString(ln[start:])
		return b.String()
	}
	n := len(ln)
	for i < n {
		// Line comment: the rest of the line is dropped.
		// In shell/POSIX scripts, `${#var}` is a parameter-length expansion,
		// not a comment — treating `#` as a comment drops the closing `}` and
		// corrupts brace depth for every subsequent function in the file.
		for _, c := range spec.lineComment {
			if c != "" && strings.HasPrefix(ln[i:], c) {
				if c == "#" && i >= 2 && ln[i-2] == '$' && ln[i-1] == '{' {
					continue
				}
				b.WriteString(ln[start:i])
				return b.String()
			}
		}
		// Block comment.
		if spec.block != "" && strings.HasPrefix(ln[i:], spec.block) {
			if e := strings.Index(ln[i+len(spec.block):], blockEnd); e >= 0 {
				drop(i + len(spec.block) + e + len(blockEnd))
				continue
			}
			b.WriteString(ln[start:i])
			st.inBlock = true
			return b.String()
		}
		// Triple-quoted string (Python-style).
		if spec.triple {
			matched := false
			for _, d := range []string{`"""`, `'''`} {
				if strings.HasPrefix(ln[i:], d) {
					matched = true
					if e := strings.Index(ln[i+len(d):], d); e >= 0 {
						drop(i + len(d) + e + len(d))
					} else {
						b.WriteString(ln[start:i])
						st.inTriple = d
						return b.String()
					}
					break
				}
			}
			if matched {
				continue
			}
		}
		// Rust raw string: r"..." / r#"..."# / br#"..."#. The body is data,
		// even when it contains source-looking text.
		if spec.rawStr && (ln[i] == 'r' || (ln[i] == 'b' && i+1 < n && ln[i+1] == 'r')) &&
			(i == 0 || !isIdentChar(ln[i-1])) {
			ri := i
			if ln[ri] == 'b' {
				ri++
			}
			if ri < n && ln[ri] == 'r' {
				k := ri + 1
				for k < n && ln[k] == '#' {
					k++
				}
				if k < n && ln[k] == '"' {
					closer := `"` + strings.Repeat("#", k-ri-1)
					if e := strings.Index(ln[k+1:], closer); e >= 0 {
						drop(k + 1 + e + len(closer))
						continue
					}
					b.WriteString(ln[start:i])
					st.inRaw = closer
					return b.String()
				}
			}
		}
		// Char literal ('x', '\n', b'x') vs a Rust LIFETIME ('a, 'static):
		// a lifetime is not a literal and must stay in the code stream —
		// treating it as an unterminated string swallowed the rest of the line
		// (including `{`), which corrupted brace-depth tracking and cut every
		// generic-impl body short at its first method.
		if ln[i] == '\'' {
			if end := charLiteralEnd(ln, i); end >= 0 {
				drop(end)
				continue
			}
			i++
			continue
		}
		// Plain string literal, with backslash escapes.
		if ln[i] == '"' {
			j := i + 1
			for j < n {
				if ln[j] == '\\' {
					j += 2
					if j > n {
						j = n
					}
					continue
				}
				if ln[j] == '"' {
					break
				}
				j++
			}
			if j >= n {
				// Unterminated on this line: treat the rest as a string so a
				// stray `/*`, `//` or quote inside it can't poison the scan.
				b.WriteString(ln[start:i])
				return b.String()
			}
			drop(j + 1)
			continue
		}
		// Template literal (JavaScript/TypeScript).
		if spec.backtick && ln[i] == '`' {
			if e := strings.IndexByte(ln[i+1:], '`'); e >= 0 {
				drop(i + 1 + e + 1)
				continue
			}
			b.WriteString(ln[start:i])
			return b.String()
		}
		// Ruby heredoc opener: <<IDENT, <<-IDENT, <<~IDENT.
		// Not preceded by an identifier char to avoid matching left-shift
		// (x << y, where the regex won't match due to the space, but
		// x <<y without space is still treated as heredoc — acceptable
		// edge case).
		if spec.heredoc && ln[i] == '<' && i+1 < n && ln[i+1] == '<' &&
			(i == 0 || !isIdentChar(ln[i-1])) {
			if m := heredocStartRe.FindStringSubmatch(ln[i:]); m != nil {
				b.WriteString(ln[start:i])
				st.inHeredoc = m[2]
				return b.String()
			}
		}
		i++
	}
	return finish()
}

// charLiteralEnd reports the index just past the closing quote of a C-family
// char literal starting at i, or -1 when the quote starts something else — a
// Rust lifetime ('a, 'static) or a loop label ('outer:) — which must stay in
// the code stream. Only a quote that closes within a few bytes counts, so a
// lifetime can never swallow the rest of the line.
func charLiteralEnd(ln string, i int) int {
	n := len(ln)
	j := i + 1
	if j >= n {
		return -1
	}
	if ln[j] == '\\' {
		for k := j; k < n && k < i+12; k++ {
			switch ln[k] {
			case '\\':
				k++
			case '\'':
				return k + 1
			}
		}
		return -1
	}
	// 'x' or a multi-byte rune 'é'.
	if j+1 < n && ln[j+1] == '\'' {
		return j + 2
	}
	if j+2 < n && ln[j+2] == '\'' {
		return j + 3
	}
	return -1
}

func braceDelta(clean string) (opens, closes int) {
	for _, r := range clean {
		switch r {
		case '{':
			opens++
		case '}':
			closes++
		}
	}
	return
}

func isIdentChar(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func leadingSpaces(s string) int {
	n := 0
	for n < len(s) && s[n] == ' ' {
		n++
	}
	return n
}

type typeDecl struct {
	sym     Symbol
	bodyEnd int // exclusive line index
}

// extractForeign extracts symbols, call edges and inheritance edges from a
// non-Go source file. In the default build (tree-sitter compiled in) it uses
// tree-sitter for precise AST-based extraction; under -tags notreesitter it
// falls back to regex-based heuristics.

var (
	// reJavaImport matches a single-line Java import: optional `static`,
	// then a dotted chain of identifiers optionally ending in `.*`. Group 1
	// is the full dotted chain (wildcard included).
	reJavaImport = regexp.MustCompile(`^\s*import\s+(?:static\s+)?([A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*|\.[*])*)\s*;`)
)

// foreignImports extracts package imports for foreign languages whose import
// syntax is a simple single-line statement (currently Java). Go imports are
// extracted by goast.go; other languages are not yet covered. Returns nil
// when the language has no import extraction.
func ForeignImports(src []byte, lang string) []ImportEdge {
	switch lang {
	case "python", "javascript", "typescript":
		return foreignNamedImports(src, lang)
	case "java":
		var out []ImportEdge
		for _, ln := range bytes.Split(src, []byte("\n")) {
			m := reJavaImport.FindSubmatch(ln)
			if m == nil {
				continue
			}
			line := string(ln)
			isStatic := strings.HasPrefix(strings.TrimSpace(line), "import static")
			if pkg := javaPackagePath(string(m[1]), isStatic); pkg != "" {
				// Java import statements are single-line, anchored and
				// comment-stripped: as reliable as the Go AST imports.
				out = append(out, ImportEdge{Path: pkg, Confidence: ConfidenceHigh})
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	}
	return nil
}

// javaPackagePath normalizes a Java import to its package path so boundary
// rules match against directories, not types:
//   - "a.b.*" (wildcard) is already a package.
//   - "a.b.C" names a type; the trailing type segment is dropped.
//   - "a.b.C.m" (static member) drops the member and the type.
func javaPackagePath(full string, isStatic bool) string {
	if strings.HasSuffix(full, ".*") {
		return strings.TrimSuffix(full, ".*")
	}
	n := 1
	if isStatic {
		n = 2
	}
	for i := 0; i < n; i++ {
		if j := strings.LastIndexByte(full, '.'); j > 0 {
			full = full[:j]
		}
	}
	return full
}

// TSExtract is the injected tree-sitter extractor: it lives in internal/index
// (which owns the tree-sitter driver) and is passed in by index call sites so
// langparse never imports index. A nil tsExtract falls back to the pure
// regex extractor.
type TSExtract func(rel string, src []byte, lang string) ([]Symbol, map[string][]CallEdge, map[string][]string, *Pkg, error)

// ExtractForeign extracts symbols, call edges, inheritance and package info
// for a non-Go file. It tries the injected tree-sitter extractor first;
// entry points (routes, annotations) still come from the regex entry rules,
// so they are merged in to keep routes searchable.
func ExtractForeign(rel string, src []byte, lang string, tsExtract TSExtract) ([]Symbol, map[string][]CallEdge, map[string][]string, *Pkg, error) {
	// Try tree-sitter first if available. Tree-sitter handles definitions and
	// call edges precisely; entry points (routes, annotations) still come from
	// the regex entry rules, so merge them in to keep routes searchable.
	imports := ForeignImports(src, lang)
	if tsExtract == nil {
		return ExtractForeignRegex(rel, src, lang)
	}
	//nolint:staticcheck // SA4023: tree-sitter branch only reachable in the default (tree-sitter) build
	if syms, calls, inherits, pkg, err := tsExtract(rel, src, lang); err == nil {
		if pkg != nil {
			pkg.Imports = imports
			pkg.Exports = foreignExports(src, lang)
		}
		src = sfcScript(rel, src)
		if len(bytes.TrimSpace(src)) != 0 {
			spec := specs[lang]
			if spec == nil {
				return syms, calls, inherits, pkg, nil
			}
			f := Analyze(src, spec)
			// Rebuild the type table from tree-sitter symbols so entry rules can
			// resolve method receivers (UserController.list) the same way the
			// regex path does.
			var types []typeDecl
			for i := range syms {
				if TypeKinds[syms[i].Kind] {
					types = append(types, typeDecl{sym: syms[i], bodyEnd: syms[i].End})
				}
			}
			syms = append(syms, extractEntries(f, spec, types, syms, rel, lang)...)
		}
		return syms, calls, inherits, pkg, nil
	}

	// Fallback to regex-based extraction.
	return ExtractForeignRegex(rel, src, lang)
}

// extractForeignRegex is the pure regex/heuristic extractor for foreign
// languages — the -tags notreesitter path, split out of extractForeign so
// the parity gate can compare it against tsExtract on the shared fixture
// corpus: the regex graph is a documented lower-fidelity subset — shared
// symbols/edges agree with regex confidence <= ts confidence; regex-only
// output is limited to documented artifacts (see parity_test.go).
func ExtractForeignRegex(rel string, src []byte, lang string) ([]Symbol, map[string][]CallEdge, map[string][]string, *Pkg, error) {
	imports := ForeignImports(src, lang)
	src = sfcScript(rel, src)
	if len(bytes.TrimSpace(src)) == 0 {
		return nil, nil, nil, nil, nil
	}
	spec := specs[lang]
	if spec == nil {
		return nil, nil, nil, nil, nil
	}
	// Machine-generated JSON/YAML (lockfiles, oversized result dumps) would
	// flood the index with prop-kind keys — skip them entirely.
	if (lang == "json" || lang == "yaml") && noisyDataFile(rel, len(src)) {
		return nil, nil, nil, nil, nil
	}
	f := Analyze(src, spec)
	calls := map[string][]CallEdge{}
	inherits := map[string][]string{}
	var syms []Symbol
	var types []typeDecl
	// CSS is redeclarative: the same class/id/property is legitimately
	// re-selected in compound and pseudo selectors on different lines —
	// keep the first occurrence per (kind, name), mirroring the tree-sitter
	// extractor's cssSeen dedupe in internal/index/treesitter.go so
	// tree-sitter/regex parity holds and the fail-loud duplicate gate never
	// fires on valid CSS. @keyframes names (func) stay gated — a repeated
	// name is a real CSS error.
	cssSeen := map[string]bool{}
	n := len(f.lines)

	for i := 0; i < n; i++ {
		trimmed := strings.TrimSpace(f.lines[i])
		if trimmed == "" || f.com[i] {
			continue
		}
		// Skip lines whose stripped form is empty (code inside heredocs,
		// block comments, or triple strings produces no clean code).
		if strings.TrimSpace(f.clean[i]) == "" {
			continue
		}
		rule, m := matchRule(f.lines[i], spec)
		if rule == nil {
			continue
		}
		// Python typing stubs: a def whose decorator stack (the @-lines
		// directly above it) contains a literal @overload / @typing.overload
		// is a signature only — the real implementation (defined separately)
		// owns the identity. Skip the stub so it cannot collide with the impl
		// on the fail-loud duplicate gate (parity with the tree-sitter
		// extractor in internal/index/treesitter.go).
		if lang == "python" && rule.isDef && isPythonOverloadStub(f, i) {
			continue
		}
		name := m[len(m)-1]
		if lang == "css" && rule.kind != "func" {
			key := rule.kind + "\x00" + name
			if cssSeen[key] {
				continue
			}
			cssSeen[key] = true
		}
		sym := Symbol{
			Kind:       rule.kind,
			Name:       name,
			File:       rel,
			Line:       i + 1,
			Lang:       lang,
			Confidence: ConfidenceHigh,
		}
		bodyEnd := bodyEndFor(i, f, spec)
		if bodyEnd > 0 {
			sym.End = bodyEnd
		} else {
			sym.End = i + 1
		}
		// Rust impl blocks are keyed by the implemented type plus the
		// normalized header: `impl From<String> for Failure` and
		// `impl From<u8> for Failure` both implement Failure but are
		// different blocks. Without this they share one identity and trip
		// the fail-loud duplicate gate. Outer is the discriminator and never
		// joins FullName, so graph keys are unchanged.
		if rule.kind == "impl" {
			if selfType, disc := ImplIdentity(implHeaderLines(f, i, bodyEnd)); selfType != "" {
				sym.Name = selfType
				sym.Outer = disc
			}
		}
		if rule.recv > 0 {
			sym.Kind = "method"
			sym.Receiver = m[rule.recv]
		} else if rule.isDef {
			// A method or nested def resolves its receiver to the nearest
			// enclosing container. Innermost container wins: a class enclosing
			// line i, or an enclosing func/method.
			var candType, candTypeOuter string
			candTypeLine := -1
			for j := len(types) - 1; j >= 0; j-- {
				t := types[j]
				if TypeKinds[t.sym.Kind] && i >= t.sym.Line && (t.bodyEnd == 0 || i < t.bodyEnd) {
					candType = t.sym.Name
					candTypeOuter = t.sym.Outer
					candTypeLine = t.sym.Line
					break
				}
			}
			var candFunc string
			candFuncLine := -1
			// OuterMOST enclosing function wins, matching the tree-sitter
			// extractor (FindReceiver): a helper nested two levels deep
			// (`gen` inside `_factory` inside a test method) must key on the
			// method, not the shared inner closure name, or same-named
			// helpers in different methods collapse into one identity.
			for j := 0; j < len(syms); j++ {
				s := syms[j]
				if (s.Kind == "func" || s.Kind == "method") && i >= s.Line && (s.End == 0 || i < s.End) {
					candFunc = s.Name
					candFuncLine = s.Line
					break
				}
			}
			recv := candType
			if candFuncLine > candTypeLine {
				recv = candFunc
			}
			if recv != "" {
				sym.Kind = "method"
				sym.Receiver = recv
				// A method declared inside an impl block inherits that
				// block's discriminator: `impl From<String> for Failure` and
				// `impl From<u8> for Failure` both hold `fn from`, which are
				// distinct declarations even though the receiver type is the
				// same. Outer never joins FullName, so graph keys are
				// unchanged.
				if recv == candType {
					sym.Outer = candTypeOuter
				}
			} else if sym.Kind == "method" {
				sym.Kind = "func"
			}
		}
		// Extract inheritance for type declarations (class/interface/enum).
		if TypeKinds[rule.kind] {
			scanInheritsRegex(f, i, bodyEnd, name, lang, inherits)
		}
		if rule.isDef {
			if bodyEnd > 0 {
				// Java declares types explicitly: per-method local-type
				// tracking promotes it to "resolved" precision (v.method()
				// recorded as Type.method(), binding cross-file by name like
				// Go's resolveCallee). Others keep the heuristic path.
				var lt map[string]string
				if lang == "java" {
					lt = collectJavaLocalTypes(f, i, bodyEnd, spec)
				}
				fullName := sym.FullName()
				for j := i; j < bodyEnd && j < n; j++ {
					before := len(calls[fullName])
					if lt != nil {
						scanCallsResolved(f, j, fullName, calls, spec, lt)
					} else {
						scanCalls(f, j, fullName, calls, spec)
					}
					// On the declaration line itself, callRe matches the
					// method's own signature (e.g. `def helper_rb(x)` or
					// `int helperJava(int x)`). scanCallsInner only skips
					// full == fullName, which misses bare method names when
					// fullName carries a receiver prefix.
					if j == i && len(calls[fullName]) > before {
						kept := calls[fullName][:before]
						for _, edge := range calls[fullName][before:] {
							if edge.Target == sym.Name {
								continue
							}
							kept = append(kept, edge)
						}
						if len(kept) == 0 {
							delete(calls, fullName)
						} else {
							calls[fullName] = kept
						}
					}
				}
			}
		} else {
			types = append(types, typeDecl{sym: sym, bodyEnd: bodyEnd})
		}
		syms = append(syms, sym)
	}

	syms = append(syms, extractEntries(f, spec, types, syms, rel, lang)...)
	if lang == "shell" {
		scanShellCalls(f, syms, calls, spec)
	}
	dedupeCalls(calls)
	pkg := &Pkg{
		Name:    filepath.Base(filepath.Dir(rel)),
		Path:    filepath.Dir(rel),
		Files:   []string{rel},
		Lang:    lang,
		Imports: imports,
		Exports: foreignExports(src, lang),
	}
	calls = AttributeTopLevelCalls(rel, src, lang, syms, calls)
	return syms, calls, inherits, pkg, nil
}

// isPythonOverloadStub reports whether the declaration on line i of f sits
// under a decorator stack containing a literal @overload or @typing.overload.
// Decorators bind to the immediately-following def, so the stack is the run
// of @-lines directly above i (blank and comment lines are transparent); the
// run ends at the first line that is none of those — e.g. the previous def —
// which is what keeps an @overload decorating an earlier stub from bleeding
// onto the real implementation below it.
func isPythonOverloadStub(f *ffile, i int) bool {
	for j := i - 1; j >= 0; j-- {
		if f.blank[j] || f.com[j] {
			continue
		}
		// f.clean strips comments/strings, so "@overload  # type: ignore"
		// still matches the literal form.
		t := strings.TrimSpace(f.clean[j])
		if !strings.HasPrefix(t, "@") {
			return false
		}
		if t == "@overload" || t == "@typing.overload" {
			return true
		}
	}
	return false
}

// AttributeTopLevelCalls records calls OUTSIDE any symbol body (top-level
// statements, anonymous callbacks like el.addEventListener("evt", () =>
// handler())) with the file itself as caller, keyed "file:<rel>" — the
// graph's file-node ID, so WhoCalls/WhatDependsOn resolve them instead of
// reporting the callee as isolated (e2e round 2, P0-2). Shared by the
// regex and tree-sitter extractors so the parity gate stays balanced.
func AttributeTopLevelCalls(rel string, src []byte, lang string, syms []Symbol, calls map[string][]CallEdge) map[string][]CallEdge {
	// Documentation files (markdown/HTML) must never own call edges: an
	// identifier mention in prose is not a caller. Without this guard,
	// export_graph.html and docs/adr/*.md landed in every blast radius and
	// WhoCalls set; the file nodes stay, only their bogus edges are cut.
	if IsDocFile(rel) {
		return calls
	}
	spec := specs[lang]
	if spec == nil || calls == nil {
		return calls
	}
	src = sfcScript(rel, src)
	if len(bytes.TrimSpace(src)) == 0 {
		return calls
	}
	f := Analyze(src, spec)
	n := len(f.lines)
	covered := make([]bool, n)
	for _, s := range syms {
		// Only def-like symbols (the kinds whose bodies the main scan loop
		// attributes calls to) cover lines. A top-level const's brace-depth
		// End can swallow following callback lines; those must stay
		// unattributed so the file owns their calls.
		if s.File != rel || s.End < s.Line || (s.Kind != "func" && s.Kind != "method") {
			continue
		}
		for j := s.Line - 1; j < s.End && j < n; j++ {
			covered[j] = true
		}
	}
	owner := "file:" + rel
	for j := 0; j < n; j++ {
		if covered[j] || f.blank[j] || f.com[j] || strings.TrimSpace(f.clean[j]) == "" {
			continue
		}
		// Type declaration lines ("class Child(Greeter):") are not statements:
		// their parenthesized bases must not read as file-owned calls. Same
		// for def headers ("def __init__(self, x: int) -> None: ..."): they
		// are declarations, never call sites — an @overload stub skipped by
		// the extractor leaves its header uncovered, and without this guard
		// the header's name+parens would mint a spurious file-owned call.
		if rule, _ := matchRule(f.lines[j], spec); rule != nil && (TypeKinds[rule.kind] || rule.isDef) {
			continue
		}
		scanCalls(f, j, owner, calls, spec)
	}
	dedupeCalls(calls)
	return calls
}

func matchRule(line string, spec *langSpec) (*declRule, []string) {
	for i := range spec.rules {
		rule := &spec.rules[i]
		m := rule.re.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		name := m[1]
		if spec.kw[name] {
			continue
		}
		return rule, m
	}
	return nil, nil
}

// indentHeaderEnd returns the last line index of an indentation-scoped
// declaration header (Python/Ruby). A header continues while a bracket is
// open or the line ends with a backslash, and ends at the first line that
// closes all brackets without a continuation. Brackets inside string
// literals are ignored. Falls back to i when the brackets never balance
// (malformed source).
func indentHeaderEnd(i int, f *ffile) int {
	depth := 0
	inStr := byte(0)
	escaped := false
	for j := i; j < len(f.lines); j++ {
		line := f.clean[j]
		for k := 0; k < len(line); k++ {
			c := line[k]
			if inStr != 0 {
				if escaped {
					escaped = false
					continue
				}
				if c == '\\' {
					escaped = true
					continue
				}
				if c == inStr {
					inStr = 0
				}
				continue
			}
			switch c {
			case '\'', '"':
				inStr = c
			case '(', '[', '{':
				depth++
			case ')', ']', '}':
				if depth > 0 {
					depth--
				}
			}
		}
		// A header line never carries an unterminated string; stop treating
		// the next line as its continuation.
		inStr = 0
		escaped = false
		if depth == 0 && !strings.HasSuffix(strings.TrimSpace(line), "\\") {
			return j
		}
	}
	return i
}

// implHeaderLines reconstructs a declaration header from source lines,
// stopping at the opening brace (or at bodyEnd for headers without one).
func implHeaderLines(f *ffile, i, bodyEnd int) string {
	var b strings.Builder
	for j := i; j < len(f.lines) && (bodyEnd == 0 || j < bodyEnd); j++ {
		if f.blank[j] || f.com[j] {
			continue
		}
		b.WriteString(f.clean[j])
		b.WriteByte(' ')
		if strings.Contains(f.clean[j], "{") {
			break
		}
	}
	return b.String()
}

func bodyEndFor(i int, f *ffile, spec *langSpec) int {
	if spec.indent {
		base := f.indent[i]
		// A declaration header may span several lines inside brackets or
		// with a trailing backslash (Python/Ruby):
		//
		//     async def test_x(
		//         self, a, b
		//     ) -> None:
		//
		// The dedent scan must start at the body, not at the header's
		// closing line — otherwise End stops before the body and a nested
		// def loses its enclosing-function receiver, collapsing same-named
		// helpers onto the class identity (duplicate-symbol conflict).
		for j := indentHeaderEnd(i, f) + 1; j < len(f.lines); j++ {
			if f.blank[j] || f.com[j] {
				continue
			}
			if f.indent[j] <= base {
				return j
			}
		}
		return len(f.lines)
	}
	base := f.preD[i]
	// A self-contained declaration line — balanced braces with the opening
	// brace on the line (single-line JS/TS functions), a ;-terminated
	// declaration (Rust trait / C-family / Java / C# method headers, struct
	// forward declarations), or a brace-less assignment whose
	// arrow/expression body ends on the line (const square = (n) => n * n)
	// — has no separate body: the depth scan below would take a LATER line's
	// opening brace for this symbol's body and swallow the rest of the file
	// (V8 spurious edges; JS/TS class methods misbound to a preceding
	// arrow's receiver, Rust impl methods to a preceding trait
	// declaration). Header lines that genuinely continue (class Foo /
	// extends Bar / {) have none of these markers and still fall through to
	// the depth scan.
	if f.postD[i] == base {
		clean := f.clean[i]
		if strings.Contains(clean, "{") ||
			strings.HasSuffix(strings.TrimSpace(clean), ";") ||
			strings.Contains(clean, "=") {
			return i + 1
		}
	}
	// The body opens when depth first exceeds base. If the opening brace is
	// on the declaration line itself (postD[i] > base), the body starts
	// here. Otherwise the brace may be on a subsequent line (e.g.
	// "class Foo\nextends Bar\n{") and we must skip past header lines
	// until depth exceeds base.
	started := f.postD[i] > base
	for j := i + 1; j < len(f.lines); j++ {
		if !started && f.postD[j] > base {
			started = true
		}
		if started && f.postD[j] <= base {
			return j
		}
	}
	if started {
		return len(f.lines)
	}
	return i + 1
}

func enclosingType(line int, types []typeDecl) string {
	for i := len(types) - 1; i >= 0; i-- {
		t := types[i]
		if !TypeKinds[t.sym.Kind] {
			continue
		}
		if line >= t.sym.Line && (t.bodyEnd == 0 || line < t.bodyEnd) {
			return t.sym.Name
		}
	}
	return ""
}

func scanCalls(f *ffile, i int, owner string, calls map[string][]CallEdge, spec *langSpec) {
	scanCallsInner(f, i, owner, calls, spec, nil)
}

// scanCallsResolved is scanCalls with receiver-var calls rewritten through a
// per-method local-types map before recording: v.method(...) is recorded as
// Type.method(...) when v is a known local of type Type. It drives Java's
// "resolved" precision tier (see java_resolve.go).
func scanCallsResolved(f *ffile, i int, owner string, calls map[string][]CallEdge, spec *langSpec, lt map[string]string) {
	scanCallsInner(f, i, owner, calls, spec, lt)
}

func scanCallsInner(f *ffile, i int, owner string, calls map[string][]CallEdge, spec *langSpec, lt map[string]string) {
	trimmed := strings.TrimSpace(f.lines[i])
	if trimmed == "" || f.com[i] {
		return
	}
	if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "@") {
		return
	}
	// No early-return on declaration lines: a line can declare AND call
	// (foo(function cb(){}), or same-line bodies like function foo() {
	// return bar() }). The self-call check below (full == owner) and the
	// keyword filter handle those cases.
	for _, m := range callRe.FindAllStringSubmatch(f.clean[i], -1) {
		first := m[1]
		full := strings.TrimSpace(strings.TrimSuffix(m[0], "("))
		// callRe tolerates generic type arguments between the callee and the
		// paren (useInfiniteData<UserDto>(...)); drop the <...> part so the
		// recorded callee is the bare name and resolves like a non-generic
		// call. No-op for plain calls.
		full = stripGenerics(full)
		if spec.kw[first] {
			if !strings.Contains(full, ".") {
				continue
			}
			last := full[strings.LastIndexByte(full, '.')+1:]
			if spec.kw[last] {
				continue
			}
			full = last
		}
		// Resolve a known receiver variable to its declared type before the
		// self-call check so a call through a local (app.run()) is still seen
		// as a self-call. A nil lt is a no-op for other languages.
		if lt != nil {
			full = resolveJavaCallee(full, lt)
		}
		if full == owner {
			continue
		}
		// Bound the recorded callee on pathological regex matches only:
		// the calls column is TEXT (unbounded in every store), and the old
		// 80-char cut silently unlinked cross-package edges whose qualified
		// names routinely exceed 80 chars. 512 bounds memory while keeping
		// real-world qualified names intact.
		const maxCalleeLen = 512
		if len(full) > maxCalleeLen {
			full = full[:maxCalleeLen]
		}
		// Regex-extracted calls are name-heuristic: the pattern can match
		// inside strings/edge cases, and callees are never type-resolved
		// except through the Java local-types tier. MEDIUM either way.
		calls[owner] = append(calls[owner], CallEdge{Target: full, Confidence: ConfidenceMedium})
	}
}

// scanShellCalls extracts bare-command invocations of shell functions defined
// in the same file (shell calls omit parentheses, so callRe misses them).
func scanShellCalls(f *ffile, syms []Symbol, calls map[string][]CallEdge, spec *langSpec) {
	known := map[string]bool{}
	for _, s := range syms {
		if s.Kind == "func" && s.Name != "" {
			known[s.Name] = true
		}
	}
	if len(known) == 0 {
		return
	}
	for _, s := range syms {
		if s.Kind != "func" || s.Line <= 0 || s.End <= s.Line {
			continue
		}
		owner := s.FullName()
		for j := s.Line; j < s.End && j < len(f.clean); j++ {
			trimmed := strings.TrimSpace(f.lines[j])
			if trimmed == "" || f.com[j] || strings.HasPrefix(trimmed, "#") {
				continue
			}
			// Split on shell command separators so `a; helper_sh`, `x | helper_sh`,
			// `$(helper_sh)` and `if helper_sh; then` all surface the command token.
			line := f.clean[j]
			fields := strings.FieldsFunc(line, func(r rune) bool {
				return r == ';' || r == '|' || r == '&' || r == '(' || r == ')' || r == '`' || r == '{' || r == '}'
			})
			for _, seg := range fields {
				toks := strings.Fields(seg)
				if len(toks) == 0 {
					continue
				}
				cmd := toks[0]
				// Skip leading shell control keywords (e.g. `if helper_sh`).
				for len(toks) > 1 && (cmd == "if" || cmd == "elif" || cmd == "then" || cmd == "else" || cmd == "do" || cmd == "while" || cmd == "until" || cmd == "!" || cmd == "exec") {
					toks = toks[1:]
					cmd = toks[0]
				}
				if cmd == s.Name || cmd == owner || spec.kw[cmd] || !known[cmd] {
					continue
				}
				calls[owner] = append(calls[owner], CallEdge{Target: cmd, Confidence: ConfidenceMedium})
			}
		}
	}
}

func dedupeCalls(calls map[string][]CallEdge) {
	for k, v := range calls {
		seen := map[string]bool{}
		out := v[:0]
		for _, c := range v {
			if !seen[c.Target] {
				seen[c.Target] = true
				out = append(out, c)
			}
		}
		calls[k] = out
	}
}

// reJavaExtends matches "extends Foo" in a Java type declaration.
var reJavaExtends = regexp.MustCompile(`\bextends\s+([\w.]+)`)

// reJavaImplements matches "implements Foo, Bar" in a Java type declaration.
var reJavaImplements = regexp.MustCompile(`\bimplements\s+([\w.,\s]+?)(?:\s*(?:\{|$))`)

// rePythonBases matches "class Cat(Animal, Pet):" bases in Python.
var rePythonBases = regexp.MustCompile(`^\s*class\s+\w+\s*\(([^)]+)\)`)

// reRubyBase matches "class Cat < Animal".
var reRubyBase = regexp.MustCompile(`^\s*class\s+\w+\s*<\s*([\w:]+)`)

// reCSharpBase matches "class Cat : Animal, Pet" in C#.
var reCSharpBase = regexp.MustCompile(`:\s*([\w.,\s]+?)(?:\s*(?:\{|$))`)

// reTSExtends matches "extends Foo" in TypeScript/JavaScript.
var reTSExtends = regexp.MustCompile(`\bextends\s+([\w.]+)`)

// reTSImplements matches "implements Foo, Bar" in TypeScript.
var reTSImplements = regexp.MustCompile(`\bimplements\s+([\w.,\s]+?)(?:\s*(?:\{|$))`)

// rePhpExtends matches "extends Foo" in PHP.
var rePhpExtends = regexp.MustCompile(`\bextends\s+([\w\\]+)`)

// rePhpImplements matches "implements Foo, Bar" in PHP.
var rePhpImplements = regexp.MustCompile(`\bimplements\s+([\w.,\\\s]+?)(?:\s*(?:\{|$))`)

// scanInheritsRegex extracts extends/implements edges from a type declaration
// using regex heuristics. It scans the declaration line and the next few lines
// (up to the opening brace) for inheritance clauses. This is the regex
// fallback for when tree-sitter is not compiled in.
func scanInheritsRegex(f *ffile, declLine, bodyEnd int, typeName, lang string, inherits map[string][]string) {
	// Collect the declaration header: the declaration line plus any
	// continuation lines up to the opening brace (Java/C#/PHP may split
	// "class Foo\n  extends Bar\n  implements Baz {" across lines).
	var header []string
	for j := declLine; j < len(f.lines) && j < bodyEnd; j++ {
		trimmed := strings.TrimSpace(f.lines[j])
		if trimmed == "" || f.com[j] {
			continue
		}
		header = append(header, f.clean[j])
		// Stop once we see the opening brace — the class body starts here.
		if strings.Contains(f.clean[j], "{") {
			break
		}
	}
	fullHeader := strings.Join(header, " ")
	cleanHeader := stripGenerics(fullHeader)

	var bases []string
	switch lang {
	case "java":
		if m := reJavaExtends.FindStringSubmatch(cleanHeader); m != nil {
			bases = append(bases, "extends:"+BaseName(m[1]))
		}
		if m := reJavaImplements.FindStringSubmatch(cleanHeader); m != nil {
			for _, b := range strings.Split(m[1], ",") {
				b = strings.TrimSpace(b)
				if b != "" {
					bases = append(bases, "implements:"+BaseName(b))
				}
			}
		}
	case "typescript", "javascript":
		if m := reTSExtends.FindStringSubmatch(cleanHeader); m != nil {
			bases = append(bases, "extends:"+BaseName(m[1]))
		}
		if m := reTSImplements.FindStringSubmatch(cleanHeader); m != nil {
			for _, b := range strings.Split(m[1], ",") {
				b = strings.TrimSpace(b)
				if b != "" {
					bases = append(bases, "implements:"+BaseName(b))
				}
			}
		}
	case "python":
		if m := rePythonBases.FindStringSubmatch(fullHeader); m != nil {
			for _, b := range strings.Split(m[1], ",") {
				b = strings.TrimSpace(b)
				if b != "" && b != "object" {
					bases = append(bases, "extends:"+BaseName(b))
				}
			}
		}
	case "ruby":
		if m := reRubyBase.FindStringSubmatch(fullHeader); m != nil {
			bases = append(bases, "extends:"+BaseName(m[1]))
		}
	case "csharp":
		if m := reCSharpBase.FindStringSubmatch(cleanHeader); m != nil {
			for _, b := range strings.Split(m[1], ",") {
				b = strings.TrimSpace(b)
				if b != "" {
					bases = append(bases, "extends:"+BaseName(b))
				}
			}
		}
	case "php":
		if m := rePhpExtends.FindStringSubmatch(fullHeader); m != nil {
			bases = append(bases, "extends:"+BaseName(m[1]))
		}
		if m := rePhpImplements.FindStringSubmatch(fullHeader); m != nil {
			for _, b := range strings.Split(m[1], ",") {
				b = strings.TrimSpace(b)
				if b != "" {
					bases = append(bases, "implements:"+BaseName(b))
				}
			}
		}
	}
	if len(bases) > 0 {
		inherits[typeName] = append(inherits[typeName], bases...)
	}
}

// baseName extracts the last component of a qualified name
// (e.g. "com.example.Foo" -> "Foo", "Bar" -> "Bar").
func BaseName(qualified string) string {
	if i := strings.LastIndexByte(qualified, '.'); i >= 0 {
		return qualified[i+1:]
	}
	return qualified
}

// stripGenerics removes <...> generic type parameters from a declaration header,
// handling nested angle brackets, so inheritance regexes match clean identifier chains.
func stripGenerics(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch r {
		case '<':
			depth++
		case '>':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}
