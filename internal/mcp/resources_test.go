package mcp

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/JayveerPrajapati/kern/internal/index"
)

func TestMCPResourcesLifecycle(t *testing.T) {
	s := NewServer(strings.NewReader(""), io.Discard)
	initReq := rpcRequest{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "initialize"}
	if resp := s.dispatch(initReq); resp == nil {
		t.Fatal("expected initialize response")
	}

	listResp := s.dispatch(rpcRequest{JSONRPC: "2.0", ID: json.RawMessage("2"), Method: "resources/list"}).(map[string]any)
	resMap := listResp["result"].(map[string]any)
	list := resMap["resources"].([]mcpResource)
	if len(list) != 2 {
		t.Fatalf("expected 2 resources, got %d", len(list))
	}

	subParams, _ := json.Marshal(map[string]string{"uri": resourceProjectMapURI})
	subResp := s.dispatch(rpcRequest{JSONRPC: "2.0", ID: json.RawMessage("3"), Method: "resources/subscribe", Params: subParams}).(map[string]any)
	if _, hasErr := subResp["error"]; hasErr {
		t.Fatalf("unexpected subscribe error: %v", subResp["error"])
	}

	readResp := s.dispatch(rpcRequest{JSONRPC: "2.0", ID: json.RawMessage("4"), Method: "resources/read", Params: subParams}).(map[string]any)
	if _, hasErr := readResp["error"]; hasErr {
		t.Fatalf("unexpected read error: %v", readResp["error"])
	}

	unsubResp := s.dispatch(rpcRequest{JSONRPC: "2.0", ID: json.RawMessage("5"), Method: "resources/unsubscribe", Params: subParams}).(map[string]any)
	if _, hasErr := unsubResp["error"]; hasErr {
		t.Fatalf("unexpected unsubscribe error: %v", unsubResp["error"])
	}
}

func TestMCPResourceUpdatedNotification(t *testing.T) {
	var out bytes.Buffer
	s := NewServer(strings.NewReader(""), &out)
	root := t.TempDir()
	s.roots = []string{root}
	_ = s.dispatch(rpcRequest{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "initialize"})

	subParams, _ := json.Marshal(map[string]string{"uri": resourceProjectHealthURI})
	_ = s.dispatch(rpcRequest{JSONRPC: "2.0", ID: json.RawMessage("2"), Method: "resources/subscribe", Params: subParams})

	if err := s.publishIndex(root, &index.Index{FileHashes: map[string]string{"a.go": "h1"}}); err != nil {
		t.Fatalf("publishIndex: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, `"notifications/resources/updated"`) || !strings.Contains(got, resourceProjectHealthURI) {
		t.Fatalf("expected notifications/resources/updated for %s, got %q", resourceProjectHealthURI, got)
	}
}
