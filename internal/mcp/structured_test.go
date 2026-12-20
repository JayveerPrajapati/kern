package mcp

import (
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestMCPOutputSchemaAndStructuredContent(t *testing.T) {
	t.Setenv("KERN_MCP_ROOTS", "")
	s := NewServer(strings.NewReader(""), io.Discard)
	_ = s.dispatch(rpcRequest{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "initialize"})

	listResp := s.dispatch(rpcRequest{JSONRPC: "2.0", ID: json.RawMessage("2"), Method: "tools/list"}).(map[string]any)
	toolsList := listResp["result"].(map[string]any)["tools"].([]Tool)
	foundSchema := false
	for _, tl := range toolsList {
		if tl.Name == "kern_search" && tl.OutputSchema != nil {
			foundSchema = true
			break
		}
	}
	if !foundSchema {
		t.Fatal("expected kern_search to advertise OutputSchema in tools/list")
	}

	sc := buildStructuredContent("kern_search", "line1\nline2\n", nil)
	if sc == nil || sc["tool"] != "kern_search" || sc["summary"] != "line1" {
		t.Fatalf("unexpected structuredContent: %+v", sc)
	}
}
