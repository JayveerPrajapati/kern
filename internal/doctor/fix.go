package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/JayveerPrajapati/kern/internal/index"
)

// FixAction describes one automated remediation performed by Fix.
type FixAction struct {
	Check   string `json:"check"`
	Applied bool   `json:"applied"`
	Detail  string `json:"detail"`
}

// Fix remediates common local setup/index issues idempotently:
//  1. Ensures .kern/ is excluded in .git/info/exclude when inside a git repo.
//  2. Builds or refreshes the persisted index when missing or stale.
func Fix(root string) []FixAction {
	var actions []FixAction
	if root == "" {
		return actions
	}
	if act, ok := fixGitExclude(root); ok {
		actions = append(actions, act)
	}
	if act, ok := fixIndex(root); ok {
		actions = append(actions, act)
	}
	return actions
}

func fixGitExclude(root string) (FixAction, bool) {
	f := checkGitExclude(root)
	if f.Level == "ok" {
		return FixAction{}, false
	}
	gitDir := filepath.Join(root, ".git")
	fi, err := os.Stat(gitDir)
	if err != nil {
		return FixAction{}, false
	}
	infoDir := filepath.Join(gitDir, "info")
	if !fi.IsDir() {
		b, err := os.ReadFile(gitDir)
		if err != nil {
			return FixAction{Check: "git-exclude", Applied: false, Detail: err.Error()}, true
		}
		line := strings.TrimSpace(string(b))
		if !strings.HasPrefix(line, "gitdir:") {
			return FixAction{Check: "git-exclude", Applied: false, Detail: "unrecognized .git layout"}, true
		}
		target := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
		if !filepath.IsAbs(target) {
			target = filepath.Join(root, target)
		}
		infoDir = filepath.Join(target, "info")
	}
	if err := os.MkdirAll(infoDir, 0o755); err != nil {
		return FixAction{Check: "git-exclude", Applied: false, Detail: err.Error()}, true
	}
	excl := filepath.Join(infoDir, "exclude")
	existing, _ := os.ReadFile(excl)
	for _, line := range strings.Split(string(existing), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == ".kern" || trimmed == ".kern/" {
			return FixAction{}, false
		}
	}
	prefix := ""
	if len(existing) > 0 && !strings.HasSuffix(string(existing), "\n") {
		prefix = "\n"
	}
	updated := append(append([]byte{}, existing...), []byte(prefix+".kern/\n")...)
	if err := os.WriteFile(excl, updated, 0o644); err != nil {
		return FixAction{Check: "git-exclude", Applied: false, Detail: err.Error()}, true
	}
	return FixAction{Check: "git-exclude", Applied: true, Detail: "added .kern/ to .git/info/exclude"}, true
}

func fixIndex(root string) (FixAction, bool) {
	if !index.HasIndexableSources(root) {
		return FixAction{}, false
	}
	ix, err := index.Load(root)
	if err == nil && ix != nil {
		if fresh, _ := indexVerdict(root, ix); fresh {
			return FixAction{}, false
		}
	}
	built, err := index.BuildPersisted(root)
	if err != nil {
		return FixAction{Check: "index", Applied: false, Detail: err.Error()}, true
	}
	return FixAction{
		Check:   "index",
		Applied: true,
		Detail:  fmt.Sprintf("rebuilt persisted index (%d symbols, %d files)", len(built.Symbols), len(built.FileHashes)),
	}, true
}
