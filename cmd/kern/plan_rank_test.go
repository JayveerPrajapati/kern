package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayveerPrajapati/kern/internal/app"
)

func TestResolvePlanPacketPrefersCodeOverDocs(t *testing.T) {
	p, err := app.New("../..")
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	if p.Index() == nil {
		t.Skip("repo index unavailable in this checkout")
	}
	pkt, target, err := resolvePlanPacket(p, "review guardpause")
	if err != nil {
		t.Fatalf("resolvePlanPacket: %v", err)
	}
	if len(pkt.Files) == 0 {
		t.Fatalf("expected at least one file for target %q", target)
	}
	hasCode := false
	for _, f := range pkt.Files {
		norm := filepath.ToSlash(f.Path)
		if !strings.HasSuffix(strings.ToLower(norm), ".md") {
			hasCode = true
			break
		}
	}
	if !hasCode {
		t.Fatalf("expected code file instead of docs-only packet (target=%q, files=%+v)", target, pkt.Files)
	}
}
