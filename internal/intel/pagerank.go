package intel

import (
	"sort"

	"github.com/JayveerPrajapati/kern/internal/index"
)

// PersonalizedPageRank computes a graph-centrality score for symbols in ix
// biased toward seeds. When seeds is empty, it computes uniform PageRank over
// the call and inheritance graph.
func PersonalizedPageRank(ix *index.Index, seeds []string, damping float64, iterations int) map[string]float64 {
	if ix == nil || len(ix.Symbols) == 0 {
		return nil
	}
	if damping <= 0 || damping >= 1 {
		damping = 0.85
	}
	if iterations <= 0 {
		iterations = 15
	}

	nodes := make([]string, 0, len(ix.Symbols))
	nodeSet := make(map[string]bool, len(ix.Symbols))
	for _, s := range ix.Symbols {
		fn := s.FullName()
		if !nodeSet[fn] {
			nodeSet[fn] = true
			nodes = append(nodes, fn)
		}
	}
	n := len(nodes)
	if n == 0 {
		return nil
	}

	adj := make(map[string][]string, n)
	for _, u := range nodes {
		for _, e := range ix.Calls[u] {
			if nodeSet[e.Target] {
				adj[u] = append(adj[u], e.Target)
			}
		}
		for _, c := range ix.Callers[u] {
			if nodeSet[c] {
				adj[u] = append(adj[u], c)
			}
		}
	}

	personal := make(map[string]float64, n)
	seedHits := 0
	for _, s := range seeds {
		if nodeSet[s] {
			personal[s] += 1.0
			seedHits++
		}
	}
	if seedHits == 0 {
		uniform := 1.0 / float64(n)
		for _, u := range nodes {
			personal[u] = uniform
		}
	} else {
		for k := range personal {
			personal[k] /= float64(seedHits)
		}
	}

	rank := make(map[string]float64, n)
	for _, u := range nodes {
		rank[u] = personal[u]
	}

	next := make(map[string]float64, n)
	for iter := 0; iter < iterations; iter++ {
		for _, u := range nodes {
			next[u] = (1.0 - damping) * personal[u]
		}
		var dangling float64
		for _, u := range nodes {
			outs := adj[u]
			if len(outs) == 0 {
				dangling += rank[u]
				continue
			}
			share := damping * rank[u] / float64(len(outs))
			for _, v := range outs {
				next[v] += share
			}
		}
		if dangling > 0 {
			for _, u := range nodes {
				next[u] += damping * dangling * personal[u]
			}
		}
		for _, u := range nodes {
			rank[u] = next[u]
		}
	}
	return rank
}

// FuseRRF combines lexical hits with Personalized PageRank scores using
// Reciprocal Rank Fusion (RRF), preserving exact lexical order on ties.
func FuseRRF(hits []RepoHit, ppr map[string]float64, k int) []RepoHit {
	if len(hits) <= 1 || len(ppr) == 0 {
		return hits
	}
	if k <= 0 {
		k = 60
	}

	type graphEntry struct {
		name  string
		score float64
	}
	rankedGraph := make([]graphEntry, 0, len(hits))
	for _, h := range hits {
		rankedGraph = append(rankedGraph, graphEntry{
			name:  h.Symbol.FullName(),
			score: ppr[h.Symbol.FullName()],
		})
	}
	sort.SliceStable(rankedGraph, func(i, j int) bool {
		return rankedGraph[i].score > rankedGraph[j].score
	})
	graphRank := make(map[string]int, len(rankedGraph))
	for i, g := range rankedGraph {
		if _, seen := graphRank[g.name]; !seen {
			graphRank[g.name] = i + 1
		}
	}

	out := append([]RepoHit(nil), hits...)
	rrfScores := make([]float64, len(out))
	for i, h := range out {
		lexRank := i + 1
		gRank := graphRank[h.Symbol.FullName()]
		if gRank == 0 {
			gRank = len(out) + 1
		}
		rrfScores[i] = 1.0/float64(k+lexRank) + 1.0/float64(k+gRank)
	}

	idx := make([]int, len(out))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(i, j int) bool {
		a, b := idx[i], idx[j]
		if rrfScores[a] != rrfScores[b] {
			return rrfScores[a] > rrfScores[b]
		}
		return ppr[out[a].Symbol.FullName()] > ppr[out[b].Symbol.FullName()]
	})
	fused := make([]RepoHit, len(out))
	for i, orig := range idx {
		fused[i] = out[orig]
	}
	return fused
}

// RankedSearchHybrid combines RankedSearchScored with Personalized PageRank
// seeded by the top lexical candidates via Reciprocal Rank Fusion (RRF).
func RankedSearchHybrid(ix *index.Index, query string, limit int) []index.Symbol {
	if limit <= 0 {
		limit = 20
	}
	candidates := RankedSearchScored(ix, query, limit*2)
	if len(candidates) <= 1 {
		out := make([]index.Symbol, len(candidates))
		for i, h := range candidates {
			out[i] = h.Symbol
		}
		return out
	}
	seedCap := min(3, len(candidates))
	seeds := make([]string, seedCap)
	for i := 0; i < seedCap; i++ {
		seeds[i] = candidates[i].Symbol.FullName()
	}
	ppr := PersonalizedPageRank(ix, seeds, 0.85, 12)
	fused := FuseRRF(candidates, ppr, 60)
	if len(fused) > limit {
		fused = fused[:limit]
	}
	out := make([]index.Symbol, len(fused))
	for i, h := range fused {
		out[i] = h.Symbol
	}
	return out
}

// FuseSymbolLists merges two ranked symbol lists (e.g. semantic embeddings +
// hybrid lexical/PageRank) using Reciprocal Rank Fusion (k=60).
func FuseSymbolLists(primary, secondary []index.Symbol, limit int) []index.Symbol {
	if len(primary) == 0 {
		if limit > 0 && len(secondary) > limit {
			return secondary[:limit]
		}
		return secondary
	}
	if len(secondary) == 0 {
		if limit > 0 && len(primary) > limit {
			return primary[:limit]
		}
		return primary
	}
	const rrfK = 60.0
	type item struct {
		sym   index.Symbol
		score float64
		order int
	}
	byKey := map[string]*item{}
	addList := func(list []index.Symbol) {
		for rank, sym := range list {
			key := sym.FullName()
			if key == "" {
				key = sym.Name
			}
			it, ok := byKey[key]
			if !ok {
				it = &item{sym: sym, order: len(byKey)}
				byKey[key] = it
			}
			it.score += 1.0 / (rrfK + float64(rank+1))
		}
	}
	addList(primary)
	addList(secondary)

	merged := make([]*item, 0, len(byKey))
	for _, it := range byKey {
		merged = append(merged, it)
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].score != merged[j].score {
			return merged[i].score > merged[j].score
		}
		return merged[i].order < merged[j].order
	})
	if limit > 0 && len(merged) > limit {
		merged = merged[:limit]
	}
	out := make([]index.Symbol, len(merged))
	for i, it := range merged {
		out[i] = it.sym
	}
	return out
}
