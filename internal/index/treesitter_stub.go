//go:build notreesitter || !cgo

package index

import "fmt"

// tsExtract is a stub when tree-sitter is not enabled.
func tsExtract(rel string, src []byte, lang string) ([]Symbol, map[string][]CallEdge, map[string][]string, *Pkg, error) {
	return nil, nil, nil, nil, fmt.Errorf("tree-sitter not enabled (build without -tags notreesitter to enable)")
}

// treesitterEnabled reports whether tree-sitter extraction is compiled in.
func treesitterEnabled() bool { return false }

// TreesitterEnabled reports whether the tree-sitter extractor is available in
// this build. The default build includes tree-sitter; -tags notreesitter opts
// out and falls back to regex heuristics.
func TreesitterEnabled() bool { return treesitterEnabled() }

// TreesitterGrammarCount reports how many canonical languages this build's
// tree-sitter grammars cover — zero without tree-sitter compiled in.
func TreesitterGrammarCount() int { return 0 }

// TreeSitterAvailable always returns false when tree-sitter is not enabled.
func TreeSitterAvailable(lang string) bool {
	return false
}

// ValidateSyntax is a no-op stub when tree-sitter is not compiled in.
func ValidateSyntax(file string, src []byte) (bool, error) {
	return false, nil
}

// TrimParserPool is a no-op stub when tree-sitter is not compiled in.
func TrimParserPool() {}

// TsExtract exposes the tree-sitter extractor to sibling packages (langparse
// injects it into ExtractForeign) and to external tests. Same behavior as
// tsExtract; the stub build returns the not-enabled error.
func TsExtract(rel string, src []byte, lang string) ([]Symbol, map[string][]CallEdge, map[string][]string, *Pkg, error) {
	return tsExtract(rel, src, lang)
}
