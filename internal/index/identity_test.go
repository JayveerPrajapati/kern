package index

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// testGit runs a git command in dir via the package's runGit helper, failing
// the test on error.
func testGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	// -c core.hooksPath= isolates fixture repos from machine-global git hooks
	// (kern install hook --global): fixtures commit content the global
	// pre-commit gate could block, and the global post-commit hook's memory
	// writes would dirty the "clean tree" the TreeOID fast path asserts on.
	// Production runGit (identity.go) stays untouched — it serves read paths.
	out, err := runGit(dir, append([]string{"-c", "core.hooksPath="}, args...)...)
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return out
}

func TestFreshnessProof_GitApplyDetected(t *testing.T) {
	// This test mutates files and re-checks the SAME index instance, so the
	// freshness-proof memo must be off (it re-serves the last verdict for
	// KERN_FRESHNESS_PROOF_CACHE_MS).
	t.Setenv("KERN_FRESHNESS_PROOF_CACHE_MS", "0")
	dir := t.TempDir()
	testGit(t, dir, "init")
	mainGo := "package main\n\nfunc A() {}\n\nfunc B() {}\n"
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, []byte(mainGo), 0o644); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "add", "main.go")

	ix, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ix.Identity == nil {
		t.Fatal("Build must set Identity")
	}
	if ix.Identity.TreeOID == "" {
		t.Fatal("Identity.TreeOID must be set for a git worktree")
	}

	if p := ix.FreshnessProof(dir); p.Verdict != FreshnessFresh {
		t.Fatalf("initial FreshnessProof verdict = %q; want %q (recorded tree %s)",
			p.Verdict, FreshnessFresh, p.Recorded.TreeOID)
	}
	if ix.Stale() {
		t.Fatal("Stale() should be false right after Build")
	}

	// Capture the pre-edit mtime, mutate the file, then restore the mtime to
	// simulate git apply's mtime-preserving edit.
	fi, err := os.Stat(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	oldMtime := fi.ModTime()

	mutated := mainGo + "func C() {}\n"
	if err := os.WriteFile(mainPath, []byte(mutated), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(mainPath, oldMtime, oldMtime); err != nil {
		t.Fatal(err)
	}
	fi2, err := os.Stat(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if !fi2.ModTime().Equal(oldMtime) {
		t.Fatalf("test setup: mtime not preserved (%v != %v)", fi2.ModTime(), oldMtime)
	}

	p := ix.FreshnessProof(dir)
	if p.Verdict != FreshnessStale {
		t.Errorf("after mtime-preserving edit: verdict = %q; want %q (tree %s -> %s)",
			p.Verdict, FreshnessStale, p.Recorded.TreeOID, p.Current.TreeOID)
	}
	if !ix.Stale() {
		t.Error("Stale() must be true after an mtime-preserving edit (git apply regression)")
	}
}

// TestFreshnessProof_NonGitRepo: without git, TreeOID is empty and the
// content root is the only signal — any edit must flip the verdict to stale.
func TestFreshnessProof_NonGitRepo(t *testing.T) {
	// Mutate-then-recheck on one instance: memo off (see GitApplyDetected).
	t.Setenv("KERN_FRESHNESS_PROOF_CACHE_MS", "0")
	dir := writeTree(t, map[string]string{
		"main.go": "package main\n\nfunc A() {}\n",
	})
	ix, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ix.Identity == nil {
		t.Fatal("Build must set Identity")
	}
	if ix.Identity.TreeOID != "" {
		t.Fatalf("non-git repo must have empty TreeOID, got %q", ix.Identity.TreeOID)
	}
	if p := ix.FreshnessProof(dir); p.Verdict != FreshnessFresh {
		t.Fatalf("initial FreshnessProof verdict = %q; want %q", p.Verdict, FreshnessFresh)
	}

	if err := os.WriteFile(filepath.Join(dir, "main.go"),
		[]byte("package main\n\nfunc A() {}\n\nfunc B() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := ix.FreshnessProof(dir)
	if p.Verdict != FreshnessStale {
		t.Errorf("after edit in non-git repo: verdict = %q; want %q", p.Verdict, FreshnessStale)
	}
	if p.Current.TreeOID != "" {
		t.Errorf("current TreeOID should stay empty in a non-git repo, got %q", p.Current.TreeOID)
	}
}

// TestFreshnessProof_NilIdentity: an index without a recorded identity cannot
// be proven — the verdict is "unknown", and Stale() fails closed to true.
func TestFreshnessProof_NilIdentity(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"main.go": "package main\n\nfunc A() {}\n",
	})
	ix, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	ix.Identity = nil

	if p := ix.FreshnessProof(dir); p.Verdict != FreshnessUnknown {
		t.Errorf("FreshnessProof verdict = %q; want %q", p.Verdict, FreshnessUnknown)
	}
	if p := ix.FreshnessProofStrict(dir); p.Verdict != FreshnessUnknown {
		t.Errorf("FreshnessProofStrict verdict = %q; want %q", p.Verdict, FreshnessUnknown)
	}
	// Mutate so even the defensive legacyStale hash walk reports a change;
	// Stale must return true (fail-closed) regardless.
	if err := os.WriteFile(filepath.Join(dir, "main.go"),
		[]byte("package main\n\nfunc A() {}\n\nfunc B() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mutTime := time.Now().Add(time.Second)
	_ = os.Chtimes(filepath.Join(dir, "main.go"), mutTime, mutTime)
	if !ix.Stale() {
		t.Error("Stale() must be true when Identity is nil (fail-closed)")
	}
}

// TestTreeOID_CleanTreeFastPath pins the cheap path: on a clean worktree the
// tree OID must equal HEAD^{tree} (the fast path), and untracked tool-state
// dirs (.kern, .blueprint) must NOT dirty the tree — otherwise every index
// save / audit append would flip the OID and defeat freshness.
func TestTreeOID_CleanTreeFastPath(t *testing.T) {
	dir := t.TempDir()
	testGit(t, dir, "init")
	testGit(t, dir, "config", "user.name", "t")
	testGit(t, dir, "config", "user.email", "t@t")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc A() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "add", "main.go")
	testGit(t, dir, "commit", "-qm", "init")

	head := testGit(t, dir, "rev-parse", "HEAD^{tree}")
	if head == "" {
		t.Fatal("HEAD^{tree} unexpectedly empty")
	}
	if got := treeOID(dir); got != head {
		t.Fatalf("treeOID on clean tree = %q, want HEAD^{tree} %q (fast path)", got, head)
	}

	// Untracked tool-state dirs are excluded from the identity: creating them
	// must not change the OID.
	for _, d := range []string{".kern", ".blueprint"} {
		if err := os.MkdirAll(filepath.Join(dir, d, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, d, "sub", "state.jsonl"), []byte("audit entry\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := treeOID(dir); got != head {
		t.Fatalf("treeOID with untracked .kern/.blueprint = %q, want %q (excluded dirs must not dirty the tree)", got, head)
	}
}

// TestTreeOID_DirtyTreeSlowPath: any real change (staged or unstaged, inside
// the compared set) must flip the OID, and the OID must equal the slow path's
// throwaway-index write-tree result (both paths agree on the same file set).
func TestTreeOID_DirtyTreeSlowPath(t *testing.T) {
	dir := t.TempDir()
	testGit(t, dir, "init")
	testGit(t, dir, "config", "user.name", "t")
	testGit(t, dir, "config", "user.email", "t@t")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc A() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "add", "main.go")
	testGit(t, dir, "commit", "-qm", "init")
	head := testGit(t, dir, "rev-parse", "HEAD^{tree}")

	// Unstaged edit inside the compared set: OID must differ from HEAD and
	// match the slow-path computation (staging the whole tree into a
	// throwaway index produces the same tree object).
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc A() {}\n\nfunc B() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := treeOID(dir)
	if got == "" || got == head {
		t.Fatalf("treeOID after edit = %q, want non-empty and != HEAD^{tree} %q", got, head)
	}
	// Manual slow-path reproduction: throwaway index staging.
	tmp, err := os.CreateTemp("", "kern-treeoid-check-*")
	if err != nil {
		t.Fatal(err)
	}
	idxPath := tmp.Name()
	_ = tmp.Close()
	if err := os.Remove(idxPath); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(idxPath) }()
	env := append(os.Environ(), "GIT_INDEX_FILE="+idxPath)
	add := exec.Command("git", "-C", dir, "add", "-A", "--ignore-errors", "--", ".", ":(exclude).blueprint")
	add.Env = env
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("throwaway add: %v\n%s", err, out)
	}
	wt := exec.Command("git", "-C", dir, "write-tree")
	wt.Env = env
	out, err := wt.Output()
	if err != nil {
		t.Fatal(err)
	}
	if slow := strings.TrimSpace(string(out)); slow != got {
		t.Fatalf("treeOID = %q, slow-path write-tree = %q (fast/slow must agree)", got, slow)
	}

	// Staging does not change the working tree, so the identity is unchanged:
	// the tree OID measures the tree ON DISK, not the git index. This is what
	// makes the fast path safe — `git add` alone never dirties the identity.
	testGit(t, dir, "add", "main.go")
	if staged := treeOID(dir); staged != got {
		t.Fatalf("treeOID changed after staging = %q, want %q (staging must not change the working-tree identity)", staged, got)
	}
}

// TestTreeOID_SlowPathWithGitignoredKern reproduces the live defect: a repo
// with a gitignored .kern directory (untracked tool state — index.json lives
// there) plus a dirty tree forces the slow path, and the slow path must still
// produce a non-empty OID. The old add command excluded .kern via a pathspec,
// which makes `git add` exit 1 ("The following paths are ignored by one of
// your .gitignore files: .kern") whenever .kern exists — aborting the whole
// slow path with "" and silently disabling the tree-OID identity in every
// kern-using repo. .kern must be excluded via git's own ignore rules
// (auto-skipped by `git add -A`), not via pathspec.
func TestTreeOID_SlowPathWithGitignoredKern(t *testing.T) {
	dir := t.TempDir()
	testGit(t, dir, "init")
	testGit(t, dir, "config", "user.name", "t")
	testGit(t, dir, "config", "user.email", "t@t")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc A() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// .kern is gitignored (kern's own convention, so `git add -A` auto-skips
	// it) and holds untracked tool state.
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".kern/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "add", "-A")
	testGit(t, dir, "commit", "-qm", "init")
	head := testGit(t, dir, "rev-parse", "HEAD^{tree}")
	if head == "" {
		t.Fatal("HEAD^{tree} unexpectedly empty")
	}
	if err := os.MkdirAll(filepath.Join(dir, ".kern"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".kern", "index.json"), []byte(`{"x":1}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Dirty tree (unstaged edit) forces the SLOW path — the fast path would
	// short-circuit on the porcelain status and never exercise the fixed add
	// command.
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc A() {}\n\nfunc B() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := treeOID(dir)
	if got == "" {
		t.Fatal("treeOID = \"\" with a gitignored .kern dir present — the slow-path add must not abort on the ignored path (live defect regression)")
	}
	if got == head {
		t.Fatalf("treeOID = %q, want != HEAD^{tree} %q (the dirty edit must be captured)", got, head)
	}

	// Reference: manual slow-path reproduction with the production command.
	tmp, err := os.CreateTemp("", "kern-treeoid-kern-*")
	if err != nil {
		t.Fatal(err)
	}
	idxPath := tmp.Name()
	_ = tmp.Close()
	if err := os.Remove(idxPath); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(idxPath) }()
	env := append(os.Environ(), "GIT_INDEX_FILE="+idxPath)
	add := exec.Command("git", "-C", dir, "add", "-A", "--ignore-errors", "--", ".", ":(exclude).blueprint")
	add.Env = env
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("throwaway add: %v\n%s", err, out)
	}
	wt := exec.Command("git", "-C", dir, "write-tree")
	wt.Env = env
	out, err := wt.Output()
	if err != nil {
		t.Fatal(err)
	}
	if slow := strings.TrimSpace(string(out)); slow != got {
		t.Fatalf("treeOID = %q, slow-path write-tree = %q (must agree; .kern auto-skipped via .gitignore)", got, slow)
	}
}

// TestFreshnessProofStrict_LazyCurrentTreeOID pins the Phase 3 provenance
// contract: the strict verdict comes SOLELY from the content walk, so
// Current.TreeOID is LAZY — empty on a successful walk (omitted from the
// emitted JSON) and only ever computed for the walk-failure "trust git"
// fallback. Recorded.TreeOID is untouched (still the build-time identity the
// warm TreeOIDProbe depends on).
func TestFreshnessProofStrict_LazyCurrentTreeOID(t *testing.T) {
	dir := t.TempDir()
	testGit(t, dir, "init")
	testGit(t, dir, "config", "user.name", "t")
	testGit(t, dir, "config", "user.email", "t@t")
	mainGo := "package main\n\nfunc A() {}\n\nfunc B() {}\n"
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, []byte(mainGo), 0o644); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "add", "main.go")
	testGit(t, dir, "commit", "-qm", "init")

	ix, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ix.Identity == nil || ix.Identity.TreeOID == "" {
		t.Fatalf("Build must record a git TreeOID, got %+v", ix.Identity)
	}

	p := ix.FreshnessProofStrict(dir)
	if p.Verdict != FreshnessFresh {
		t.Fatalf("strict verdict = %q, want %q", p.Verdict, FreshnessFresh)
	}
	if p.Current.TreeOID != "" {
		t.Errorf("Current.TreeOID = %q, want \"\" on a successful walk (lazy; omitempty omits it from JSON)", p.Current.TreeOID)
	}
	if p.Current.ContentRoot == "" {
		t.Error("Current.ContentRoot must be populated on a successful walk (it is the verdict signal)")
	}
	if p.Recorded.TreeOID != ix.Identity.TreeOID {
		t.Errorf("Recorded.TreeOID = %q, want build-time %q (recorded identity untouched)", p.Recorded.TreeOID, ix.Identity.TreeOID)
	}

	// The strict probe still detects mtime-preserving edits via the content
	// walk — and even on the stale verdict Current.TreeOID stays empty.
	fi, err := os.Stat(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	oldMtime := fi.ModTime()
	mutated := "package main\n\nfunc C() {}\n\nfunc B() {}\n" // same-length A->C swap
	if len(mutated) != len(mainGo) {
		t.Fatalf("test setup: mutated length %d != original %d", len(mutated), len(mainGo))
	}
	if err := os.WriteFile(mainPath, []byte(mutated), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(mainPath, oldMtime, oldMtime); err != nil {
		t.Fatal(err)
	}
	fi2, err := os.Stat(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if !fi2.ModTime().Equal(oldMtime) {
		t.Fatalf("test setup: mtime not preserved (%v != %v)", fi2.ModTime(), oldMtime)
	}

	p = ix.FreshnessProofStrict(dir)
	if p.Verdict != FreshnessStale {
		t.Errorf("strict verdict after mtime-preserving edit = %q, want %q (content walk is the signal)", p.Verdict, FreshnessStale)
	}
	if p.Current.TreeOID != "" {
		t.Errorf("Current.TreeOID = %q after mtime-preserving edit, want \"\" (verdict comes from the content walk, not git)", p.Current.TreeOID)
	}
}

// TestFreshnessProofStrict_BrokenSymlinkConsistentSkip pins the M1 walk-
// selection fix: a broken symlink (non-regular file) is skipped by BOTH the
// build walk and the strict content walk, so it can never force a walk
// failure or a permanent false-STALE verdict. The strict proof converges via
// the content walk alone (a broken symlink adds nothing to either side's
// file set), and a content edit still flips the verdict to stale — the
// content proof, not the git fallback, is authoritative. (Before the fix the
// proof walk followed the symlink and read-failed, forcing the trust-git
// fallback on every check; git-trust is now reserved for genuine transient
// read failures, pinned separately.)
func TestFreshnessProofStrict_BrokenSymlinkConsistentSkip(t *testing.T) {
	dir := t.TempDir()
	testGit(t, dir, "init")
	testGit(t, dir, "config", "user.name", "t")
	testGit(t, dir, "config", "user.email", "t@t")
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, []byte("package main\n\nfunc A() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A broken symlink is skipped by Build (non-regular) and — after the M1
	// fix — by the content walk too, so it never reaches the readFile worker.
	if err := os.Symlink(filepath.Join(dir, "does-not-exist.go"), filepath.Join(dir, "broken.go")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink requires privilege on Windows: %v", err)
		}
		t.Fatal(err)
	}
	testGit(t, dir, "add", "-A")
	testGit(t, dir, "commit", "-qm", "init")

	ix, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ix.Identity == nil || ix.Identity.TreeOID == "" {
		t.Fatalf("Build must record a git TreeOID, got %+v", ix.Identity)
	}

	// Same tree as build time: the content walk succeeds (symlink skipped),
	// so the verdict is fresh WITHOUT the git fallback — Current.TreeOID stays
	// empty because the content proof decided, exactly like the clean-tree
	// path.
	p := ix.FreshnessProofStrict(dir)
	if p.Verdict != FreshnessFresh {
		t.Fatalf("strict verdict with broken symlink + matching tree = %q, want %q (content walk converges)", p.Verdict, FreshnessFresh)
	}
	if p.Current.TreeOID != "" {
		t.Errorf("Current.TreeOID = %q, want \"\" (verdict must come from the content walk, not git)", p.Current.TreeOID)
	}

	// Change the tree after build: the content root differs, so the verdict
	// is stale — the content proof catches it, no git fallback needed.
	if err := os.WriteFile(mainPath, []byte("package main\n\nfunc A() {}\n\nfunc B() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p = ix.FreshnessProofStrict(dir)
	if p.Verdict != FreshnessStale {
		t.Errorf("strict verdict with broken symlink + changed tree = %q, want %q (content proof must catch the edit)", p.Verdict, FreshnessStale)
	}
}
