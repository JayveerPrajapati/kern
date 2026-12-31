package verification

import (
	"strings"
	"testing"

	"github.com/JayveerPrajapati/kern/internal/eval"
)

func TestCompressDiagnostics_DeduplicatesAndRetainsEvidence(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 25; i++ {
		b.WriteString("pkg/a.go:10:2: unused import \"fmt\"\n")
	}
	b.WriteString("info: build finished in 1.2s\n")
	b.WriteString("[proptest:rapid] property=\"TestRev\" shrunk=\"x=-1\" replay=\"-rapid.seed=42\"\n")
	b.WriteString("domain/entry.go:10: [pure-domain] effect:fs (Entry -> os.ReadFile)\n")
	raw := b.String()

	compressed := CompressDiagnostics(raw, 120)
	if !strings.Contains(compressed, "(and 24 similar occurrences)") {
		t.Fatalf("expected collapsed duplicates, got:\n%s", compressed)
	}

	h := eval.NewEvalHarness([]eval.Sample{
		{
			Name:      "diag-compression",
			Baseline:  raw,
			Candidate: compressed,
			CriticalEvidence: []string{
				"pkg/a.go:10:2:",
				"-rapid.seed=42",
				"effect:fs",
			},
		},
	}, 0, nil)
	res := h.Run()
	if res.EvidenceRetention != 1.0 {
		t.Fatalf("EvidenceRetention = %v, want 1.0\ncompressed:\n%s", res.EvidenceRetention, compressed)
	}
}
