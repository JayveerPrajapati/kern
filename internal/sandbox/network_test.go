package sandbox

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestAssessNetworkDetectsSignatures(t *testing.T) {
	p := assessNetwork("fetch: dial tcp 10.0.0.1:443: connect: connection refused\nlookup api.example.com: no such host")
	if p.Isolated {
		t.Fatal("sandbox.Run is not network-isolated; the policy must say so")
	}
	if p.NetnsAvail != networkIsolationAvailable() {
		t.Fatalf("NetnsAvail must follow the platform, got %v", p.NetnsAvail)
	}
	joined := strings.Join(p.Hits, ",")
	for _, want := range []string{"connection refused", "dial tcp", "no such host"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected signature %q among hits %v", want, p.Hits)
		}
	}
}

func TestAssessNetworkCleanOutput(t *testing.T) {
	p := assessNetwork("hello world\nbuild succeeded\n")
	if len(p.Hits) != 0 {
		t.Fatalf("expected no hits, got %v", p.Hits)
	}
	if s := p.Summary(); !strings.Contains(s, "not isolated") || !strings.Contains(s, "no network-error signatures") {
		t.Fatalf("summary must state the posture, got %q", s)
	}
}

func TestAssessNetworkCapsAndDedupes(t *testing.T) {
	p := assessNetwork("connection refused connection reset no route to host dial tcp tls handshake network unreachable name resolution connection timed out dial udp")
	if len(p.Hits) > maxNetworkHits {
		t.Fatalf("hits must cap at %d, got %d (%v)", maxNetworkHits, len(p.Hits), p.Hits)
	}
	seen := map[string]bool{}
	for _, h := range p.Hits {
		if seen[h] {
			t.Fatalf("duplicate hit %q in %v", h, p.Hits)
		}
		seen[h] = true
	}
}

func TestRunRecordsNetworkPolicy(t *testing.T) {
	t.Setenv("KERN_ALLOW_UNISOLATED", "1") // fail-closed gate: opt into unisolated runs on hosts without netns (darwin)
	if runtime.GOOS == "windows" {
		t.Skip("echo is a shell builtin on windows")
	}
	root := t.TempDir()
	res := Run(context.TODO(), root, "echo", []string{"dial tcp: connection refused"}, time.Second)
	if res.Network == nil {
		t.Fatal("Run must record a network policy (G-3)")
	}
	if len(res.Network.Hits) == 0 {
		t.Fatalf("expected network signatures from output, got %+v", res.Network)
	}
	if res.Network.Isolated {
		t.Fatal("sandbox.Run must report Isolated=false honestly")
	}
}

func TestRunFailsClosedWithoutIsolation(t *testing.T) {
	if _, err := exec.LookPath("echo"); err != nil {
		t.Skip("echo binary not available on PATH")
	}
	if networkIsolationAvailable() {
		t.Skip("host provides network isolation; the fail-closed branch is not reachable")
	}
	t.Setenv("KERN_ALLOW_UNISOLATED", "")
	t.Setenv("KERN_ALLOW_NET", "")
	// The nested (KERN_SANDBOX_ACTIVE=1) process env would trigger the inherit
	// arm instead of the refusal this test pins — clear the marker so the
	// fail-closed branch is exercised deterministically at any nesting level.
	t.Setenv("KERN_SANDBOX_ACTIVE", "")
	root := t.TempDir()
	res := Run(context.Background(), root, "echo", []string{"hi"}, time.Second)
	if res.Err == nil {
		t.Fatalf("expected fail-closed error; run executed unisolated")
	}
	if !strings.Contains(res.Err.Error(), "KERN_ALLOW_UNISOLATED") || !strings.Contains(res.Err.Error(), "KERN_ALLOW_NET") {
		t.Fatalf("error must name the override env vars, got: %v", res.Err)
	}
	if res.OK {
		t.Fatal("a refused run must not report OK")
	}
	// The operator's explicit opt-in lets the run proceed (env-only sandbox).
	t.Setenv("KERN_ALLOW_UNISOLATED", "1")
	res = Run(context.Background(), root, "echo", []string{"hi"}, time.Second)
	if res.Err != nil && !strings.Contains(res.Err.Error(), "network isolation not available") {
		t.Fatalf("unexpected error after opt-in: %v", res.Err)
	}
}

// TestRunInheritsOuterSandboxWhenNested pins the nested-sandbox inherit
// branch: when the availability probe reports unavailable (the `kern verify`
// dogfood path — a nested sandbox-exec cannot apply a second Seatbelt
// profile) but the process is already inside an active kern sandbox
// (KERN_SANDBOX_ACTIVE=1, injected into every guarded child by
// sandboxChildEnv), the run INHERITS the outer isolation instead of
// refusing: it executes, notes the inheritance in its output, and records
// Inherited+Isolated on the network policy. Without the marker, the same
// unavailable probe must still fail closed (the pre-existing refusal).
func TestRunInheritsOuterSandboxWhenNested(t *testing.T) {
	if _, err := exec.LookPath("echo"); err != nil {
		t.Skip("echo binary not available on PATH")
	}
	old := isolationProbe
	isolationProbe = func() bool { return false }
	defer func() { isolationProbe = old }()
	t.Setenv("KERN_ALLOW_UNISOLATED", "")
	t.Setenv("KERN_ALLOW_NET", "")
	root := t.TempDir()

	t.Setenv("KERN_SANDBOX_ACTIVE", "1")
	res := Run(context.Background(), root, "echo", []string{"hi"}, 10*time.Second)
	if res.Err != nil {
		t.Fatalf("nested run must inherit the outer sandbox, not refuse: %v", res.Err)
	}
	if !res.OK {
		t.Fatalf("inherited run must succeed, got OK=false: %s", res.Output)
	}
	if !strings.Contains(res.Output, "inheriting outer network isolation") {
		t.Fatalf("output must carry the inherit note, got: %q", res.Output)
	}
	if res.Network == nil || !res.Network.Inherited || !res.Network.Isolated {
		t.Fatalf("network policy must record Inherited+Isolated, got: %+v", res.Network)
	}

	// Without the marker, the same unavailable probe must still fail closed.
	t.Setenv("KERN_SANDBOX_ACTIVE", "")
	res = Run(context.Background(), root, "echo", []string{"hi"}, 10*time.Second)
	if res.Err == nil || !strings.Contains(res.Err.Error(), "refusing to run unisolated") {
		t.Fatalf("unmarked unavailable run must fail closed, got: %v", res.Err)
	}
}
