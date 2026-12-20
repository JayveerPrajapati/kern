package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	mcproot "github.com/JayveerPrajapati/kern/internal/mcp/root"
	"github.com/JayveerPrajapati/kern/internal/mcpgate"
)

const clientRootsTimeout = 5 * time.Second

// parseFileURI converts an MCP file:// root URI into a clean local path.
// Non-file URIs and empty paths return ("", false).
func parseFileURI(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "file") {
		return "", false
	}
	p := u.Path
	if runtime.GOOS == "windows" {
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			// UNC share: file://server/share/path -> \\server\share\path
			p = `\\` + u.Host + filepath.FromSlash(p)
			return filepath.Clean(p), true
		}
		// Drive path: file:///C:/foo -> C:\foo
		if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
	}
	if p == "" {
		return "", false
	}
	return resolveAbs(filepath.FromSlash(p)), true
}

// sendClientRequest sends a server-initiated JSON-RPC request over stdio and
// waits for the client's correlated response via the samplingPending table.
func (s *Server) sendClientRequest(ctx context.Context, method string, params any, timeout time.Duration) (map[string]any, error) {
	if s.transport != "stdio" {
		return nil, fmt.Errorf("mcp: %s requires stdio transport", method)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = clientRootsTimeout
	}
	s.samplingMu.Lock()
	s.samplingSeq++
	id := fmt.Sprintf("%d", s.samplingSeq)
	if s.samplingPending == nil {
		s.samplingPending = map[string]chan samplingReply{}
	}
	ch := make(chan samplingReply, 1)
	s.samplingPending[id] = ch
	s.samplingMu.Unlock()
	defer func() {
		s.samplingMu.Lock()
		delete(s.samplingPending, id)
		s.samplingMu.Unlock()
	}()

	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		req["params"] = params
	}
	if err := s.write(req); err != nil {
		return nil, fmt.Errorf("mcp: send %s: %w", method, err)
	}

	if dl, ok := ctx.Deadline(); ok {
		if remaining := time.Until(dl); remaining < timeout {
			timeout = remaining
		}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("mcp: %s cancelled: %w", method, ctx.Err())
	case <-timer.C:
		return nil, fmt.Errorf("mcp: %s timed out after %s", method, timeout)
	case rep := <-ch:
		if rep.err != nil {
			return nil, rep.err
		}
		return rep.result, nil
	}
}

// requestClientRoots queries the connected MCP client via roots/list and
// returns the deduplicated local filesystem paths.
func (s *Server) requestClientRoots(ctx context.Context) ([]string, error) {
	res, err := s.sendClientRequest(ctx, "roots/list", map[string]any{}, clientRootsTimeout)
	if err != nil {
		return nil, err
	}
	rawRoots, err := json.Marshal(res["roots"])
	if err != nil {
		return nil, fmt.Errorf("mcp: roots/list invalid roots payload: %w", err)
	}
	var entries []struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(rawRoots, &entries); err != nil {
		return nil, fmt.Errorf("mcp: roots/list decode roots: %w", err)
	}
	var out []string
	seen := map[string]bool{}
	for _, e := range entries {
		if p, ok := parseFileURI(e.URI); ok && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

// applyClientRoots updates the server's workspace roots (and confinement gate,
// when not pinned by KERN_MCP_ROOTS or NewServerForRoot) to client-supplied
// roots and preloads their indexes in the background.
func (s *Server) applyClientRoots(roots []string) bool {
	if len(roots) == 0 || s.rootBound || len(workspaceRootsFromEnv()) > 0 {
		return false
	}
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return false
	}
	s.roots = append([]string(nil), roots...)
	if os.Getenv("KERN_MCP_NO_CONFINE") != "1" {
		g := mcpgate.NewGateForRoots(roots)
		s.gate = g
		s.preTool = g.Check
	}
	s.preloadWG.Add(1)
	s.mu.Unlock()

	go func(targets []string) {
		defer s.preloadWG.Done()
		for _, r := range targets {
			if !isFilesystemRoot(r) {
				_ = s.sessionFor(r)
			}
		}
	}(append([]string(nil), roots...))
	return true
}

// refreshClientRootsAsync queries roots/list in the background so initialize
// returns immediately without blocking on the client's response.
func (s *Server) refreshClientRootsAsync() {
	if s.transport != "stdio" || s.rootBound || len(workspaceRootsFromEnv()) > 0 {
		return
	}
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return
	}
	s.preloadWG.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.preloadWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), clientRootsTimeout)
		defer cancel()
		roots, err := s.requestClientRoots(ctx)
		if err != nil || len(roots) == 0 {
			return
		}
		s.applyClientRoots(roots)
	}()
}

// injectDefaultRoot fills args["root"] from the server's active workspace roots
// (populated via roots/list, KERN_MCP_ROOTS, or NewServerForRoot) when the tool
// declares a "root" property and the caller omitted it (or passed "." / "./")
// while the process cwd is not a plausible project.
func (s *Server) injectDefaultRoot(name string, args map[string]any) map[string]any {
	t, ok := toolByName[name]
	if !ok {
		return args
	}
	props, _ := t.InputSchema["properties"].(map[string]any)
	if _, hasRoot := props["root"]; !hasRoot {
		return args
	}
	if v, exists := args["root"]; exists && v != nil {
		str, isStr := v.(string)
		if !isStr {
			return args
		}
		if tr := strings.TrimSpace(str); tr != "" && tr != "." && tr != "./" {
			return args
		}
	}
	if cwd, err := os.Getwd(); err == nil && mcproot.PlausibleProject(cwd) {
		return args
	}
	var plausible []string
	for _, r := range s.workspaceRoots() {
		if r != "" && !isFilesystemRoot(r) && mcproot.PlausibleProject(r) {
			plausible = append(plausible, r)
		}
	}
	if len(plausible) == 0 {
		return args
	}
	if (name == "kern_search" || name == "kern_impact") && len(plausible) > 1 {
		return args
	}
	if args == nil {
		args = map[string]any{}
	}
	args["root"] = plausible[0]
	return args
}

// federatedRoots returns the plausible workspace roots when the call's root is
// omitted or neutral ("." / "./") and more than one project root is active.
// Multi-root fan-out (kern_search, kern_impact) tags each root's slice with
// the repo directory name so results stay attributable.
func (s *Server) federatedRoots(args map[string]any) []string {
	r := strings.TrimSpace(argString(args, "root"))
	if r != "" && r != "." && r != "./" {
		return nil
	}
	var roots []string
	for _, root := range s.workspaceRoots() {
		if root != "" && !isFilesystemRoot(root) && mcproot.PlausibleProject(root) {
			roots = append(roots, root)
		}
	}
	if len(roots) <= 1 {
		return nil
	}
	return roots
}
