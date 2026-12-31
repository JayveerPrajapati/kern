package setup

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/JayveerPrajapati/kern/internal/agentwire"
	"github.com/JayveerPrajapati/kern/internal/mcp"
	"github.com/JayveerPrajapati/kern/internal/mcp/toolsurface"
)

func TestMergeJSONAddsKern(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.json")
	if err := mergeJSON(path, "mcp", map[string]any{"type": "local", "command": []string{"/x/kern-mcp"}, "enabled": true}); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	b, _ := os.ReadFile(path)
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	mcp, _ := m["mcp"].(map[string]any)
	if _, ok := mcp["kern"]; !ok {
		t.Fatal("kern entry missing after merge")
	}
}

func TestMergeJSONIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.json")
	entry := map[string]any{"type": "local", "command": []string{"/x/kern-mcp"}, "enabled": true}
	if err := mergeJSON(path, "mcp", entry); err != nil {
		t.Fatal(err)
	}
	// Second merge must not duplicate or replace the entry.
	if err := mergeJSON(path, "mcp", entry); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if strings.Count(string(b), "/x/kern-mcp") != 1 {
		t.Fatalf("entry duplicated: %s", b)
	}
}

func TestMergeJSONRepairsStaleKern(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.json")
	oldEntry := map[string]any{"type": "local", "command": []string{"/stale/kern-mcp"}, "enabled": true}
	if err := mergeJSON(path, "mcp", oldEntry); err != nil {
		t.Fatal(err)
	}
	// Binary moved: the entry must be repaired, not left stale.
	newEntry := map[string]any{"type": "local", "command": []string{"/new/kern-mcp"}, "enabled": true}
	if err := mergeJSON(path, "mcp", newEntry); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "/new/kern-mcp") || strings.Contains(string(b), "/stale/kern-mcp") {
		t.Fatalf("stale kern entry not repaired: %s", b)
	}
}

func TestMergeJSONPreservesOtherKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.jsonc")
	if err := os.WriteFile(path, []byte(`{"$schema":"https://opencode.ai/config.json","model":"fast"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := mergeJSON(path, "mcp", map[string]any{"type": "local"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	for _, want := range []string{`"$schema"`, `"model": "fast"`, `"kern"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("merge dropped %s: %s", want, b)
		}
	}
}

func TestMergeJSONInvalid(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(path, []byte("not json {"), 0o644)
	if err := mergeJSON(path, "mcp", map[string]any{}); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestMergeJSONHandlesComments(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.jsonc")
	// JSONC with both line and block comments
	src := `{
  // this is a line comment
  "mcp": {
    /* block comment */
    "existing": true
  },
  "other": "value"
}`
	_ = os.WriteFile(path, []byte(src), 0o644)
	entry := map[string]any{"command": []string{"kern-mcp"}, "type": "local", "enabled": true}
	if err := mergeJSON(path, "mcp", entry); err != nil {
		t.Fatalf("mergeJSON failed on JSONC with comments: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("written file is not valid JSON: %v\n%s", err, b)
	}
	// existing key preserved
	if m["other"] != "value" {
		t.Errorf("other key not preserved: %v", m)
	}
	// kern entry present
	mcp, _ := m["mcp"].(map[string]any)
	if mcp == nil || mcp["kern"] == nil {
		t.Errorf("kern entry not merged: %v", m)
	}
}

func TestWireCreatesProjectFiles(t *testing.T) {
	dir := t.TempDir()
	sts := Wire(dir, []string{"mcp", "opencode"}, false, false)
	if !allInstalled(sts, "mcp") {
		t.Fatalf("mcp not installed: %+v", sts)
	}
	for _, f := range []string{".mcp.json", "opencode.json", ".opencode/plugins/kern.ts", "AGENTS.md"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("missing %s: %v", f, err)
		}
	}
}

func TestWireIsIdempotent(t *testing.T) {
	testEnv(t) // sandboxed HOME: no kern-managed global slots -> full AGENTS.md
	dir := t.TempDir()
	Wire(dir, []string{"mcp", "opencode"}, false, false)
	Wire(dir, []string{"mcp", "opencode"}, false, false)
	b, _ := os.ReadFile(filepath.Join(dir, ".mcp.json"))
	if strings.Count(string(b), `"kern":`) != 1 {
		t.Fatalf("duplicated kern entries: %s", b)
	}
	if strings.Count(string(b), "kern-mcp") != 1 {
		t.Fatalf("duplicated kern-mcp command: %s", b)
	}
	b2, _ := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if strings.Count(string(b2), "kern usage rules") != 1 {
		t.Fatalf("duplicated AGENTS rules: %s", b2)
	}
}

func TestWirePeerAgentRules(t *testing.T) {
	testEnv(t) // sandboxed HOME: no kern-managed global slots -> full host files
	dir := t.TempDir()
	// Existing host files get the same single-source rules; setup must not
	// create host rule files that do not exist.
	_ = os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("# Claude\n"), 0o644)
	sts := Wire(dir, []string{"mcp", "opencode"}, false, false)
	if !allInstalled(sts, "opencode") {
		t.Fatalf("opencode not installed: %+v", sts)
	}
	// CLAUDE.md (existing) received the rules; GEMINI.md (absent) was not made.
	c, _ := os.ReadFile(filepath.Join(dir, "CLAUDE.md"))
	if !strings.Contains(string(c), "kern usage rules") {
		t.Fatalf("CLAUDE.md missing kern rules: %s", c)
	}
	if _, err := os.Stat(filepath.Join(dir, "GEMINI.md")); err == nil {
		t.Fatal("setup must not create GEMINI.md unprompted")
	}
	// Idempotent: a second run appends nothing.
	Wire(dir, []string{"mcp", "opencode"}, false, false)
	c2, _ := os.ReadFile(filepath.Join(dir, "CLAUDE.md"))
	if strings.Count(string(c2), "kern usage rules") != 1 {
		t.Fatalf("CLAUDE.md rules duplicated: %s", c2)
	}
}

func TestCheckReports(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("PATH", t.TempDir()) // no host-installed wrappers leak into the check
	dir := t.TempDir()
	sts := Check(dir)
	if len(sts) == 0 {
		t.Fatal("Check returned nothing")
	}
	for _, s := range sts {
		if s.Installed {
			t.Fatalf("fresh dir should not report installed: %+v", s)
		}
	}
}

