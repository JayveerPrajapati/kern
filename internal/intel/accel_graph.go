package intel

import (
	"context"
	"time"

	"github.com/JayveerPrajapati/kern/internal/accel"
)

// AccelSearchText runs a parallel Aho-Corasick text search via kern-accel when enabled.
func AccelSearchText(root, query string, files []string, maxMatches int) ([]accel.TextMatch, error) {
	if !accel.Enabled() {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return accel.SearchText(ctx, root, query, files, maxMatches)
}

// AccelBlastRadius delegates reverse-BFS blast radius to kern-accel's cached
// adjacency graph when enabled, falling back to pure-Go Graph.WhatDependsOn.
func (g *Graph) AccelBlastRadius(targets []string, maxDepth int) ([]string, error) {
	if g == nil || len(targets) == 0 {
		return nil, nil
	}
	if accel.Enabled() {
		edges := make([]accel.EffectEdge, 0, len(g.Edges))
		for _, e := range g.Edges {
			if e.Kind == "calls" {
				edges = append(edges, accel.EffectEdge{
					From:   e.From,
					To:     e.To,
					Opaque: len(e.To) > 0 && e.To[0] == '?',
				})
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		out, err := accel.BlastRadius(ctx, edges, targets, maxDepth)
		cancel()
		if err == nil && out != nil {
			return out.Impacted, nil
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, t := range targets {
		for _, n := range g.WhatDependsOn(t) {
			if !seen[n.ID] {
				seen[n.ID] = true
				out = append(out, n.ID)
			}
		}
	}
	return out, nil
}

// AccelCommunities delegates connected-component clustering to kern-accel when enabled.
func (g *Graph) AccelCommunities() ([][]string, error) {
	if g == nil {
		return nil, nil
	}
	if accel.Enabled() {
		edges := make([]accel.EffectEdge, 0, len(g.Edges))
		for _, e := range g.Edges {
			if e.Kind == "calls" {
				edges = append(edges, accel.EffectEdge{
					From:   e.From,
					To:     e.To,
					Opaque: len(e.To) > 0 && e.To[0] == '?',
				})
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		out, err := accel.Communities(ctx, edges)
		cancel()
		if err == nil && out != nil {
			return out.Communities, nil
		}
	}
	return nil, nil
}
