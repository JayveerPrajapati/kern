package intel

import (
	"strings"
	"testing"

	"github.com/JayveerPrajapati/kern/internal/index"
)

func TestDiffSemanticSnapshots_DetectsBrokenCallersAndOverloads(t *testing.T) {
	base := &index.Index{
		Symbols: []index.Symbol{
			{Name: "Run", File: "a.go", Line: 10},
			{Name: "Run", File: "b.go", Line: 20},
			{Name: "Helper", File: "a.go", Line: 30},
		},
		Calls: map[string][]index.CallEdge{
			"Run": {{Target: "Helper"}},
		},
	}
	work := &index.Index{
		Symbols: []index.Symbol{
			{Name: "Run", File: "a.go", Line: 10},
			{Name: "Run", File: "b.go", Line: 20},
			{Name: "NewHelper", File: "a.go", Line: 35},
		},
		Calls: map[string][]index.CallEdge{
			"Run": {{Target: "NewHelper"}},
		},
	}

	bSnap := BuildSemanticSnapshot(base)
	wSnap := BuildSemanticSnapshot(work)
	if len(bSnap.Symbols) != 3 {
		t.Fatalf("expected 3 distinct DeclarationIDs (no overload collision), got %d", len(bSnap.Symbols))
	}

	diff := DiffSemanticSnapshots(bSnap, wSnap)
	if len(diff.AddedSymbols) != 1 || diff.AddedSymbols[0].Name != "NewHelper" {
		t.Fatalf("expected NewHelper added, got %+v", diff.AddedSymbols)
	}
	if len(diff.RemovedSymbols) != 1 || diff.RemovedSymbols[0].Name != "Helper" {
		t.Fatalf("expected Helper removed, got %+v", diff.RemovedSymbols)
	}
	if len(diff.BrokenCallers) == 0 || !strings.Contains(diff.BrokenCallers[0], "removed Helper") {
		t.Fatalf("expected broken caller for Helper, got %+v", diff.BrokenCallers)
	}
}