// TestWireAllAgents wires every JSON-config adapter and asserts each produced
// config contains a valid kern entry pointing at the kern-mcp binary. This is
// the invariant that "all tools reach all agents": every agent consumes the
// same MCP server, so the full tool catalog is universally available the moment
// each config registers kern.
func TestWireAllAgents(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	dir := t.TempDir()
	sts := Wire(dir, nil, false, true)

	bin := Bin()
	home := os.Getenv("HOME")
	wired := map[string]Status{}
	for _, s := range sts {
		wired[s.Agent] = s
	}

	// Project-level adapters write inside the repo; global/home adapters write
	// under the redirected config dirs. Claude needs its CLI on PATH: with a
	// fresh HOME it is absent, which is an expected graceful skip, not a
	// config we can assert on.
	for _, a := range adapters {
		path := a.path(dir)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("agent %s: config not written: %v", a.name, err)
			continue
		}
		if !strings.Contains(string(b), "kern") || !strings.Contains(string(b), bin) {
			t.Errorf("agent %s: config %s lacks kern entry for %s:\n%s", a.name, path, bin, b)
		}
	}

	if !allInstalled(sts, "codex") {
		t.Errorf("codex not wired: %+v", sts)
	}
	b, err := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	if err != nil || !strings.Contains(string(b), "[mcp_servers.kern]") {
		t.Errorf("codex toml missing kern MCP: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".opencode", "plugins", "kern.ts")); err != nil {
		t.Errorf("opencode plugin not installed: %v", err)
	}
}

// pluginToolRe extracts opencode plugin tool definitions (kern_xxx: tool({
// with optional leading whitespace).
var pluginToolRe = regexp.MustCompile(`kern_[a-zA-Z0-9_]+:\s*tool\(`)

// TestPluginMatchesMCPCatalog is the parity invariant behind "all tools reach
// all agents". Every agent consumes the MCP server via tools/list — that is
// the source of truth. The opencode plugin and the on-disk .opencode copy must
// each expose exactly the same set, so no surface silently lags the universal
// catalog.
func TestPluginMatchesMCPCatalog(t *testing.T) {
	mcpSet := map[string]bool{}
	for _, n := range mcp.ToolNames() {
		if !strings.HasPrefix(n, "kern_") {
			t.Fatalf("MCP tool name missing kern_ prefix: %s", n)
		}
		mcpSet[n] = true
	}
	if len(mcpSet) < 30 {
		t.Fatalf("suspiciously small MCP catalog: %d tools", len(mcpSet))
	}

	// Compare both the embedded plugin asset (what `kern setup` installs) and
	// the live repo copy so neither can drift from the MCP catalog.
	readSrc := func(label string) (string, error) {
		switch label {
		case "embedded":
			b, err := pluginFS.ReadFile("assets/plugin/kern.ts")
			return string(b), err
		case "repo":
			b, err := os.ReadFile(filepath.Join("..", "..", ".opencode", "plugins", "kern.ts"))
			return string(b), err
		}
		return "", os.ErrNotExist
	}
	// MCP-only tools have no top-level CLI subcommand in cmd/kern/dispatch_table.go
	// (so they cannot be dispatched by the opencode plugin's CLI wrapper without
	// adding a new CLI command). If a CLI subcommand is later added, remove it
	// from this map and wire it in kern.ts.
	mcpOnlyTools := map[string]bool{
		"kern_edit_symbol": true,
	}
	for _, src := range []string{"embedded", "repo"} {
		content, err := readSrc(src)
		if err != nil {
			t.Fatalf("read %s plugin: %v", src, err)
		}
		pluginSet := map[string]bool{}
		for _, m := range pluginToolRe.FindAllString(content, -1) {
			name := strings.TrimSuffix(m, ": tool(")
			if !strings.HasPrefix(name, "kern_") {
				t.Fatalf("plugin tool missing kern_ prefix: %s", name)
			}
			pluginSet[name] = true
		}
		for n := range mcpSet {
			if mcpOnlyTools[n] {
				continue
			}
			if !pluginSet[n] {
				t.Errorf("%s: plugin missing MCP tool %s", src, n)
			}
		}
		for n := range pluginSet {
			if !mcpSet[n] {
				t.Errorf("%s: plugin tool %s not in MCP catalog (stale or invalid)", src, n)
			}
		}
	}

	// The embedded asset must be byte-identical to the live repo copy:
	// `kern setup` installs the asset, so any bugfix applied to the working
	// plugin but not synced would ship to every user while passing the
	// name-parity checks above.
	emb, err := pluginFS.ReadFile("assets/plugin/kern.ts")
	if err != nil {
		t.Fatalf("read embedded plugin: %v", err)
	}
	repo, err := os.ReadFile(filepath.Join("..", "..", ".opencode", "plugins", "kern.ts"))
	if err != nil {
		t.Fatalf("read repo plugin: %v", err)
	}
	if !bytes.Equal(emb, repo) {
		t.Error("embedded plugin asset drifted from .opencode/plugins/kern.ts — run: cp .opencode/plugins/kern.ts internal/setup/assets/plugin/kern.ts")
	}
}

