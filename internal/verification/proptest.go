package verification

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// PropTestFailure is a structured counterexample extracted from a property-based test failure log.
type PropTestFailure struct {
	Framework   string
	Property    string
	ShrunkInput string
	Invariant   string
	ReplayCmd   string
}

var (
	reCargoSummary = regexp.MustCompile(`test result:\s+\w+\.\s+(\d+)\s+passed;\s+(\d+)\s+failed;\s+(\d+)\s+ignored`)
	reMavenSummary = regexp.MustCompile(`Tests run:\s*(\d+),\s*Failures:\s*(\d+),\s*Errors:\s*(\d+)(?:,\s*Skipped:\s*(\d+))?`)
	reJestTests    = regexp.MustCompile(`Tests:\s+(?:(\d+)\s+failed,\s*)?(?:(\d+)\s+skipped,\s*)?(\d+)\s+passed`)
	reRapidSeed    = regexp.MustCompile(`-rapid\.seed=([^\s]+)`)
	reFCSeed       = regexp.MustCompile(`\{\s*seed:\s*(-?\d+)[^}]*\}`)
	reProptestSeed = regexp.MustCompile(`(?i)seed(?:\s+was)?\s*[:=]?\s*([0-9a-fx]+)`)
)

func parseCargoTestSummary(output string) (passed, failed, skipped int, found bool) {
	for _, m := range reCargoSummary.FindAllStringSubmatch(output, -1) {
		p, _ := strconv.Atoi(m[1])
		f, _ := strconv.Atoi(m[2])
		s, _ := strconv.Atoi(m[3])
		passed += p
		failed += f
		skipped += s
		found = true
	}
	return passed, failed, skipped, found
}

func parseMavenGradleSummary(output string) (passed, failed, skipped int, found bool) {
	for _, m := range reMavenSummary.FindAllStringSubmatch(output, -1) {
		run, _ := strconv.Atoi(m[1])
		fail, _ := strconv.Atoi(m[2])
		errs, _ := strconv.Atoi(m[3])
		skip, _ := strconv.Atoi(m[4])
		f := fail + errs
		p := run - f - skip
		if p < 0 {
			p = 0
		}
		passed += p
		failed += f
		skipped += skip
		found = true
	}
	return passed, failed, skipped, found
}

func parseJestVitestSummary(output string) (passed, failed, skipped int, found bool) {
	m := reJestTests.FindStringSubmatch(output)
	if len(m) == 0 {
		return 0, 0, 0, false
	}
	f, _ := strconv.Atoi(m[1])
	s, _ := strconv.Atoi(m[2])
	p, _ := strconv.Atoi(m[3])
	return p, f, s, true
}

