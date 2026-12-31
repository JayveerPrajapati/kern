package mcp

import "testing"

func TestParseReportedBeforeTokens(t *testing.T) {
	tests := []struct {
		name string
		out  string
		want int
	}{
		{"arrow unicode", "# Foo\ntokens: 833 → 64 (92% smaller)\n", 833},
		{"arrow ascii", "# Foo\ntokens: 440 -> 45 (90% smaller)\n", 440},
		{"missing", "# Foo\nno metrics here\n", 0},
		{"invalid", "tokens: abc → 12\n", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseReportedBeforeTokens(tc.out); got != tc.want {
				t.Fatalf("parseReportedBeforeTokens = %d, want %d", got, tc.want)
			}
		})
	}
}
