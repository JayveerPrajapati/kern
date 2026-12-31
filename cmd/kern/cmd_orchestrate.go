package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/JayveerPrajapati/kern/internal/app"
	"github.com/JayveerPrajapati/kern/internal/budget"
	kernctx "github.com/JayveerPrajapati/kern/internal/context"
	"github.com/JayveerPrajapati/kern/internal/domain"
	"github.com/JayveerPrajapati/kern/internal/tokenize"
)

const orchestrateDefaultMaxTokens = 100_000

type orchestrateTruncation struct {
	Reason           string   `json:"reason"`
	BudgetTokens     int      `json:"budget_tokens"`
	SerializedTokens int      `json:"serialized_tokens"`
	Dropped          []string `json:"dropped,omitempty"`
}

// runOrchestrate implements `kern orchestrate`: runs the silent context
// pipeline (task classification -> planner -> evidence selection -> budgeting
// -> envelope) over an intent and prints the deterministic result as JSON —
// the plan, envelope identity, token accounting, and an escalation handle.
// The command's only output is JSON.
//
// --mode extends the context-mode presets (fix|review|architecture|incident|
// explain) with three surface-preset values (surface consolidation T2b):
//   - envelope: reproduce the `kern context-envelope` output (p.Analyze +
//     budget.Fit + kernctx.RenderText -> versioned packet JSON); `kern
//     context-envelope` is now a thin wrapper presetting this mode.
//   - plan: reproduce the `kern explain-context` output (p.Analyze +
//     kernctx.PlanPacket + RenderPlan); `kern explain-context` is now a thin
//     wrapper presetting this mode.
//   - full (default): the full pipeline below (classify -> plan -> evidence ->
//     budget -> envelope), i.e. the pre-T2b behavior.
func runOrchestrate(rest []string) {
	f, args := parseFlagsOrDie(rest)
	intent := f.change
	if intent == "" && f.task != "" {
		// explain-context's wrapper passes --task; accept it as the intent.
		intent = f.task
	}
	if intent == "" && len(args) > 0 {
		// Positional fallback: a bare token is the intent, matching the MCP
		// tool's required `intent` argument.
		intent = args[0]
	}
	if intent == "" {
		fatalUsage("usage: kern orchestrate \"<intent>\" [--root ROOT] [--max-tokens N] [--mode fix|review|architecture|incident|explain|envelope|plan|full] [--with-skill NAME]")
	}
	root := projectRoot(f)
	p, err := app.New(root)
	if err != nil {
		fatal("Orchestrate: %v", err)
	}
	// Surface presets: envelope/plan short-circuit the pipeline and render
	// the canonical outputs of the commands they absorb, so the aliases are
	// byte-identical (never a silently changed render).
	switch f.mode {
	case "envelope":
		runEnvelopeMode(p, intent, f.maxTokens)
		return
	case "plan":
		runPlanMode(p, intent, f.budget, f.json)
		return
	}
	// full (default) and the context-mode presets (fix|review|...) keep the
	// current pipeline behavior; "full" explicitly selects it.
	mode := f.mode
	if mode == "full" {
		mode = ""
	}
	res, err := p.Orchestrate(intent, kernctx.OrchestrateOptions{
		Budget: f.maxTokens,
		Mode:   mode,
		Skill:  f.withSkill,
	})
	if err != nil {
		fatal("Orchestrate: %v", err)
	}
	out, err := boundOrchestrateJSON(res, f.maxTokens)
	if err != nil {
		fatal("Orchestrate: %v", err)
	}
	fmt.Println(string(out))
}

