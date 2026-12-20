package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/JayveerPrajapati/kern/internal/intel"
	mcpcontext "github.com/JayveerPrajapati/kern/internal/mcp/context"
)

// contextHooks wires the server state the context-family handlers need: the
// workspace roots (kern_compact_file resolves bare absolute paths against
// them) and the session index loader (kern_onboard refreshes the project
// index). The other handlers (buddy, project_map, pack, fit_context) are
// Server-independent.
func (s *Server) contextHooks() mcpcontext.Hooks {
	return mcpcontext.Hooks{
		LoadIndex: s.loadIndex,
		Roots:     func() []string { return s.roots },
	}
}

func (s *Server) handleCompact(ctx context.Context, args map[string]any) (string, error) {
	if err := s.gateSourceRead(ctx, args); err != nil {
		return "", err
	}
	return mcpcontext.Compact(ctx, s.contextHooks(), args)
}

func (s *Server) handleBuddy(ctx context.Context, args map[string]any) (string, error) {
	out, err := mcpcontext.Buddy(ctx, args)
	if err != nil {
		return "", err
	}
	if task := strings.TrimSpace(argString(args, "task")); task != "" {
		if ix, ierr := s.loadIndex(ctx, argString(args, "root")); ierr == nil && ix != nil {
			hits := intel.RankedSearchHybrid(ix, task, 5)
			if len(hits) > 0 {
				var sb strings.Builder
				sb.WriteString("\n\n## Task Focus\n")
				for _, h := range hits {
					sb.WriteString(fmt.Sprintf("- %s %s (%s:%d)\n", h.Kind, h.FullName(), h.File, h.Line))
				}
				out += sb.String()
			}
		}
	}
	return out, nil
}

func (s *Server) handleOnboard(ctx context.Context, args map[string]any) (string, error) {
	return mcpcontext.Onboard(ctx, s.contextHooks(), args)
}

func (s *Server) handleProjectMap(ctx context.Context, args map[string]any) (string, error) {
	return mcpcontext.ProjectMap(ctx, args)
}

func (s *Server) handlePack(ctx context.Context, args map[string]any) (string, error) {
	return mcpcontext.Pack(ctx, args)
}

func (s *Server) handleFitContext(ctx context.Context, args map[string]any) (string, error) {
	if err := s.gateSourceRead(ctx, args); err != nil {
		return "", err
	}
	return mcpcontext.FitContext(ctx, args)
}