func TestDocsStateMCPToolCount(t *testing.T) {
	count := 0
	for _, n := range mcp.ToolNames() {
		if strings.HasPrefix(n, "kern_") {
			count++
		}
	}
	if count < 30 {
		t.Fatalf("suspiciously small MCP catalog: %d tools", count)
	}
	want := strconv.Itoa(count)

	// Tests run with the package dir as CWD (internal/setup); docs live at
	// the repo root, two levels up — same pattern as the plugin parity test.
	readRoot := func(rel string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}
	readme := readRoot("README.md")
	agents := readRoot("AGENTS.md")

	check := func(label, text, pattern string) {
		re := regexp.MustCompile(pattern)
		if !re.MatchString(text) {
			t.Errorf("%s: does not state the registered catalog size (%s tools) — pattern %q", label, want, pattern)
		}
	}

	defTools := strconv.Itoa(len(toolsurface.Default))
	check("README banner", readme, defTools+` Default / `+want+` in full mode`)
	check("README MCP section", readme, `advertises \*\*`+defTools+` direct tools\*\*`)
	check("README full-mode note", readme, `exposes all \*\*`+want+` tools\*\*`)
	// The repo root AGENTS.md is the THIN variant (single-sourcing dogfood,
	// commit 6e5bf4f: the kern-managed global slot carries the full rules):
	// it states the count once, in the KERN_MCP_FULL line. The embedded
	// asset stays the FAT template `kern setup` writes to projects — both of
	// its count claims stay pinned against the live catalog too.
	check("AGENTS thin full-mode note", agents, "KERN_MCP_FULL=1` for all "+want+" individual")
	emb, err := rulesFS.ReadFile("assets/AGENTS.md")
	if err != nil {
		t.Fatalf("read embedded AGENTS.md: %v", err)
	}
	check("AGENTS asset direct-tool section", string(emb), "KERN_MCP_FULL=1` for all "+want+" individual `kern_\\*` tools")
	check("AGENTS asset catalog section", string(emb), `ships `+want+` `+"`kern_\\*`"+` MCP tools`)
}

// TestDocsStateREADMEClaims is the README doc-drift gate: claims that
// routinely go stale (Go version, tool counts, benchmark labeling, license
// policy) are pinned against the live source of truth so CI fails on drift
// instead of shipping a wrong README.
func TestDocsStateREADMEClaims(t *testing.T) {
	count := 0
	for _, n := range mcp.ToolNames() {
		if strings.HasPrefix(n, "kern_") {
			count++
		}
	}
	want := strconv.Itoa(count)

	readRoot := func(rel string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}
	text := readRoot("README.md")

	checks := []struct {
		label   string
		pattern string
	}{
		{"Go version badge", `Go_1\.27\+`},
		{"MCP tool count split", `\d+ CLI Commands · \d+ Default / ` + want + ` in full mode`},
		{"benchmark synthetic label", `synthetic`},
	}
	for _, c := range checks {
		if !regexp.MustCompile(c.pattern).MatchString(text) {
			t.Errorf("README %s: pattern %q not found (docs drifted from code)", c.label, c.pattern)
		}
	}

	lic := readRoot("LICENSE")
	if !strings.Contains(lic, "MIT License") {
		t.Error("LICENSE does not state MIT License (README badge may have drifted)")
	}
}

// TestDocToolCountsDerived is the rec-1d drift gate ("generate, don't
// hand-write, counts"): every hand-written tool count in the shipped doc
// set must equal a LIVE-DERIVED number — the full catalog, the default
// surface, or the legacy high-level surface. Unlike the sentence-pinned
// checks above, this scans tool-count POSITIONS generically, so a count
// claim drifts the test the day it is written and a stale one fails with
// file+line (this is the gate that would have caught the D5 lesson:
// banner said 7 while the README body still said 6).
//
// Deliberately OUT of scope, honestly: benchmark numbers (symbols, files,
// latencies) are machine- and commit-dependent measurements, not derivable
// from code — they carry "git <hash>" stamps and the measurement protocol
// in docs/benchmarks/. docs/adr/ is excluded as historical record (ADRs
// are dated snapshots, like git log).
func TestDocToolCountsDerived(t *testing.T) {
	full := 0
	for _, n := range mcp.ToolNames() {
		if strings.HasPrefix(n, "kern_") {
			full++
		}
	}
	def := len(toolsurface.Default)
	hl := mcp.HighLevelToolsCount()
	// full >= def (default surface is the full catalog since 2026-10-23) and
	// def > hl always.
	if full < 25 || def < 5 || hl < 3 || def > full || full == hl || def == hl {
		t.Fatalf("implausible derived counts — full=%d default=%d highLevel=%d (broken derivation would silently pass)", full, def, hl)
	}

	readRoot := func(rel string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}
	docs := map[string]string{
		"README.md":                  readRoot("README.md"),
		"AGENTS.md":                  readRoot("AGENTS.md"),
		"docs/architecture.md":       readRoot("docs/architecture.md"),
		"docs/tool-selection.md":     readRoot("docs/tool-selection.md"),
		"docs/tool-catalog.md":       readRoot("docs/tool-catalog.md"),
		"docs/mcp-client.md":         readRoot("docs/mcp-client.md"),
		"docs/mcp/README.md":         readRoot("docs/mcp/README.md"),
		"docs/mcp/protocol.md":       readRoot("docs/mcp/protocol.md"),
		"docs/mcp/versioning.md":     readRoot("docs/mcp/versioning.md"),
		"docs/mcp/tool-contracts.md": readRoot("docs/mcp/tool-contracts.md"),
	}
	if emb, err := rulesFS.ReadFile("assets/AGENTS.md"); err != nil {
		t.Fatalf("read embedded AGENTS.md: %v", err)
	} else {
		docs["assets/AGENTS.md"] = string(emb)
	}

	// Tool-count positions: a 1-3 digit number adjacent to (within a short
	// gap of) the word "tool(s)", plus the fixed phrasings the docs use.
	// The gap class (letters, spaces, hyphens, backticks, asterisks,
	// underscores) admits "N high-level tools", "N `kern_*` MCP tools" and
	// "among N individual `kern_*` tools" while rejecting the near-misses
	// that are NOT counts: list ordinals ("3. **Tool catalog**"), section
	// headings ("## 5. Tool catalog configuration"), HTTP statuses
	// ("denials → 403, tool failures → 500") and code refs ("3.4
	// `tools/list`" — skipped manually in the loop below, since RE2 has no
	// lookahead).
	patterns := []string{
		`\b(\d{1,3})[ \t` + "`" + `*a-zA-Z_\-]{0,20}tools?\b`,
		`\b(\d{1,3}) in full mode\b`,
		`Only (\d{1,3}) are advertised`,
		`Default surface: (\d{1,3}) tools`,
		`Total tools\s*\|\s*(\d{1,3})`,
		`\|\s*\*\*Total\*\*\s*\|\s*(\d{1,3})\s*\|`,
		`count \((\d{1,3})\)`,
	}
	for name, text := range docs {
		for _, pat := range patterns {
			re := regexp.MustCompile(pat)
			for _, loc := range re.FindAllStringSubmatchIndex(text, -1) {
				if loc[1] < len(text) && text[loc[1]] == '/' {
					continue // "tools/list", "tools/call" — code refs, not counts
				}
				n, err := strconv.Atoi(text[loc[2]:loc[3]])
				if err != nil {
					continue
				}
				switch n {
				case full, def, hl, 1:
					// live-derived: the only numbers allowed in a
					// tool-count position
				default:
					line := 1 + strings.Count(text[:loc[0]], "\n")
					t.Errorf("%s:%d: states %d in a tool-count position — must be the live-derived full catalog (%d), default surface (%d), or legacy high-level surface (%d)", name, line, n, full, def, hl)
				}
			}
		}
	}

	// The D5 gap proper: in the README's default-surface section, the
	// table rows marked *(default)* must be exactly the toolsurface.Default
	// set (the section legitimately lists non-default tools as context —
	// only the marked rows carry the membership claim, and they drifted
	// once already).
	sec := readmeDefaultSection(readRoot("README.md"))
	if sec == "" {
		t.Fatal("README default-surface section not found (## MCP surface … ## CLI highlights)")
	}
	got := map[string]bool{}
	for _, m := range regexp.MustCompile("\\*\\*`(kern_[a-z0-9_]+)`\\*\\*").FindAllStringSubmatch(sec, -1) {
		got[m[1]] = true
	}
	if len(got) == 0 {
		t.Fatal("no default-surface rows found in the README ## MCP surface table — marker format drifted?")
	}
	want := map[string]bool{}
	for _, n := range toolsurface.Default {
		want[n] = true
	}
	for n := range want {
		if !got[n] {
			t.Errorf("README ## MCP surface table has no row for %q — every toolsurface.Default tool must be listed", n)
		}
	}
	for n := range got {
		if !want[n] {
			t.Errorf("README ## MCP surface table lists %q but it is NOT on toolsurface.Default — stale table", n)
		}
	}
}