func boundOrchestrateJSON(res *kernctx.OrchestrateResult, maxTokens int) ([]byte, error) {
	if maxTokens <= 0 {
		maxTokens = orchestrateDefaultMaxTokens
	}
	out, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return nil, err
	}
	originalTokens := tokenize.Count(string(out))
	if originalTokens <= maxTokens {
		return out, nil
	}

	bounded := *res
	var dropped []string
	if bounded.Plan != nil {
		plan := *bounded.Plan
		plan.Selections = nil
		bounded.Plan = &plan
		dropped = append(dropped, "plan.selections")
	}
	if len(bounded.Events) > 32 {
		bounded.Events = bounded.Events[:32]
		dropped = append(dropped, "events")
	}
	if bounded.FittedText != "" {
		bounded.FittedText = truncateRunes(bounded.FittedText, 8_000)
		dropped = append(dropped, "fitted_text")
	}
	bounded.Truncated = true

	type boundedOutput struct {
		*kernctx.OrchestrateResult
		Truncation *orchestrateTruncation `json:"truncation"`
	}
	boundedJSON, err := json.MarshalIndent(boundedOutput{
		OrchestrateResult: &bounded,
		Truncation: &orchestrateTruncation{
			Reason:           "serialized orchestrate output exceeded --max-tokens",
			BudgetTokens:     maxTokens,
			SerializedTokens: originalTokens,
			Dropped:          dropped,
		},
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	if tokenize.Count(string(boundedJSON)) <= maxTokens {
		return boundedJSON, nil
	}

	minimal := struct {
		TaskType   kernctx.TaskType       `json:"task_type"`
		Budget     int                    `json:"budget"`
		TokenCount int                    `json:"token_count"`
		Truncated  bool                   `json:"truncated"`
		Truncation *orchestrateTruncation `json:"truncation"`
	}{
		TaskType:   res.TaskType,
		Budget:     res.Budget,
		TokenCount: res.TokenCount,
		Truncated:  true,
		Truncation: &orchestrateTruncation{
			Reason:           "serialized orchestrate output exceeded --max-tokens",
			BudgetTokens:     maxTokens,
			SerializedTokens: originalTokens,
			Dropped:          dropped,
		},
	}
	minimalJSON, err := json.Marshal(minimal)
	if err != nil {
		return nil, err
	}
	if tokenize.Count(string(minimalJSON)) <= maxTokens {
		return minimalJSON, nil
	}
	return nil, fmt.Errorf("orchestrate: --max-tokens %d is too small for a valid truncated JSON marker", maxTokens)
}

func truncateRunes(s string, max int) string {
	if max < 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

// runEnvelopeMode reproduces `kern context-envelope` exactly: assemble the
// context packet, stamp the envelope/schema versions, optionally fit the
// render to --max-tokens, and print the versioned packet JSON.
func runEnvelopeMode(p *app.Platform, change string, maxTokens int) {
	pkt, _, err := p.Analyze(change)
	if err != nil {
		fatal("ContextEnvelope: %v", err)
	}
	pkt.EnvelopeVersion = domain.EnvelopeVersionV1
	if pkt.SchemaVersion == "" {
		pkt.SchemaVersion = "1.0.0"
	}
	if maxTokens > 0 && pkt.FittedText == "" {
		pkt.FittedText = budget.Fit(kernctx.RenderText(pkt), maxTokens)
		pkt.TokenCount = tokenize.Count(pkt.FittedText)
	}
	out, err := json.MarshalIndent(pkt, "", "  ")
	if err != nil {
		fatal("ContextEnvelope: %v", err)
	}
	fmt.Println(string(out))
}

// resolvePlanPacket calls p.Analyze(change) and, when a multi-word phrase
// fails or resolves strictly to markdown/doc headings, retries indexed code
// symbols (later words first) so a verb like "review" matching a doc heading
// does not shadow a real symbol like "guardpause".
func resolvePlanPacket(p *app.Platform, change string) (domain.ContextPacket, string, error) {
	target := change
	pkt, _, err := p.Analyze(target)
	words := strings.Fields(change)
	isDoc := func(file string) bool {
		switch strings.ToLower(filepath.Ext(file)) {
		case ".md", ".txt", ".rst", ".adoc":
			return true
		}
		return false
	}
	docOnly := func(pk domain.ContextPacket) bool {
		if len(pk.Files) == 0 && len(pk.Symbols) == 0 {
			return false
		}
		for _, f := range pk.Files {
			if !isDoc(f.Path) {
				return false
			}
		}
		for _, s := range pk.Symbols {
			if !isDoc(s.File) {
				return false
			}
		}
		return true
	}
	if len(words) > 1 && (err != nil || docOnly(pkt)) {
		savedPkt, savedErr, savedTarget := pkt, err, target
		err = fmt.Errorf("retry code symbol")
		if ix := p.Index(); ix != nil {
			for i := len(words) - 1; i >= 0; i-- {
				w := words[i]
				for _, sym := range ix.Search(w, 8) {
					if isDoc(sym.File) {
						continue
					}
					if p2, _, e2 := p.Analyze(sym.Name); e2 == nil && !docOnly(p2) {
						pkt, err, target = p2, nil, sym.Name
						break
					}
				}
				if err == nil {
					break
				}
			}
			// Fallback: ix.Search matches symbol names only; also check
			// case-insensitive file/package path matches (e.g. "guardpause"
			// matching internal/guardpause/guardpause.go).
			if err != nil {
				for i := len(words) - 1; i >= 0; i-- {
					lw := strings.ToLower(words[i])
					if len(lw) < 3 {
						continue
					}
					for _, sym := range ix.Symbols {
						if isDoc(sym.File) {
							continue
						}
						if strings.Contains(strings.ToLower(sym.Name), lw) || strings.Contains(strings.ToLower(sym.File), lw) {
							if p2, _, e2 := p.Analyze(sym.Name); e2 == nil && !docOnly(p2) {
								pkt, err, target = p2, nil, sym.Name
								break
							}
						}
					}
					if err == nil {
						break
					}
				}
			}
			if err != nil {
				for _, sym := range ix.Search(strings.Join(words[1:], " "), 8) {
					if isDoc(sym.File) {
						continue
					}
					if p2, _, e2 := p.Analyze(sym.Name); e2 == nil && !docOnly(p2) {
						pkt, err, target = p2, nil, sym.Name
						break
					}
				}
			}
		}
		if err != nil {
			if savedErr == nil {
				pkt, err, target = savedPkt, nil, savedTarget
			} else {
				for _, w := range words[1:] {
					if p2, _, e2 := p.Analyze(w); e2 == nil {
						pkt, err, target = p2, nil, w
						break
					}
				}
			}
		}
	}
	return pkt, target, err
}

// runPlanMode reproduces `kern explain-context` exactly: assemble the packet,
// build the explainable plan (PlanPacket with --budget), and render it as
// text (or JSON with --json).
func runPlanMode(p *app.Platform, change string, budgetN int, asJSON bool) {
	pkt, target, err := resolvePlanPacket(p, change)
	if err != nil {
		fatal("ExplainContext: %v", err)
	}
	plan := kernctx.PlanPacket(&pkt, target, budgetN)
	// Surface the same low-confidence resolution label Analyze prefixes to
	// its text (fuzzy match / common-word name collision) on the plan
	// (B2, QA 2026-10-15).
	plan.Note = p.ResolutionNote(target)
	if asJSON {
		out, err := json.MarshalIndent(plan, "", "  ")
		if err != nil {
			fatal("ExplainContext: %v", err)
		}
		fmt.Println(string(out))
		return
	}
	out := kernctx.RenderPlan(plan)
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	fmt.Print(out)
}
