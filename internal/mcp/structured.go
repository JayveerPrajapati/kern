package mcp

import (
	"strings"

	"github.com/JayveerPrajapati/kern/internal/mcp/provenance"
)

// buildStructuredContent constructs a compact, typed MCP structuredContent
// object for tools that advertise OutputSchema, allowing agents to consume
// lines, summary, and provenance without regexing prose. Only properties
// declared by the tool's OutputSchema are emitted, and declared collection
// properties are always present (empty arrays instead of omitted keys) so
// strict structured-output clients validate the payload.
func buildStructuredContent(name, text string, prov *provenance.Provenance) map[string]any {
	t, ok := toolByName[name]
	if !ok || t.OutputSchema == nil {
		return nil
	}
	props, _ := t.OutputSchema["properties"].(map[string]any)
	var lines []string
	summary := ""
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		tr := strings.TrimSpace(raw)
		if tr == "" {
			continue
		}
		if summary == "" {
			summary = tr
		}
		lines = append(lines, raw)
	}
	if lines == nil {
		lines = []string{}
	}
	sc := map[string]any{
		"tool":    name,
		"summary": summary,
		"lines":   lines,
	}
	if _, declared := props["symbols"]; declared {
		syms := []provenance.SymbolProvenance{}
		if prov != nil && len(prov.Symbols) > 0 {
			syms = prov.Symbols
		}
		sc["symbols"] = syms
	}
	for k := range sc {
		if _, declared := props[k]; !declared {
			delete(sc, k)
		}
	}
	return sc
}
