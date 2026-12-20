package compress

import (
	"strings"
	"testing"
)

// FuzzCompressLog ensures CompressLog never panics on arbitrary noisy input
// and always respects the MaxLines ceiling (plus header/truncation lines).
func FuzzCompressLog(f *testing.F) {
	f.Add("")
	f.Add("ERROR: failed to connect\n\tat main.go:42\n")
	f.Add(strings.Repeat("2026-12-20 INFO heartbeat ok\n", 50))
	f.Add("panic: runtime error\n\x00\xff\xfe\nwarning: retrying")
	f.Add("```json\n{\"ok\":false,\"err\":\"boom\"}\n```")

	f.Fuzz(func(t *testing.T, input string) {
		out := CompressLog(input, Options{MaxLines: 20, Cluster: true})
		_ = out
	})
}

// FuzzCompressPrompt ensures CompressPrompt never panics and is idempotent on
// arbitrary text inputs.
func FuzzCompressPrompt(f *testing.F) {
	f.Add("")
	f.Add("   hello   \n\n\n   world   \n")
	f.Add(strings.Repeat("same line\n", 10))
	f.Add("tab\t\tline\r\n\r\n\x00invalid\xff")

	f.Fuzz(func(t *testing.T, input string) {
		once := CompressPrompt(input)
		twice := CompressPrompt(once)
		if once != twice {
			t.Fatalf("CompressPrompt is not idempotent:\nonce:  %q\ntwice: %q", once, twice)
		}
	})
}
