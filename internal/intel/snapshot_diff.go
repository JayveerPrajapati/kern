package intel

import (
	"fmt"
	"sort"
	"strings"

	"github.com/JayveerPrajapati/kern/internal/index"
)

// SymbolSnapshot captures a declaration's semantic neighborhood keyed by DeclarationID.
type SymbolSnapshot struct {
	DeclarationID string
	Name          string
	File          string
	Line          int
	Callers       []string
	Callees       []string
}

// SemanticSnapshot is a point-in-time semantic graph snapshot keyed by DeclarationID.
type SemanticSnapshot struct {
	Symbols map[string]SymbolSnapshot
}

// SnapshotDiff summarizes semantic changes between a baseline and working-tree snapshot.
type SnapshotDiff struct {
	AddedSymbols    []SymbolSnapshot
	RemovedSymbols  []SymbolSnapshot
	BrokenCallers   []string
	ModifiedCallees []string
	UnverifiedDirty []string
}

// BuildSemanticSnapshot captures a SemanticSnapshot from an index.
func BuildSemanticSnapshot(ix *index.Index) *SemanticSnapshot {
	snap := &SemanticSnapshot{Symbols: map[string]SymbolSnapshot{}}
	if ix == nil {
		return snap
	}
	idByFull := map[string]string{}
	for _, s := range ix.Symbols {
		id := s.DeclarationID()
		if id == "" {
			id = s.FullName() + "@" + s.File
		}
		idByFull[s.FullName()] = id
		snap.Symbols[id] = SymbolSnapshot{
			DeclarationID: id,
			Name:          s.FullName(),
			File:          s.File,
			Line:          s.Line,
		}
	}
	callersByID := map[string][]string{}
	calleesByID := map[string][]string{}
	for _, s := range ix.Symbols {
		id := idByFull[s.FullName()]
		for _, ce := range ix.Calls[s.FullName()] {
			if strings.HasPrefix(ce.Target, "?") {
				// Keep ?-ambiguous polymorphic edges opaque.
				continue
			}
			targetID := ce.Target
			if resolved, ok := idByFull[ce.Target]; ok {
				targetID = resolved
			}
			calleesByID[id] = append(calleesByID[id], targetID)
			callersByID[targetID] = append(callersByID[targetID], id)
		}
	}
	for id, sym := range snap.Symbols {
		sym.Callers = uniqueSorted(callersByID[id])
		sym.Callees = uniqueSorted(calleesByID[id])
		snap.Symbols[id] = sym
	}
	return snap
}

// DiffSemanticSnapshots computes semantic differences between baseline and working snapshots.
func DiffSemanticSnapshots(baseline, working *SemanticSnapshot) *SnapshotDiff {
	diff := &SnapshotDiff{}
	if baseline == nil {
		baseline = &SemanticSnapshot{Symbols: map[string]SymbolSnapshot{}}
	}
	if working == nil {
		working = &SemanticSnapshot{Symbols: map[string]SymbolSnapshot{}}
	}

	for id, ws := range working.Symbols {
		bs, ok := baseline.Symbols[id]
		if !ok {
			diff.AddedSymbols = append(diff.AddedSymbols, ws)
			diff.UnverifiedDirty = append(diff.UnverifiedDirty, ws.Name)
			continue
		}
		if !equalSorted(bs.Callees, ws.Callees) {
			diff.ModifiedCallees = append(diff.ModifiedCallees, ws.Name)
			diff.UnverifiedDirty = append(diff.UnverifiedDirty, ws.Name)
		}
	}

	for id, bs := range baseline.Symbols {
		if _, ok := working.Symbols[id]; !ok {
			diff.RemovedSymbols = append(diff.RemovedSymbols, bs)
			for _, callerID := range bs.Callers {
				if ws, alive := working.Symbols[callerID]; alive {
					diff.BrokenCallers = append(diff.BrokenCallers, fmt.Sprintf("%s -> removed %s", ws.Name, bs.Name))
				}
			}
		}
	}

	sort.Slice(diff.AddedSymbols, func(i, j int) bool { return diff.AddedSymbols[i].Name < diff.AddedSymbols[j].Name })
	sort.Slice(diff.RemovedSymbols, func(i, j int) bool { return diff.RemovedSymbols[i].Name < diff.RemovedSymbols[j].Name })
	sort.Strings(diff.BrokenCallers)
	sort.Strings(diff.ModifiedCallees)
	diff.UnverifiedDirty = uniqueSorted(diff.UnverifiedDirty)
	return diff
}

// Render formats a concise human/agent-readable summary of the semantic diff.
func (d *SnapshotDiff) Render() string {
	if d == nil {
		return ""
	}
	var lines []string
	if len(d.AddedSymbols) > 0 {
		lines = append(lines, fmt.Sprintf("added symbols: %d", len(d.AddedSymbols)))
	}
	if len(d.RemovedSymbols) > 0 {
		lines = append(lines, fmt.Sprintf("removed symbols: %d", len(d.RemovedSymbols)))
	}
	if len(d.BrokenCallers) > 0 {
		lines = append(lines, "broken callers: "+strings.Join(d.BrokenCallers, "; "))
	}
	if len(d.ModifiedCallees) > 0 {
		lines = append(lines, "modified callees: "+strings.Join(d.ModifiedCallees, ", "))
	}
	return strings.Join(lines, "\n")
}

func uniqueSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func equalSorted(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
