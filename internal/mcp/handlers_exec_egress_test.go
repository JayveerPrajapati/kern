package mcp

import (
	"os/exec"
	"strings"
	"testing"
)

func TestExecEgressArgReachesGate(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not installed")
	}
	// kern_exec is a governed exec surface: opt in. Pin the egress policy to
	// the fail-closed default (local-only) so the per-target checks below are
	// deterministic.
	t.Setenv("KERN_ALLOW_EXEC", "1")
	t.Setenv("KERN_ALLOW_NO_ISOLATE", "1")
	t.Setenv("KERN_EGRESS_POLICY", "")

	// "echo curl" trips the network-call heuristic (`\bcurl\b`) but runs
	// instantly without touching the network.
	code := "echo curl\n"
	args := map[string]any{"code": code, "lang": "bash", "no_isolate": "true"}

	// Batch all five kern_exec probes onto one server so we don't spawn a
	// fresh MCP server per sub-assertion.
	resps := mcpBatch(t, []mcpCallSpec{
		{"kern_exec", args},
		{"kern_exec", map[string]any{
			"code":       code,
			"lang":       "bash",
			"no_isolate": "true",
			"egress":     []string{"localhost:80"},
		}},
		{"kern_exec", map[string]any{
			"code":       code,
			"lang":       "bash",
			"no_isolate": "true",
			"egress":     []string{"8.8.8.8:443"},
		}},
		{"kern_exec", map[string]any{
			"code":       code,
			"lang":       "bash",
			"no_isolate": "true",
			"egress":     []string{"not-a-target"},
		}},
		{"kern_exec", map[string]any{
			"code":       "echo hi\n",
			"lang":       "bash",
			"no_isolate": "true",
		}},
	})
	batchErr := func(i int) string {
		t.Helper()
		if errObj, ok := resps[i]["error"].(map[string]any); ok {
			msg, _ := errObj["message"].(string)
			return msg
		}
		text, isErr := toolResultText(t, resps[i])
		if !isErr {
			t.Fatalf("expected error from call %d, got ok: %s", i, text)
		}
		return text
	}
	batchOK := func(i int) string {
		t.Helper()
		if e, ok := resps[i]["error"].(map[string]any); ok {
			t.Fatalf("call %d returned error: %+v", i, e)
		}
		text, isErr := toolResultText(t, resps[i])
		if isErr {
			t.Fatalf("call %d returned isError result: %s", i, text)
		}
		return text
	}

	// No declaration (comment or structured): refused by the deny-by-default gate.
	err := batchErr(0)
	if !strings.Contains(err, "declares no egress targets") {
		t.Fatalf("expected deny-by-default refusal, got %q", err)
	}

	// Structured egress via the tool argument: the gate is satisfied and the
	// script runs. A declared LOCAL target passes the default local-only policy.
	out := batchOK(1)
	if !strings.HasPrefix(strings.TrimSpace(out), "curl") {
		t.Fatalf("expected script stdout, got %q", out)
	}

	// A structured EXTERNAL target is refused by the per-target policy check —
	// the policy decision, not the no-declaration gate.
	err = batchErr(2)
	if !strings.Contains(err, "denies target") {
		t.Fatalf("expected per-target policy denial, got %q", err)
	}
	// Audit A5: the kern_exec error path masks PII — the denied IP must not
	// leak raw (it appears as a masked placeholder instead).
	if strings.Contains(err, "8.8.8.8") {
		t.Fatalf("error path must mask the denied IP (audit A5), got %q", err)
	}
	if !strings.Contains(err, "MASKED") {
		t.Fatalf("expected a masked IP placeholder in the denial, got %q", err)
	}
	if strings.Contains(err, "declares no egress targets") {
		t.Fatalf("no-declaration gate fired despite a structured egress argument: %q", err)
	}

	// An invalid structured entry (not host:port) is refused with a clear
	// error naming the offending value.
	err = batchErr(3)
	if !strings.Contains(err, "invalid egress target") || !strings.Contains(err, "not-a-target") {
		t.Fatalf("expected invalid-target error naming the value, got %q", err)
	}

	// Back-compat: a script that is NOT network-shaped still runs without any
	// egress argument (callers unaffected by the new optional parameter).
	out = batchOK(4)
	if strings.TrimSpace(out) != "hi" {
		t.Fatalf("expected hi, got %q", out)
	}
}
