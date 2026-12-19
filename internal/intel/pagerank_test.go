package intel

import (
	"testing"

	"github.com/JayveerPrajapati/kern/internal/index"
)

func TestPersonalizedPageRankAndFuseRRF(t *testing.T) {
	ix := &index.Index{
		Symbols: []index.Symbol{
			{Name: "Entry", Kind: "func", File: "a.go"},
			{Name: "CoreHub", Kind: "func", File: "b.go"},
			{Name: "LeafUtil", Kind: "func", File: "c.go"},
			{Name: "Isolated", Kind: "func", File: "d.go"},
		},
		Calls: map[string][]index.CallEdge{
			"Entry":   {{Target: "CoreHub"}},
			"CoreHub": {{Target: "LeafUtil"}},
		},
		Callers: map[string][]string{
			"CoreHub":  {"Entry"},
			"LeafUtil": {"CoreHub"},
		},
	}

	ppr := PersonalizedPageRank(ix, []string{"Entry"}, 0.85, 20)
	if ppr["CoreHub"] <= ppr["Isolated"] {
		t.Fatalf("expected connected CoreHub (%v) > Isolated (%v)", ppr["CoreHub"], ppr["Isolated"])
	}

	hits := []RepoHit{
		{Symbol: ix.Symbols[3], Score: 10}, // Isolated
		{Symbol: ix.Symbols[1], Score: 10}, // CoreHub
	}
	fused := FuseRRF(hits, ppr, 60)
	if fused[0].Symbol.Name != "CoreHub" {
		t.Fatalf("expected CoreHub to rank first after RRF fusion, got %s", fused[0].Symbol.Name)
	}
}
