package mcp

import (
	"context"
	"time"

	"github.com/JayveerPrajapati/kern/internal/index"
	"github.com/JayveerPrajapati/kern/internal/intel"
	"github.com/JayveerPrajapati/kern/internal/mcp/review"
)

const (
	reviewSnapMax = 64
	reviewSnapTTL = time.Hour
)

// reviewSnapEntry ties a semantic snapshot baseline to the index instance it
// was built from. While the same index instance is served, the snapshot is
// current and the next call can skip rebuilding it.
type reviewSnapEntry struct {
	snap *intel.SemanticSnapshot
	ix   *index.Index
	seen time.Time
}

func (s *Server) reviewHooks() review.Hooks {
	return review.Hooks{
		LoadIndex:      s.loadIndex,
		ChangedContext: s.changedContext,
	}
}

func (s *Server) handleChanges(ctx context.Context, args map[string]any) (string, error) {
	return review.Changes(ctx, s.reviewHooks(), args)
}

// appendSemanticSnapshotDiff records the first snapshot seen for root as the
// baseline and appends a rendered diff whenever a later call (review or verify)
// observes semantic changes against it.
func (s *Server) appendSemanticSnapshotDiff(ctx context.Context, root, text string) string {
	ix, err := s.loadIndex(ctx, root)
	if err != nil || ix == nil {
		return text
	}
	root = resolveRoot(root)
	now := time.Now()
	s.reviewSnapMu.Lock()
	if s.reviewSnaps == nil {
		s.reviewSnaps = map[string]*reviewSnapEntry{}
	}
	entry := s.reviewSnaps[root]
	fresh := entry != nil && now.Sub(entry.seen) <= reviewSnapTTL
	var base *intel.SemanticSnapshot
	if fresh {
		entry.seen = now
		if entry.ix == ix {
			s.reviewSnapMu.Unlock()
			return text
		}
		base = entry.snap
	}
	s.reviewSnapMu.Unlock()

	working := intel.BuildSemanticSnapshot(ix)
	suffix := ""
	if base != nil {
		if diff := intel.DiffSemanticSnapshots(base, working); diff != nil {
			if rendered := diff.Render(); rendered != "" {
				suffix = "\n\n## Semantic Snapshot Diff\n" + rendered
			}
		}
	}

	s.reviewSnapMu.Lock()
	if s.reviewSnaps == nil {
		s.reviewSnaps = map[string]*reviewSnapEntry{}
	}
	s.reviewSnaps[root] = &reviewSnapEntry{snap: working, ix: ix, seen: now}
	if len(s.reviewSnaps) > reviewSnapMax {
		var oldestKey string
		var oldest time.Time
		for k, e := range s.reviewSnaps {
			if k == root || e == nil {
				continue
			}
			if oldestKey == "" || e.seen.Before(oldest) {
				oldestKey, oldest = k, e.seen
			}
		}
		if oldestKey != "" {
			delete(s.reviewSnaps, oldestKey)
		}
	}
	s.reviewSnapMu.Unlock()
	return text + suffix
}

func (s *Server) handleReview(ctx context.Context, args map[string]any) (string, error) {
	text, err := review.Review(ctx, s.reviewHooks(), args)
	if err != nil {
		return "", err
	}
	text = s.appendSemanticSnapshotDiff(ctx, resolveRoot(argString(args, "root")), text)
	return s.appendContextGuidance(args, text), nil
}

func (s *Server) handleHubs(ctx context.Context, args map[string]any) (string, error) {
	return review.Hubs(ctx, s.reviewHooks(), args)
}

func (s *Server) handleTestGaps(ctx context.Context, args map[string]any) (string, error) {
	return review.TestGaps(ctx, s.reviewHooks(), args)
}
