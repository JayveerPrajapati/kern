package intel

import (
	"fmt"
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

// TestPersonalizedPageRankBoundedNeighborhood pins the performance guard: a
// seeded walk on a large call graph visits at most maxPPRNeighborhood nodes,
// while an unseeded call keeps the full uniform semantics.
func TestPersonalizedPageRankBoundedNeighborhood(t *testing.T) {
	const total = 1500
	ix := &index.Index{
		Calls:   map[string][]index.CallEdge{},
		Callers: map[string][]string{},
	}
	for i := 0; i < total; i++ {
		name := fmt.Sprintf("Sym%04d", i)
		ix.Symbols = append(ix.Symbols, index.Symbol{Name: name, Kind: "func", File: "a.go", Line: i + 1})
		if i+1 < total {
			next := fmt.Sprintf("Sym%04d", i+1)
			ix.Calls[name] = []index.CallEdge{{Target: next}}
			ix.Callers[next] = []string{name}
		}
	}
	ppr := PersonalizedPageRank(ix, []string{"Sym0000"}, 0.85, 12)
	if len(ppr) == 0 || len(ppr) > maxPPRNeighborhood {
		t.Fatalf("seeded PPR visited %d nodes, want 1..%d", len(ppr), maxPPRNeighborhood)
	}
	if ppr["Sym0000"] <= 0 {
		t.Fatalf("seed missing from bounded PPR: %v", ppr["Sym0000"])
	}
	if got := PersonalizedPageRank(ix, []string{"Missing"}, 0.85, 12); got != nil {
		t.Fatalf("unresolvable seed should return nil, got %d entries", len(got))
	}
	uniform := PersonalizedPageRank(ix, nil, 0.85, 2)
	if len(uniform) != total {
		t.Fatalf("unseeded PPR entries = %d, want %d", len(uniform), total)
	}
}
