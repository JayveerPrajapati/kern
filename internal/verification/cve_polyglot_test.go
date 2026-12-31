package verification

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayveerPrajapati/kern/internal/verdict"
)

func TestVerifyCVE_PolyglotAndSuppress(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"web"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Cargo.toml"), []byte("[package]\nname=\"demo\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := NewEngine(root)
	// Missing binaries -> clean SKIPPED
	t.Setenv("PATH", t.TempDir())
	res := eng.VerifyCVE()
	if res.Status != verdict.StatusSkipped || !res.OK {
		t.Fatalf("missing CVE tools should skip cleanly, got %+v", res)
	}

	// Suppressed via KERN_VERIFY_CVE=0
	t.Setenv("KERN_VERIFY_CVE", "0")
	sup := eng.VerifyCVE()
	if sup.Status != verdict.StatusSkipped || !strings.Contains(sup.Detail, "disabled") {
		t.Fatalf("KERN_VERIFY_CVE=0 should skip with disabled detail, got %+v", sup)
	}
}

func TestParsePolyglotAuditOutputs(t *testing.T) {
	npmVulns, skip := parseNpmAuditJSON([]byte(`{"vulnerabilities":{"lodash":{"name":"lodash","severity":"high"}}}`))
	if skip != "" || len(npmVulns) != 1 || npmVulns[0].Module != "lodash" {
		t.Fatalf("parseNpmAuditJSON failed: %+v %q", npmVulns, skip)
	}

	pipVulns, skip := parsePipAuditJSON([]byte(`{"dependencies":[{"name":"flask","version":"2.0.0","vulns":[{"id":"GHSA-123","description":"xss","fix_versions":["2.3.0"]}]}]}`))
	if skip != "" || len(pipVulns) != 1 || pipVulns[0].ID != "GHSA-123" || pipVulns[0].Fixed != "2.3.0" {
		t.Fatalf("parsePipAuditJSON failed: %+v %q", pipVulns, skip)
	}

	cargoVulns, skip := parseCargoAuditJSON([]byte(`{"vulnerabilities":{"list":[{"advisory":{"id":"RUSTSEC-2023-0001","title":"overflow","package":"time"}}]}}`))
	if skip != "" || len(cargoVulns) != 1 || cargoVulns[0].ID != "RUSTSEC-2023-0001" {
		t.Fatalf("parseCargoAuditJSON failed: %+v %q", cargoVulns, skip)
	}
}
