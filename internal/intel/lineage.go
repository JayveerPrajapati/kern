package intel

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"time"
)

// CommitLineage summarizes one historical commit touching a file, helping
// agents understand why code evolved before modifying it.
type CommitLineage struct {
	Hash    string `json:"hash"`
	Date    string `json:"date"`
	Author  string `json:"author"`
	Intent  string `json:"intent"`
	Subject string `json:"subject"`
}

// FileLineage returns up to limit recent commits touching relFile in root,
// classified by conventional intent (fix, feat, refactor, perf, security, docs, chore).
func FileLineage(root, relFile string, limit int) ([]CommitLineage, error) {
	if root == "" || relFile == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 5
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "-C", root, "log",
		"-n", intToStr(limit),
		"--pretty=format:%h\t%ad\t%an\t%s",
		"--date=short",
		"--", relFile,
	)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}

	var items []CommitLineage
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) < 4 {
			continue
		}
		subj := strings.TrimSpace(parts[3])
		items = append(items, CommitLineage{
			Hash:    parts[0],
			Date:    parts[1],
			Author:  parts[2],
			Intent:  classifyCommitIntent(subj),
			Subject: subj,
		})
	}
	return items, nil
}

func intToStr(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}

func classifyCommitIntent(subject string) string {
	low := strings.ToLower(strings.TrimSpace(subject))
	switch {
	case strings.HasPrefix(low, "fix") || strings.Contains(low, "bug") || strings.Contains(low, "panic"):
		return "fix"
	case strings.HasPrefix(low, "feat") || strings.Contains(low, "add "):
		return "feat"
	case strings.HasPrefix(low, "perf") || strings.Contains(low, "optim") || strings.Contains(low, "faster"):
		return "perf"
	case strings.HasPrefix(low, "sec") || strings.Contains(low, "cve") || strings.Contains(low, "auth"):
		return "security"
	case strings.HasPrefix(low, "refactor") || strings.Contains(low, "clean") || strings.Contains(low, "extract"):
		return "refactor"
	case strings.HasPrefix(low, "doc"):
		return "docs"
	default:
		return "chore"
	}
}
