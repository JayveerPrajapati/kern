package mcp

import (
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
)

type tripwireTransport struct {
	calls atomic.Int64
	last  atomic.Value // string
}

func (tr *tripwireTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr.calls.Add(1)
	tr.last.Store(fmt.Sprintf("%s %s", req.Method, req.URL.String()))
	return nil, errors.New("outbound network call blocked by TestZeroOutboundNetworkByDefault")
}

// TestZeroOutboundNetworkByDefault proves kern's core local-first privacy
// claim: initializing the MCP server, listing tools, and running kern_search
// over a local repo makes zero outbound HTTP requests.
func TestZeroOutboundNetworkByDefault(t *testing.T) {
	prev := http.DefaultTransport
	tw := &tripwireTransport{}
	http.DefaultTransport = tw
	t.Cleanup(func() { http.DefaultTransport = prev })

	root := fixtureRoot(t)
	s := e2eDefaultServer(t, root)

	doHTTP(t, s, "POST", "application/json",
		`{"jsonrpc":"2.0","id":9001,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"privacy-test","version":"1"}}}`,
		nil)
	doHTTP(t, s, "POST", "application/json",
		`{"jsonrpc":"2.0","id":9002,"method":"tools/list"}`, nil)
	call := e2eCall(t, s, 9003, "kern_search", map[string]any{
		"root":  root,
		"query": "NewServer",
		"limit": 5,
	})
	assertE2EContract(t, "privacy/zero-outbound-network", call, e2eContract{
		Success:        true,
		MustContain:    []string{"NewServer"},
		WantProvenance: true,
	})

	if n := tw.calls.Load(); n != 0 {
		last, _ := tw.last.Load().(string)
		t.Fatalf("expected 0 outbound HTTP requests by default, got %d (last: %s)", n, last)
	}
}
