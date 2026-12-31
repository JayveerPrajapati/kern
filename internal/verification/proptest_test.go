package verification

import (
	"strings"
	"testing"

	"github.com/JayveerPrajapati/kern/internal/sandbox"
	"github.com/JayveerPrajapati/kern/internal/verdict"
)

func TestFoldTestOutcome_MultiEcosystemCounts(t *testing.T) {
	cases := []struct {
		name                        string
		output                      string
		wantPass, wantFail, wantSkp int
	}{
		{
			name:     "cargo",
			output:   "test result: FAILED. 12 passed; 2 failed; 1 ignored; 0 measured; 0 filtered out",
			wantPass: 12, wantFail: 2, wantSkp: 1,
		},
		{
			name:     "maven",
			output:   "Tests run: 20, Failures: 1, Errors: 2, Skipped: 3",
			wantPass: 14, wantFail: 3, wantSkp: 3,
		},
		{
			name:     "jest",
			output:   "Tests:       1 failed, 2 skipped, 9 passed, 12 total",
			wantPass: 9, wantFail: 1, wantSkp: 2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := &verdict.TestResult{}
			foldTestOutcome(res, &sandbox.Result{OK: false, Output: tc.output})
			if res.Passed != tc.wantPass || res.Failed != tc.wantFail || res.Skipped != tc.wantSkp {
				t.Fatalf("%s got (%d,%d,%d), want (%d,%d,%d)", tc.name, res.Passed, res.Failed, res.Skipped, tc.wantPass, tc.wantFail, tc.wantSkp)
			}
		})
	}
}

func TestExtractPropTestCounterexamples_AllFrameworks(t *testing.T) {
	cases := []struct {
		name      string
		log       string
		framework string
		wantInput string
		wantReply string
	}{
		{
			name:      "rapid",
			log:       "[rapid] failed after 3 tests: Error: negative balance\n[rapid] draw x = -5\nreproduce: go test -run TestBalance -rapid.seed=123456789",
			framework: "rapid",
			wantInput: "[rapid] draw x = -5",
			wantReply: "-rapid.seed=123456789",
		},
		{
			name:      "hypothesis",
			log:       "Falsifying example: test_roundtrip(\n    x='',\n)\nAssertionError: empty\n@reproduce_failure('6.98.0', b'AA==')",
			framework: "hypothesis",
			wantInput: "x='',",
			wantReply: "@reproduce_failure('6.98.0', b'AA==')",
		},
		{
			name:      "fast-check",
			log:       "Property failed after 17 tests\n{ seed: -42, path: \"0:1\", endOnFailure: true }\nCounterexample: [0, -1]\nGot error: invariant broken",
			framework: "fast-check",
			wantInput: "[0, -1]",
			wantReply: "seed: -42",
		},
		{
			name:      "proptest",
			log:       "Test failed: assertion failed: x >= 0\nminimal failing input: x = -1\nseed = 0xdeadbeef",
			framework: "proptest",
			wantInput: "x = -1",
			wantReply: "seed=0xdeadbeef",
		},
		{
			name:      "jqwik",
			log:       "jqwik\ntries = 100\nseed = 987654321\nsample = [-99]",
			framework: "jqwik",
			wantInput: "sample = [-99]",
			wantReply: "seed = 987654321",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractPropTestCounterexamples(tc.log)
			if len(got) == 0 {
				t.Fatalf("expected counterexample for %s", tc.name)
			}
			summary := FormatPropTestSummary(got)
			if !strings.Contains(summary, tc.framework) || !strings.Contains(summary, tc.wantInput) || !strings.Contains(summary, tc.wantReply) {
				t.Fatalf("unexpected summary for %s:\n%s", tc.name, summary)
			}
			if len(strings.Fields(summary)) >= 150 {
				t.Fatalf("summary exceeded 150 tokens: %d", len(strings.Fields(summary)))
			}
		})
	}
}