// readmeDefaultSection slices the README "## MCP surface" section that
// enumerates the default tools.
func readmeDefaultSection(readme string) string {
	begin := regexp.MustCompile(`(?m)^## MCP surface$`)
	end := regexp.MustCompile(`(?m)^## CLI highlights$`)
	b := begin.FindStringIndex(readme)
	if b == nil {
		return ""
	}
	e := end.FindStringIndex(readme[b[1]:])
	if e == nil {
		return readme[b[0]:]
	}
	return readme[b[0] : b[1]+e[0]]
}

func allInstalled(sts []Status, agent string) bool {
	for _, s := range sts {
		if s.Agent == agent && !s.Installed {
			return false
		}
	}
	return true
}

// --- CLI subcommand parity ---
// The opencode plugin shells out to the kern CLI via run([...]) / a flags
// array whose first element is the top-level subcommand (cmd/kern/dispatch.go's
// `switch cmd`). These regexes recover, for each tool, the subcommand token it
// dispatches. A typo'd subcommand in the plugin would otherwise sail through
// the name-only parity test; here the token must resolve to a real case.

// cliTableEntryRe matches a `"name": {category: "...", run: ...}` entry in
// the commandTable map (cmd/kern/dispatch_table.go) — the E3 dispatch-table
// refactor fused the old `switch cmd` into commandTable, so the parity source
// of truth moved from dispatch.go case labels to table keys.
var cliTableEntryRe = regexp.MustCompile(`(?m)^\s*"([^"]+)":\s*\{`)

// toolStartRe finds each kern_xxx tool definition; used to delimit tool bodies.
var toolStartRe = regexp.MustCompile(`kern_[a-zA-Z0-9_]+:\s*tool\(`)

// flagsFirstSubRe matches `const flags: string[] = ["sub", ...]` — the common
// pattern where a tool builds its argument vector before run().
var flagsFirstSubRe = regexp.MustCompile(`const (?:flags|rest): string\[\] = \["([^"]+)"`)

// runFirstSubRe matches `run(["sub", ...])` for tools that dispatch directly.
var runFirstSubRe = regexp.MustCompile(`run\(\["([^"]+)"`)

// runPayloadFirstSubRe matches `runPayload(["sub", ...])` — the report-
// preserving wrapper used by tools whose CLI exits non-zero by design (CI
// signal); the first element is still the top-level subcommand.
var runPayloadFirstSubRe = regexp.MustCompile(`runPayload\(\["([^"]+)"`)

// cliSubcommands returns the set of top-level subcommands handled by the kern
// CLI (the keys of commandTable in cmd/kern/dispatch_table.go).
func cliSubcommands(t *testing.T) map[string]bool {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "cmd", "kern", "dispatch_table.go"))
	if err != nil {
		t.Fatalf("read cmd/kern/dispatch_table.go: %v", err)
	}
	set := map[string]bool{}
	for _, m := range cliTableEntryRe.FindAllStringSubmatch(string(b), -1) {
		set[m[1]] = true
	}
	return set
}

// pluginToolSubcommand returns the CLI subcommand a plugin tool dispatches
// (the first element of its flags/run argument vector), or "" if none could be
// parsed. Parsing a tool body is enough to detect drift without running the
// CLI — a missing/renamed subcommand or a changed dispatch shape fails here.
func pluginToolSubcommand(toolBody string) string {
	if m := flagsFirstSubRe.FindStringSubmatch(toolBody); m != nil {
		return m[1]
	}
	if m := runFirstSubRe.FindStringSubmatch(toolBody); m != nil {
		return m[1]
	}
	if m := runPayloadFirstSubRe.FindStringSubmatch(toolBody); m != nil {
		return m[1]
	}
	return ""
}

