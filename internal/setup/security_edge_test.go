package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/JayveerPrajapati/kern/internal/agentwire"
)

// --- B. mergeJSON path safety (setup_config.go) ---

func TestMergeJSONAllowsDotDotTraversal(t *testing.T) {
	// KNOWN-GAP SENTINEL: mergeJSON calls os.MkdirAll(filepath.Dir(path))
	// with no confinement, so a path containing `..` escapes the intended
	// base directory. This test pins the CURRENT behavior (the write lands
	// outside the base dir); a future fix that rejects traversal will fail
	// it, which is the point. This is not an endorsement of the behavior.
	parent := t.TempDir()
	base := filepath.Join(parent, "proj")
	path := filepath.Join(base, "..", "escape.json")
	if err := mergeJSON(path, "mcp", map[string]any{"command": "/x/kern-mcp"}); err != nil {
		t.Fatalf("mergeJSON: %v", err)
	}
	if _, err := os.Stat(filepath.Join(parent, "escape.json")); err != nil {
		t.Fatalf("file written outside base via `..` is the current behavior; want it present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, "escape.json")); err == nil {
		t.Fatal("file must not be inside base")
	}
}

func TestMergeJSONPreservesPermissionsAndBackupMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file mode bits are not enforced on Windows")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.json")
	if err := os.WriteFile(path, []byte(`{"token":"abc"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mergeJSON(path, "mcp", map[string]any{"kern": map[string]any{"command": "/x/kern-mcp"}}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("0600 not preserved across merge, got %v", fi.Mode().Perm())
	}
	bi, err := os.Stat(path + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if bi.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode not preserved, got %v", bi.Mode().Perm())
	}
}

func TestMergeJSONNewFileDefaultsTo0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file mode bits are not enforced on Windows")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "new.json")
	if err := mergeJSON(path, "mcp", map[string]any{"kern": map[string]any{"command": "/x/kern-mcp"}}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("new file should default to 0600, got %v", fi.Mode().Perm())
	}
}

func TestMergeJSONNonMapKernEntryDoesNotPanic(t *testing.T) {
	// A pre-existing "kern" entry that is NOT a map (e.g. a plain string)
	// must not panic: the `, _` type assertions yield nil and the stale entry
	// is replaced with the real map.
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.json")
	if err := os.WriteFile(path, []byte(`{"mcp":{"kern":"foo"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := mergeJSON(path, "mcp", map[string]any{"command": "/x/kern-mcp"}); err != nil {
		t.Fatalf("mergeJSON must not panic on a non-map kern entry: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("written file not valid JSON: %v\n%s", err, b)
	}
	mcpM, _ := m["mcp"].(map[string]any)
	kernM, _ := mcpM["kern"].(map[string]any)
	if kernM == nil {
		t.Fatal("non-map kern entry was not repaired into a map")
	}
	if kernM["command"] != "/x/kern-mcp" {
		t.Fatalf("kern entry not repaired with the new command: %v", kernM)
	}
}

func TestMergeJSONBackupOverwritesPriorBak(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.json")
	if err := os.WriteFile(path, []byte(`{"v":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".bak", []byte("STALE"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := mergeJSON(path, "mcp", map[string]any{"kern": map[string]any{"command": "/x/kern-mcp"}}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "STALE") {
		t.Fatal("prior .bak was not overwritten")
	}
	if !strings.Contains(string(b), `{"v":1}`) {
		t.Fatalf("backup must be the raw pre-merge content, got %q", b)
	}
}

// --- C. wireCodex TOML injection (setup_codex.go) ---

func TestWireCodexRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		bin  string
		want string
	}{
		{"unix-path", "/usr/local/bin/kern-mcp", `command = "/usr/local/bin/kern-mcp"`},
		// Backslashes must be doubled for TOML (Windows-style bin path).
		{"backslash-path", `C:\kern\bin\kern-mcp.exe`, `command = "C:\\kern\\bin\\kern-mcp.exe"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			t.Setenv("USERPROFILE", dir)
			st := wireCodex(tc.bin)
			if !st.Installed {
				t.Fatalf("wireCodex failed: %s", st.Note)
			}
			b, err := os.ReadFile(filepath.Join(dir, ".codex", "config.toml"))
			if err != nil {
				t.Fatal(err)
			}
			content := string(b)
			if !strings.Contains(content, "[mcp_servers.kern]") {
				t.Fatalf("kern MCP section missing:\n%s", content)
			}
			if !strings.Contains(content, tc.want) {
				t.Fatalf("command entry missing %q:\n%s", tc.want, content)
			}
		})
	}
}

func TestWireCodexQuoteInjection(t *testing.T) {
	// KNOWN-GAP SENTINEL: wireCodex escapes backslashes but NOT double
	// quotes, so a bin path containing `"` is written verbatim and produces
	// malformed TOML (command = "/x/kern"evil/mcp"). This pins the CURRENT
	// behavior; a future fix that escapes quotes will fail this test, which
	// is the point. This is not an endorsement of the behavior.
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	bin := `/x/kern"evil/mcp`
	st := wireCodex(bin)
	if !st.Installed {
		t.Fatalf("wireCodex failed: %s", st.Note)
	}
	b, err := os.ReadFile(filepath.Join(dir, ".codex", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	content := string(b)
	if !strings.Contains(content, bin) {
		t.Fatalf("bin with quote not written verbatim (current behavior):\n%s", content)
	}
	if strings.Contains(content, `\"`) {
		t.Fatal("quotes are currently NOT escaped — saw \\\" unexpectedly")
	}
}

func TestWireCodexRewritesKernTable(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	path := filepath.Join(dir, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	body := "[mcp_servers.kern]\ncommand = \"/custom/bin/kern-mcp\"\n\n[mcp_servers.kern.env]\nKERN_ALLOW_EXEC = \"1\"\n\n[mcp_servers.other]\ncommand = \"/bin/other\"\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	st := wireCodex("/absolute/bin/kern-mcp")
	if !st.Installed {
		t.Fatalf("already-registered codex should report installed: %s", st.Note)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	// The kern table is kern-owned: the command is rewritten to the absolute
	// path (repairs a stale bare command) and the stale exec opt-in removed.
	if !strings.Contains(got, `/absolute/bin/kern-mcp`) {
		t.Fatalf("kern command not rewritten to the absolute path:\n%s", got)
	}
	if strings.Contains(got, "/custom/bin/kern-mcp") {
		t.Fatalf("stale command survived the rewrite:\n%s", got)
	}
	if strings.Contains(got, "KERN_ALLOW_EXEC") {
		t.Fatalf("stale KERN_ALLOW_EXEC must be stripped (exec is opt-in per host):\n%s", got)
	}
	if strings.Count(got, "[mcp_servers.kern]") != 1 {
		t.Fatalf("kern MCP section duplicated:\n%s", got)
	}
	if !strings.Contains(got, "[mcp_servers.other]") {
		t.Fatalf("unrelated server table must be preserved:\n%s", got)
	}
}

// --- D. globalConfig fallback (setup_config.go) ---

func TestGlobalConfigFallsBackToDotWhenHomeMissing(t *testing.T) {
	// os.UserHomeDir() errors when $HOME is empty; globalConfig falls back to
	// home="." so it returns .config/<sub> instead of panicking or returning
	// an empty path.
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	got := globalConfig("kern", "config.json")("")
	want := filepath.Join(".config", "kern", "config.json")
	if got != want {
		t.Fatalf("globalConfig fallback: got %q, want %q", got, want)
	}
}

// --- E. Wire with unknown/invalid/duplicate agent IDs (setup.go) ---

func TestWireUnknownAgentSkipsSilently(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	dir := t.TempDir()
	sts := Wire(dir, []string{"nonexistent"}, false, false)
	for _, s := range sts {
		if s.Agent == "nonexistent" {
			t.Fatal("unknown agent must not produce a status entry")
		}
	}
	// Universal files are still written regardless of the agent list.
	for _, f := range []string{".mcp.json", "AGENTS.md"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("missing %s: %v", f, err)
		}
	}
}

func TestWireEmptyAgentIDNoPanic(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	dir := t.TempDir()
	sts := Wire(dir, []string{""}, false, false)
	if len(sts) == 0 {
		t.Fatal("expected statuses for the universal files")
	}
}

func TestWireDuplicateAgentIdempotent(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	dir := t.TempDir()
	sts := Wire(dir, []string{"opencode", "opencode"}, false, false)
	if !allInstalled(sts, "opencode") {
		t.Fatalf("opencode not installed: %+v", sts)
	}
	b, err := os.ReadFile(filepath.Join(dir, "opencode.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(b), `"kern"`) != 1 {
		t.Fatalf("duplicate agent id double-wrote the kern entry: %s", b)
	}
	if _, err := os.Stat(filepath.Join(dir, ".opencode", "plugins", "kern.ts")); err != nil {
		t.Fatalf("opencode plugin missing: %v", err)
	}
}

// --- F. opencode wiring must not enable exec (deep-dive C1, 2026-10-03) ---

// TestWireOpencodeDoesNotEnableExec pins the C1 contract: `kern setup` must
// not silently write KERN_ALLOW_EXEC=1 into the project opencode.json. Exec
// is opt-in per host (docs/security/threat-model.md "Opt-in power"), matching
// wireMCPJSON's documented empty env. The repair pass also verifies that a
// kern entry written by an older kern WITH the env var is repaired away,
// because mergeJSON replaces the whole kern entry.
func TestWireOpencodeDoesNotEnableExec(t *testing.T) {
	dir := t.TempDir()
	if st := agentwire.WireOpencode(dir); !st.Installed {
		t.Fatalf("wireOpencode not installed: %+v", st)
	}
	assertNoExecEnv := func(stage string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, "opencode.json"))
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			MCP map[string]struct {
				Environment map[string]string `json:"environment"`
			} `json:"mcp"`
		}
		if err := json.Unmarshal(data, &cfg); err != nil {
			t.Fatalf("%s: opencode.json not valid JSON: %v", stage, err)
		}
		entry, ok := cfg.MCP["kern"]
		if !ok {
			t.Fatalf("%s: no kern entry in opencode.json: %s", stage, data)
		}
		if v, present := entry.Environment["KERN_ALLOW_EXEC"]; present {
			t.Fatalf("%s: KERN_ALLOW_EXEC=%q present; exec must be opt-in per host", stage, v)
		}
	}
	assertNoExecEnv("fresh wiring")

	// Stale repair: an older kern wrote KERN_ALLOW_EXEC=1; re-running setup
	// must remove it (and must not clobber sibling mcp entries).
	old := `{"mcp":{"kern":{"type":"local","command":["kern-mcp"],"enabled":true,"environment":{"KERN_ALLOW_EXEC":"1"}},"other":{"enabled":true}}}`
	if err := os.WriteFile(filepath.Join(dir, "opencode.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := agentwire.WireOpencode(dir); !st.Installed {
		t.Fatalf("wireOpencode (repair pass) not installed: %+v", st)
	}
	assertNoExecEnv("repair pass")
	data, err := os.ReadFile(filepath.Join(dir, "opencode.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		MCP map[string]json.RawMessage `json:"mcp"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.MCP["other"]; !ok {
		t.Fatalf("repair clobbered a sibling mcp entry: %s", data)
	}
}