// ExtractPropTestCounterexamples extracts compact counterexamples from rapid,
// jqwik, hypothesis, fast-check, and proptest failure logs.
func ExtractPropTestCounterexamples(output string) []PropTestFailure {
	lines := strings.Split(output, "\n")
	var out []PropTestFailure

	// 1. rapid (Go)
	for i, l := range lines {
		if strings.Contains(l, "[rapid]") && strings.Contains(l, "failed") {
			f := PropTestFailure{Framework: "rapid", Property: strings.TrimSpace(l)}
			if m := reRapidSeed.FindStringSubmatch(output); len(m) > 1 {
				f.ReplayCmd = "-rapid.seed=" + m[1]
			}
			for j := i + 1; j < len(lines) && j <= i+8; j++ {
				t := strings.TrimSpace(lines[j])
				if strings.HasPrefix(t, "[rapid] draw ") || strings.Contains(t, "=") {
					if f.ShrunkInput == "" {
						f.ShrunkInput = t
					}
				}
				if strings.Contains(t, "Error:") || strings.Contains(t, "expected") || strings.Contains(t, "invariant") {
					f.Invariant = t
				}
			}
			out = append(out, f)
			break
		}
	}

	// 2. hypothesis (Python)
	for i, l := range lines {
		if strings.Contains(l, "Falsifying example:") {
			f := PropTestFailure{Framework: "hypothesis", Property: strings.TrimSpace(l)}
			for j := i + 1; j < len(lines) && j <= i+6; j++ {
				t := strings.TrimSpace(lines[j])
				if t != "" && f.ShrunkInput == "" {
					f.ShrunkInput = t
				}
				if strings.Contains(t, "@reproduce_failure") {
					f.ReplayCmd = t
				}
				if strings.Contains(t, "AssertionError") {
					f.Invariant = t
				}
			}
			out = append(out, f)
			break
		}
	}

	// 3. fast-check (JS/TS)
	if strings.Contains(output, "Property failed after") {
		f := PropTestFailure{Framework: "fast-check", Property: "Property failed"}
		if m := reFCSeed.FindStringSubmatch(output); len(m) > 0 {
			f.ReplayCmd = m[0]
		}
		for _, l := range lines {
			t := strings.TrimSpace(l)
			if strings.HasPrefix(t, "Counterexample:") {
				f.ShrunkInput = strings.TrimSpace(strings.TrimPrefix(t, "Counterexample:"))
			} else if strings.HasPrefix(t, "Property failed after") {
				f.Property = t
			} else if strings.HasPrefix(t, "Got error:") {
				f.Invariant = strings.TrimSpace(strings.TrimPrefix(t, "Got error:"))
			}
		}
		out = append(out, f)
	}

	// 4. proptest (Rust)
	if strings.Contains(output, "minimal failing input:") {
		f := PropTestFailure{Framework: "proptest", Property: "proptest failure"}
		for _, l := range lines {
			t := strings.TrimSpace(l)
			if strings.HasPrefix(t, "minimal failing input:") {
				f.ShrunkInput = strings.TrimSpace(strings.TrimPrefix(t, "minimal failing input:"))
			} else if strings.HasPrefix(t, "Test failed:") {
				f.Invariant = strings.TrimSpace(strings.TrimPrefix(t, "Test failed:"))
			}
		}
		if m := reProptestSeed.FindStringSubmatch(output); len(m) > 1 {
			f.ReplayCmd = "seed=" + m[1]
		}
		out = append(out, f)
	}

	// 5. jqwik (Java)
	if strings.Contains(output, "jqwik") || (strings.Contains(output, "tries =") && strings.Contains(output, "sample =")) {
		f := PropTestFailure{Framework: "jqwik", Property: "jqwik property failure"}
		for _, l := range lines {
			t := strings.TrimSpace(l)
			if strings.Contains(t, "sample =") {
				f.ShrunkInput = t
			} else if strings.Contains(t, "seed =") {
				f.ReplayCmd = t
			} else if strings.Contains(t, "AssertionFailedError") || strings.Contains(t, "Expecting") {
				f.Invariant = t
			}
		}
		out = append(out, f)
	}

	return out
}

// FormatPropTestSummary renders extracted counterexamples in <150 tokens each.
func FormatPropTestSummary(failures []PropTestFailure) string {
	if len(failures) == 0 {
		return ""
	}
	var b strings.Builder
	for _, f := range failures {
		fmt.Fprintf(&b, "[proptest:%s] property=%q", f.Framework, clipTokenStr(f.Property, 120))
		if f.ShrunkInput != "" {
			fmt.Fprintf(&b, " shrunk=%q", clipTokenStr(f.ShrunkInput, 120))
		}
		if f.Invariant != "" {
			fmt.Fprintf(&b, " invariant=%q", clipTokenStr(f.Invariant, 120))
		}
		if f.ReplayCmd != "" {
			fmt.Fprintf(&b, " replay=%q", clipTokenStr(f.ReplayCmd, 120))
		}
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

func clipTokenStr(s string, maxChars int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= maxChars {
		return s
	}
	return s[:maxChars-3] + "..."
}
