package verification

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/JayveerPrajapati/kern/internal/tokenize"
)

var reLineColNum = regexp.MustCompile(`:\d+(?::\d+)?`)

// MaxDiagTokens returns the configured KERN_MAX_DIAG_TOKENS budget (0 = disabled).
func MaxDiagTokens() int {
	raw := strings.TrimSpace(os.Getenv("KERN_MAX_DIAG_TOKENS"))
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

type diagEntry struct {
	first    string
	count    int
	severity int // 0=critical/proptest/effect/error, 1=warning, 2=other
	order    int
}

func diagSeverity(line string) int {
	low := strings.ToLower(line)
	switch {
	case strings.HasPrefix(line, "[proptest:"),
		strings.Contains(low, "effect:"),
		strings.Contains(low, "[error]"),
		strings.Contains(low, "/error]"),
		strings.Contains(low, "fail"),
		strings.Contains(low, "error:"):
		return 0
	case strings.Contains(low, "warn"):
		return 1
	default:
		return 2
	}
}

func diagGroupKey(line string) string {
	// Never collapse distinct property-test counterexamples or effect chains.
	if strings.HasPrefix(line, "[proptest:") || strings.Contains(line, "effect:") {
		return line
	}
	// Strip line:col numbers and file prefix when grouping identical messages.
	norm := reLineColNum.ReplaceAllString(line, ":*")
	if _, msg, ok := strings.Cut(norm, ":*:"); ok {
		return strings.TrimSpace(msg)
	}
	return norm
}

// CompressDiagnostics deduplicates repeated errors ("and N similar occurrences"),
// sorts by severity, and enforces maxTokens while preserving critical evidence
// ([proptest:...], effect chains, and first file:line of each unique error).
func CompressDiagnostics(raw string, maxTokens int) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	groups := map[string]*diagEntry{}
	var order int
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		key := diagGroupKey(t)
		if g, ok := groups[key]; ok {
			g.count++
			continue
		}
		groups[key] = &diagEntry{
			first:    t,
			count:    1,
			severity: diagSeverity(t),
			order:    order,
		}
		order++
	}

	entries := make([]*diagEntry, 0, len(groups))
	for _, g := range groups {
		entries = append(entries, g)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].severity != entries[j].severity {
			return entries[i].severity < entries[j].severity
		}
		return entries[i].order < entries[j].order
	})

	rendered := make([]string, 0, len(entries))
	for _, g := range entries {
		if g.count > 1 {
			rendered = append(rendered, fmt.Sprintf("%s (and %d similar occurrences)", g.first, g.count-1))
		} else {
			rendered = append(rendered, g.first)
		}
	}

	if maxTokens <= 0 {
		return strings.Join(rendered, "\n")
	}

	var kept []string
	used := 0
	omitted := 0
	for _, line := range rendered {
		tok := tokenize.Count(line)
		mustKeep := strings.HasPrefix(line, "[proptest:") || strings.Contains(line, "effect:")
		if len(kept) == 0 || used+tok <= maxTokens || mustKeep {
			kept = append(kept, line)
			used += tok
		} else {
			omitted++
		}
	}
	if omitted > 0 {
		kept = append(kept, fmt.Sprintf("... (%d lower-priority lines omitted; see .kern/audit/ log)", omitted))
	}
	return strings.Join(kept, "\n")
}
