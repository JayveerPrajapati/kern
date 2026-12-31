package architecture

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JayveerPrajapati/kern/internal/accel"
	"github.com/JayveerPrajapati/kern/internal/index"
)

func TestEffects_MultiHopAndCustomSinksAndAllows(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".kern"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "domain"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "infra"), 0o755); err != nil {
		t.Fatal(err)
	}

	yamlCfg := `version: "1"
effect_sinks:
  "effect:custom": ["infra.CustomAudit"]
rules:
  - id: pure-domain
    from: "domain/**"
    action: forbid
    forbids_effects: ["effect:fs", "effect:custom", "effect:clock"]
    allows_effects: ["effect:clock"]
`
	if err := os.WriteFile(filepath.Join(root, ".kern", "architecture.yaml"), []byte(yamlCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(root)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	ix := &index.Index{
		Symbols: []index.Symbol{
			{Name: "Entry", File: "domain/entry.go", Line: 10},
			{Name: "Hop1", File: "domain/h1.go", Line: 10},
			{Name: "Hop2", File: "domain/h2.go", Line: 10},
			{Name: "Hop3", File: "domain/h3.go", Line: 10},
			{Name: "Hop4", File: "infra/h4.go", Line: 10},
			{Name: "ClockOnly", File: "domain/clk.go", Line: 10},
		},
		SymbolsByFile: map[string][]index.Symbol{
			"domain/entry.go": {{Name: "Entry", File: "domain/entry.go", Line: 10}},
			"domain/h1.go":    {{Name: "Hop1", File: "domain/h1.go", Line: 10}},
			"domain/h2.go":    {{Name: "Hop2", File: "domain/h2.go", Line: 10}},
			"domain/h3.go":    {{Name: "Hop3", File: "domain/h3.go", Line: 10}},
			"infra/h4.go":     {{Name: "Hop4", File: "infra/h4.go", Line: 10}},
			"domain/clk.go":   {{Name: "ClockOnly", File: "domain/clk.go", Line: 10}},
		},
		Calls: map[string][]index.CallEdge{
			"Entry":     {{Target: "Hop1"}},
			"Hop1":      {{Target: "Hop2"}},
			"Hop2":      {{Target: "Hop3"}},
			"Hop3":      {{Target: "Hop4"}},
			"Hop4":      {{Target: "os.ReadFile"}, {Target: "infra.CustomAudit"}},
			"ClockOnly": {{Target: "time.Now"}},
		},
	}

	files := []string{"domain/entry.go", "domain/h1.go", "domain/h2.go", "domain/h3.go", "infra/h4.go", "domain/clk.go"}
	vs := NewEngine(cfg).Check(ix, files)

	var sawFS, sawCustom, sawClock bool
	for _, v := range vs {
		if v.CallerFile == "domain/entry.go" && v.CalleeFile == "effect:fs" {
			sawFS = true
			if v.Severity != "warning" {
				t.Fatalf("default effect severity = %q, want warning", v.Severity)
			}
			if !strings.Contains(v.Symbol, "os.ReadFile") {
				t.Fatalf("expected trace to include os.ReadFile, got %q", v.Symbol)
			}
		}
		if v.CallerFile == "domain/entry.go" && v.CalleeFile == "effect:custom" {
			sawCustom = true
		}
		if v.CalleeFile == "effect:clock" {
			sawClock = true
		}
	}
	if !sawFS || !sawCustom {
		t.Fatalf("expected 5-hop fs and custom effect violations on domain/entry.go, got %+v", vs)
	}
	if sawClock {
		t.Fatalf("allows_effects should permit effect:clock, got %+v", vs)
	}
}

func TestEffects_OpaqueAmbiguousEdgesDoNotPropagate(t *testing.T) {
	edges := []accel.EffectEdge{
		{From: "domain.Use", To: "?Close", Opaque: true},
		{From: "?Close", To: "os.Remove", Opaque: false},
	}
	out := propagateEffectsGo(edges, DefaultEffectSinks())
	if len(out.Effects["domain.Use"]) != 0 {
		t.Fatalf("opaque ?-ambiguous edge should not propagate effect:fs, got %+v", out.Effects)
	}
}
