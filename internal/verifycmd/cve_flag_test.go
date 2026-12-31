package verifycmd

import "testing"

func TestParseVerifyFlags_NoCVE(t *testing.T) {
	f, _, err := parseVerifyFlags([]string{"--no-cve"})
	if err != nil {
		t.Fatalf("parseVerifyFlags(--no-cve): %v", err)
	}
	if !f.noCVE || f.cve {
		t.Fatalf("expected noCVE=true, cve=false; got %+v", f)
	}
}