// TestPluginSubcommandsReachCLI is the execution-parity half of the plugin
// invariant. It asserts that every kern_xxx tool in the plugin maps to a CLI
// subcommand that actually exists in cmd/kern's dispatch, so a typo'd or
// renamed subcommand (which the name-only TestPluginMatchesMCPCatalog cannot
// see) fails the build. It is static token parsing — deterministic and fast,
// no CLI build or run.
func TestPluginSubcommandsReachCLI(t *testing.T) {
	cli := cliSubcommands(t)
	if len(cli) < 20 {
		t.Fatalf("suspiciously small CLI subcommand set: %d", len(cli))
	}

	readSrc := func(label string) (string, error) {
		switch label {
		case "embedded":
			b, err := pluginFS.ReadFile("assets/plugin/kern.ts")
			return string(b), err
		case "repo":
			b, err := os.ReadFile(filepath.Join("..", "..", ".opencode", "plugins", "kern.ts"))
			return string(b), err
		}
		return "", os.ErrNotExist
	}

	// Map each tool name to the subcommand it dispatches, so a tool that is
	// silently dropped from the plugin (or whose dispatch is ambiguous) is
	// reported with its name.
	checked := 0
	for _, src := range []string{"embedded", "repo"} {
		content, err := readSrc(src)
		if err != nil {
			t.Fatalf("read %s plugin: %v", src, err)
		}
		idx := toolStartRe.FindAllStringIndex(content, -1)
		for i, loc := range idx {
			start := loc[1]
			end := len(content)
			if i+1 < len(idx) {
				end = idx[i+1][0]
			}
			body := content[start:end]
			name := content[loc[0]:loc[1]]
			name = strings.TrimSuffix(name, ": tool(")
			sub := pluginToolSubcommand(body)
			if sub == "" {
				t.Errorf("%s: %s: could not parse CLI subcommand from tool body", src, name)
				continue
			}
			checked++
			if !cli[sub] {
				t.Errorf("%s: %s dispatches to subcommand %q which does not exist in cmd/kern/dispatch.go (typo or stale mapping)", src, name, sub)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no plugin tools parsed — parity check did not run")
	}
}

func TestWireClaudeHooks(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)        // claude hooks are now global (user-scope)
	t.Setenv("USERPROFILE", dir) // claude hooks are now global (user-scope)
	st := wireClaudeHooks("/x/kern")
	if !st.Installed {
		t.Fatalf("install failed: %s", st.Note)
	}
	var m map[string]any
	b, _ := os.ReadFile(filepath.Join(dir, ".claude", "settings.json"))
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("invalid claude settings: %v", err)
	}
	hooks, _ := m["hooks"].(map[string]any)
	post, _ := hooks["PostToolUse"].([]any)
	if len(post) != 1 {
		t.Fatalf("expected 1 PostToolUse group, got %d", len(post))
	}
	cmd := hookCommandOf(post[0])
	if !strings.Contains(cmd, "claude-post") || (!strings.Contains(cmd, "$CLAUDE_PROJECT_DIR") && !(runtime.GOOS == "windows" && strings.Contains(cmd, `"."`))) {
		t.Errorf("unexpected command %q", cmd)
	}
	if _, ok := hooks["UserPromptSubmit"]; !ok {
		t.Error("UserPromptSubmit hook missing")
	}

	// Idempotent: a second run must not duplicate the group.
	if st := wireClaudeHooks("/x/kern"); !st.Installed {
		t.Fatalf("second install failed: %s", st.Note)
	}
	b, _ = os.ReadFile(filepath.Join(dir, ".claude", "settings.json"))
	_ = json.Unmarshal(b, &m)
	hooks, _ = m["hooks"].(map[string]any)
	if post, _ := hooks["PostToolUse"].([]any); len(post) != 1 {
		t.Fatalf("re-run duplicated PostToolUse groups: %d", len(post))
	}
}

func TestWireGeminiHooksPreservesMCPServers(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)        // gemini hooks are now global (user-scope)
	t.Setenv("USERPROFILE", dir) // gemini hooks are now global (user-scope)
	// A pre-existing ~/.gemini/settings.json with mcpServers (as the adapter
	// writer produces) must keep that key when hooks are merged in.
	gpath := filepath.Join(dir, ".gemini", "settings.json")
	if err := os.MkdirAll(filepath.Dir(gpath), 0o755); err != nil {
		t.Fatal(err)
	}
	existing := map[string]any{"mcpServers": map[string]any{"kern": map[string]any{"type": "stdio"}}}
	b, _ := json.Marshal(existing)
	_ = os.WriteFile(gpath, b, 0o644)

	st := wireGeminiHooks("/x/kern")
	if !st.Installed {
		t.Fatalf("install failed: %s", st.Note)
	}
	var m map[string]any
	b, _ = os.ReadFile(gpath)
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("invalid gemini settings: %v", err)
	}
	if _, ok := m["mcpServers"].(map[string]any); !ok {
		t.Fatal("mcpServers was clobbered by hook merge")
	}
	hooks, _ := m["hooks"].(map[string]any)
	if _, ok := hooks["AfterTool"]; !ok {
		t.Fatal("gemini uses AfterTool (not PostToolUse); missing")
	}
	if _, ok := hooks["PostToolUse"]; ok {
		t.Fatal("PostToolUse is the Claude event name and is skipped by Gemini — must not be written")
	}
	var after []any
	after, _ = hooks["AfterTool"].([]any)
	if len(after) == 0 {
		t.Fatal("AfterTool group missing")
	}
	cmd := hookCommandOf(after[0])
	if !strings.Contains(cmd, "gemini-after") || !strings.Contains(cmd, "$GEMINI_PROJECT_DIR") {
		t.Errorf("unexpected command %q", cmd)
	}
	if _, ok := hooks["BeforeAgent"]; !ok {
		t.Error("BeforeAgent hook missing")
	}
}

func TestWireCursorRules(t *testing.T) {
	dir := t.TempDir()
	st := wireCursorRules(dir)
	if !st.Installed {
		t.Fatalf("cursor rule failed: %s", st.Note)
	}
	b, _ := os.ReadFile(filepath.Join(dir, ".cursor", "rules", "kern-hooks.mdc"))
	if !strings.Contains(string(b), "kern_optimize") || !strings.Contains(string(b), "kern_memory") {
		t.Fatal("cursor rule missing kern tool guidance")
	}
	// Idempotent.
	st2 := wireCursorRules(dir)
	b, _ = os.ReadFile(filepath.Join(dir, ".cursor", "rules", "kern-hooks.mdc"))
	if strings.Count(string(b), "kern_optimize") > 1 {
		t.Fatal("cursor rule duplicated on re-run")
	}
	_ = st2
}

func hookCommandOf(group any) string {
	gm, _ := group.(map[string]any)
	if hs, _ := gm["hooks"].([]any); len(hs) > 0 {
		if hm, _ := hs[0].(map[string]any); hm != nil {
			cmd, _ := hm["command"].(string)
			return cmd
		}
	}
	return ""
}

func TestDetectAgents(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	dir := t.TempDir()

	// No agents present — expect empty (or minimal) detection
	detected := DetectAgents(dir)
	for _, d := range detected {
		t.Logf("detected (empty root): %s", d)
	}

	// Simulate a CLAUDE.md and cursor config to trigger detection
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("# project"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".cursor", "rules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".cursor", "mcp.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	detected = DetectAgents(dir)
	has := map[string]bool{}
	for _, d := range detected {
		has[d] = true
	}
	if !has["claude"] {
		t.Errorf("expected claude in detected: %v", detected)
	}
	if !has["cursor"] {
		t.Errorf("expected cursor in detected: %v", detected)
	}
}

// TestDetectAgentsHomeScopedLightweights pins the F4 fix: continue, windsurf,
// and kiro MCP configs are written to GLOBAL paths (~/.config/continue/config
// .json, ~/.config/.codeium/windsurf/mcp_config.json, ~/.kiro/settings/mcp
// .json), so their detectors must resolve those home-scoped paths — not only
// project markers setup never writes (which made `kern setup --detect` never
// report these three even when wired globally).
func TestDetectAgentsHomeScopedLightweights(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	dir := t.TempDir()

	// No home/global markers yet — none of the three may be detected.
	for _, want := range []string{"continue", "windsurf", "kiro"} {
		for _, d := range DetectAgents(dir) {
			if d == want {
				t.Fatalf("%s detected before any marker exists", want)
			}
		}
	}

	// Kern's own global write targets exist (the adapters write these).
	global := []string{
		filepath.Join(home, ".config", "continue", "config.json"),
		filepath.Join(home, ".config", ".codeium", "windsurf", "mcp_config.json"),
		filepath.Join(home, ".kiro", "settings", "mcp.json"),
	}
	for _, p := range global {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	detected := map[string]bool{}
	for _, d := range DetectAgents(dir) {
		detected[d] = true
	}
	for _, want := range []string{"continue", "windsurf", "kiro"} {
		if !detected[want] {
			t.Errorf("expected %s detected from its global config: %v", want, detected)
		}
	}
}

// TestWireDetectEmptyPreWiresGlobalOnly verifies the global-first semantics:
// when --detect finds NO agents, no per-repo agent files are written, but
// global-scoped configs (hooks + home/global MCP adapters) are still pre-wired
// for ALL agents, so an agent installed later is already wired with no re-run.
// The universal per-repo files (.mcp.json, AGENTS.md, .gitignore) are always
// written; per-repo agent configs (CLAUDE.md instruction, .cursor/rules, .vscode
// adapters) are not. Exception (F10): the universal skills pass creates
// .agents/ — which is the antigravity detector marker — so antigravity's
// kern-first policy (.agents/rules/kern.md) IS written in the same run; a
// marker setup itself created must never leave its agent half-wired.
func TestWireDetectEmptyPreWiresGlobalOnly(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("PATH", "/nonexistent")
	dir := t.TempDir()

	sts := Wire(dir, nil, true, true)
	var sawGlobalHook, sawUniversal bool
	for _, s := range sts {
		switch s.Agent {
		case "cursor-hooks", "gemini-hooks", "claude-hooks", "codex-hooks", "copilot-hooks", "qwen-hooks", "qoder-hooks", "antigravity-hooks":
			sawGlobalHook = true
			if !s.Installed {
				t.Fatalf("global hook %s must be pre-wired, got: %+v", s.Agent, s)
			}
		case "mcp", "AGENTS.md", "gitignore":
			sawUniversal = true
		}
		if !s.Installed && !s.Skipped {
			t.Fatalf("no status may be a real failure in detect-empty mode, got: %+v", s)
		}
	}
	if !sawGlobalHook {
		t.Fatalf("expected global hooks pre-wired for all agents, got: %+v", sts)
	}
	if !sawUniversal {
		t.Fatalf("expected universal per-repo files written, got: %+v", sts)
	}
	// Per-repo agent configs must NOT be created: no instruction files, no
	// .cursor/rules, no .vscode adapters, no claude/gemini per-repo configs.
	for _, rel := range []string{
		"CLAUDE.md", "GEMINI.md", ".github/copilot-instructions.md",
		".cursor/rules", ".vscode/mcp.json", ".claude/settings.json", ".gemini/settings.json",
	} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err == nil {
			t.Fatalf("detect-empty must not create per-repo agent file %s", rel)
		}
	}
	// F10: the universal skills pass DID create .agents/ (the antigravity
	// detector marker), so antigravity's policy must land in the same run.
	if _, err := os.Stat(filepath.Join(dir, ".agents", "rules", "kern.md")); err != nil {
		t.Fatalf(".agents/rules/kern.md not written despite .agents/ being created: %v", err)
	}
}

func TestWireDetectWiresInstructions(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	dir := t.TempDir()

	// Simulate agent presence
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("# project"), 0o644); err != nil {
		t.Fatal(err)
	}

	sts := Wire(dir, nil, true, false)
	found := false
	for _, s := range sts {
		if s.Agent == "claude-instruction" && s.Installed {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected claude-instruction to be wired: %+v", sts)
	}
	// Verify content
	b, err := os.ReadFile(filepath.Join(dir, "CLAUDE.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "kern usage rules") {
		t.Errorf("CLAUDE.md missing kern-first policy")
	}
}

// TestAGENTSMdParity is the AGENTS.md analog of the plugin parity invariant:
// the embedded asset (what `kern setup` installs everywhere) must stay in sync
// with the repo's own root AGENTS.md. Single-sourcing dogfood (commit
// 6e5bf4f): the repo root is intentionally the THIN variant — the full rules
// live in the kern-managed global slot — while the asset remains the FAT
// template for projects with no global slot; byte-equality is intentionally
// false in that mode, and the invariant becomes COUNT parity: the thin root
// must state the same registered catalog size the asset ships. A fat root
// still requires byte-equality. Sync with:
//
//	cp AGENTS.md internal/setup/assets/AGENTS.md
func TestAGENTSMdParity(t *testing.T) {
	emb, err := rulesFS.ReadFile("assets/AGENTS.md")
	if err != nil {
		t.Fatalf("read embedded AGENTS.md: %v", err)
	}
	repo, err := os.ReadFile(filepath.Join("..", "..", "AGENTS.md"))
	if err != nil {
		t.Fatalf("read repo AGENTS.md: %v", err)
	}
	thin := bytes.Contains(repo, []byte("kern usage rules — thin"))
	if !thin {
		if !bytes.Equal(emb, repo) {
			t.Error("internal/setup/assets/AGENTS.md drifted from AGENTS.md — run: cp AGENTS.md internal/setup/assets/AGENTS.md")
		}
		return
	}
	count := 0
	for _, n := range mcp.ToolNames() {
		if strings.HasPrefix(n, "kern_") {
			count++
		}
	}
	re := regexp.MustCompile(`KERN_MCP_FULL=1 for all ` + strconv.Itoa(count) + `\b`)
	if !re.Match(repo) {
		t.Errorf("thin AGENTS.md does not state the registered catalog size (%d tools) — pattern %q", count, re.String())
	}
}

// TestSkillCopiesParity asserts that all copies of each skill playbook across
// .agents/skills, .github/skills, .opencode/skills, and internal/skills/assets
// stay byte-identical.
func TestSkillCopiesParity(t *testing.T) {
	skills := []string{
		"kern-investigate",
		"kern-safe-change",
		"kern-incident-triage",
		"kern-team-orchestration",
		"kern-minimal-change",
	}
	roots := []string{
		filepath.Join("..", "..", ".agents", "skills"),
		filepath.Join("..", "..", ".github", "skills"),
		filepath.Join("..", "..", ".opencode", "skills"),
		filepath.Join("..", "..", "internal", "skills", "assets"),
	}

	for _, s := range skills {
		var canonical []byte
		var canonicalPath string
		for _, r := range roots {
			p := filepath.Join(r, s, "SKILL.md")
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read %s: %v", p, err)
			}
			if canonical == nil {
				canonical = data
				canonicalPath = p
			} else if !bytes.Equal(canonical, data) {
				t.Errorf("%s drifted from %s — run: kern setup to sync", p, canonicalPath)
			}
		}
	}
}

// TestGlobalSkillCopiesParity asserts that every installed global skill copy
// (globalSkillTargets, e.g. ~/.opencode/skills and ~/.agents/skills that opencode
// 1.18.x loads directly) is byte-identical to the canonical internal/skills/assets.
// A stale copy from an old asset version shadows the fresh one on disk, so the
// gate fails loudly instead of letting pre-campaign skills keep loading.
func TestGlobalSkillCopiesParity(t *testing.T) {
	home := globalHomeDir()
	skillNames := []string{
		"kern-investigate",
		"kern-safe-change",
		"kern-incident-triage",
		"kern-team-orchestration",
	}
	canonical := make(map[string][]byte, len(skillNames))
	for _, s := range skillNames {
		data, err := os.ReadFile(filepath.Join("..", "..", "internal", "skills", "assets", s, "SKILL.md"))
		if err != nil {
			t.Fatalf("read canonical internal/skills/assets/%s/SKILL.md: %v", s, err)
		}
		canonical[s] = data
	}
	checked := 0
	for _, target := range agentwire.GlobalSkillTargets {
		if target.IsCursor {
			continue // Cursor targets are converted .mdc rules, not SKILL.md copies
		}
		homeDir := filepath.Join(home, target.HomeDirCheck)
		if _, err := os.Stat(homeDir); err != nil {
			continue // homeDirCheck dir not present on this machine (e.g. CI) — nothing to compare
		}
		checked++
		for _, s := range skillNames {
			p := filepath.Join(home, target.SkillsDir, s, "SKILL.md")
			data, err := os.ReadFile(p)
			if err != nil {
				t.Errorf("%s missing for target %s — run: kern setup to sync", p, target.Agent)
				continue
			}
			if !bytes.Equal(canonical[s], data) {
				t.Errorf("%s drifted from canonical internal/skills/assets/%s/SKILL.md (target %s) — run: kern setup to sync", p, s, target.Agent)
			}
		}
	}
	if checked == 0 {
		t.Skip("no global skill target home directories present on this machine")
	}
}

// TestMCPDocumentationCountsParity asserts that tool counts mentioned in
// docs/mcp/* and docs/mcp-client.md match the live registered catalog count.
func TestMCPDocumentationCountsParity(t *testing.T) {
	countStr := strconv.Itoa(len(mcp.ToolNames()))

	docFiles := []string{
		filepath.Join("..", "..", "docs", "mcp-client.md"),
		filepath.Join("..", "..", "docs", "mcp", "README.md"),
		filepath.Join("..", "..", "docs", "mcp", "versioning.md"),
		filepath.Join("..", "..", "docs", "mcp", "protocol.md"),
	}

	for _, f := range docFiles {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		text := string(data)
		if !strings.Contains(text, countStr) {
			t.Errorf("%s does not mention live tool count %s", f, countStr)
		}
		// Stale counts must not be present
		for _, stale := range []string{"121", "127"} {
			if strings.Contains(text, stale+" tool") || strings.Contains(text, stale+" `kern_*`") || strings.Contains(text, stale+"-tool") {
				t.Errorf("%s contains stale tool count %s", f, stale)
			}
		}
	}
}

func TestWireScaffoldsKernConfig(t *testing.T) {
	dir := t.TempDir()
	Wire(dir, nil, false, false)

	markerPath := filepath.Join(dir, ".kern", "config.json")
	marker, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatalf("missing explicit managed-project marker: %v", err)
	}
	var cfg struct {
		SchemaVersion int  `json:"schema_version"`
		Managed       bool `json:"managed"`
		Guard         struct {
			Enabled bool `json:"enabled"`
		} `json:"guard"`
	}
	if err := json.Unmarshal(marker, &cfg); err != nil {
		t.Fatalf("malformed managed-project marker: %v", err)
	}
	if !cfg.Managed || !cfg.Guard.Enabled || cfg.SchemaVersion != 1 {
		t.Fatalf("marker = %s, want schema 1, managed=true, guard.enabled=true", marker)
	}
	// The marker must upgrade an existing config without clobbering custom keys.
	if err := os.WriteFile(markerPath, []byte(`{"schema_version":1,"llm":{"model":"custom"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	Wire(dir, nil, false, false)
	marker, _ = os.ReadFile(markerPath)
	var upgraded struct {
		Managed bool `json:"managed"`
		Guard   struct {
			Enabled bool `json:"enabled"`
		} `json:"guard"`
		LLM map[string]string `json:"llm"`
	}
	if err := json.Unmarshal(marker, &upgraded); err != nil {
		t.Fatalf("malformed upgraded marker: %v", err)
	}
	if !upgraded.Managed || !upgraded.Guard.Enabled || upgraded.LLM["model"] != "custom" {
		t.Fatalf("upgraded marker = %s, want managed/guard enabled and custom llm preserved", marker)
	}

	profilesPath := filepath.Join(dir, ".kern", "profiles.json")
	b, err := os.ReadFile(profilesPath)
	if err != nil {
		t.Fatalf("missing .kern/profiles.json: %v", err)
	}
	if string(b) != "[]" {
		t.Fatalf("profiles.json = %q, want []", b)
	}
	if fi, err := os.Stat(filepath.Join(dir, ".kern", "skills")); err != nil || !fi.IsDir() {
		t.Fatalf(".kern/skills missing or not a dir: %v", err)
	}

	// An existing profiles.json is never overwritten.
	if err := os.WriteFile(profilesPath, []byte(`[{"name":"mine"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	Wire(dir, nil, false, false)
	b2, _ := os.ReadFile(profilesPath)
	if string(b2) != `[{"name":"mine"}]` {
		t.Fatalf("profiles.json was overwritten: %q", b2)
	}
}

func TestWireProjectScopeSkipsGlobalConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	root := t.TempDir()

	// Project-only wiring: no user-global hook files may appear.
	Wire(root, nil, false, false)
	for _, rel := range []string{".claude/settings.json", ".cursor/hooks.json"} {
		if _, err := os.Stat(filepath.Join(home, rel)); err == nil {
			t.Fatalf("project wiring must not create global file ~/%s", rel)
		}
	}

	// Global wiring: both hook files are created.
	Wire(root, nil, false, true)
	for _, rel := range []string{".claude/settings.json", ".cursor/hooks.json"} {
		if _, err := os.Stat(filepath.Join(home, rel)); err != nil {
			t.Fatalf("--global must create ~/%s: %v", rel, err)
		}
	}
}

// TestWireCopilotWritesMCPConfig verifies the alignment fix: `kern setup
// --agents copilot` must wire BOTH the global preToolUse hook
// (~/.copilot/hooks/kern-pretooluse.json) AND the MCP server config at the
// reference path ~/.copilot/mcp-config.json (mcpServers.kern, command from
// PortableMCPCommand). Previously the global MCP adapter was gated under a
// separate "copilot-cli" name and resolved via XDG (~/.config/.copilot), so an
// explicit --agents copilot run left ~/.copilot with hooks only.
func TestWireCopilotWritesMCPConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config")) // must NOT receive mcp-config.json

	sts := Wire(dir, []string{"copilot"}, false, true)

	// The global MCP config must land directly under HOME, not XDG.
	mcpPath := filepath.Join(dir, ".copilot", "mcp-config.json")
	b, err := os.ReadFile(mcpPath)
	if err != nil {
		t.Fatalf("copilot mcp-config.json not written at %s (statuses: %+v): %v", mcpPath, sts, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("copilot mcp-config.json not valid JSON: %v\n%s", err, b)
	}
	servers, _ := m["mcpServers"].(map[string]any)
	kern, _ := servers["kern"].(map[string]any)
	if kern == nil {
		t.Fatalf("mcpServers.kern missing from copilot mcp-config.json:\n%s", b)
	}
	// Global scope: the command must be absolute so GUI-launched Copilot (which
	// does not inherit the shell PATH) can start the server.
	if kern["command"] != GlobalMCPCommand() {
		t.Errorf("mcpServers.kern command = %v, want %q", kern["command"], GlobalMCPCommand())
	}
	if env, _ := kern["env"].(map[string]any); len(env) != 0 {
		t.Errorf("mcpServers.kern env = %v, want empty (KERN_ALLOW_EXEC must stay opt-in)", env)
	}

	// Hooks must still be wired, and the MCP config must NOT go to XDG.
	if _, err := os.Stat(filepath.Join(dir, ".copilot", "hooks", "kern-pretooluse.json")); err != nil {
		t.Errorf("copilot hooks not written: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config", ".copilot", "mcp-config.json")); err == nil {
		t.Error("copilot mcp-config.json must not be written under XDG_CONFIG_HOME")
	}
}

// TestWireQoderWritesMCPSettings verifies the alignment fix: qoder's hook
// config lives in ~/.qoder/settings.json, so the mcpServers entry must land in
// the SAME file (matching qwen's ~/.qwen/settings.json wiring) instead of a
// separate ~/.qoder/mcp.json. After Wire, settings.json must contain both the
// PreToolUse guard hook and mcpServers.kern.
func TestWireQoderWritesMCPSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))

	sts := Wire(dir, []string{"qoder"}, false, true)

	path := filepath.Join(dir, ".qoder", "settings.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("qoder settings.json not written at %s (statuses: %+v): %v", path, sts, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("qoder settings.json not valid JSON: %v\n%s", err, b)
	}
	servers, _ := m["mcpServers"].(map[string]any)
	if _, ok := servers["kern"].(map[string]any); !ok {
		t.Fatalf("mcpServers.kern missing from qoder settings.json:\n%s", b)
	}
	hooks, _ := m["hooks"].(map[string]any)
	pre, _ := hooks["PreToolUse"].([]any)
	if len(pre) == 0 {
		t.Fatalf("qoder PreToolUse hook missing from settings.json:\n%s", b)
	}
	if !strings.Contains(string(b), " guard hook") {
		t.Fatalf("qoder settings.json does not reference the guard hook command:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(dir, ".qoder", "mcp.json")); err == nil {
		t.Error("qoder mcpServers must live in settings.json, not a separate mcp.json")
	}
}
