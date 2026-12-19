package mcp

import (
	"encoding/json"

	"github.com/JayveerPrajapati/kern/internal/index"
)

const (
	resourceProjectMapURI    = "kern://project/map"
	resourceProjectHealthURI = "kern://project/health"
)

type mcpResource struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description"`
	MimeType    string `json:"mimeType"`
}

func mcpResources() []mcpResource {
	return []mcpResource{
		{
			URI:         resourceProjectMapURI,
			Name:        "Project Symbol Map",
			Description: "Directory layout and symbol summary for the active workspace root.",
			MimeType:    "text/markdown",
		},
		{
			URI:         resourceProjectHealthURI,
			Name:        "Index Health",
			Description: "Persisted index freshness, symbol count, and build metadata.",
			MimeType:    "application/json",
		},
	}
}

func (s *Server) resourceReadResponse(id json.RawMessage, params json.RawMessage) any {
	var p struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.URI == "" {
		return errorResponse(id, -32602, "invalid params: uri is required")
	}
	root := "."
	if len(s.roots) > 0 && s.roots[0] != "" {
		root = s.roots[0]
	}

	switch p.URI {
	case resourceProjectMapURI:
		text := s.projectMapResourceText(root)
		return map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"result": map[string]any{
				"contents": []any{
					map[string]any{"uri": p.URI, "mimeType": "text/markdown", "text": text},
				},
			},
		}
	case resourceProjectHealthURI:
		view := index.DiskIndexView(root)
		if view == nil {
			view = map[string]any{"root": root, "built": false}
		}
		raw, _ := json.MarshalIndent(view, "", "  ")
		return map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"result": map[string]any{
				"contents": []any{
					map[string]any{"uri": p.URI, "mimeType": "application/json", "text": string(raw)},
				},
			},
		}
	default:
		return errorResponse(id, -32602, "unknown resource uri: "+p.URI)
	}
}

func (s *Server) projectMapResourceText(root string) string {
	view := index.DiskIndexView(root)
	if view == nil {
		return "# kern project map\n\nNo persisted index yet for `" + root + "`. Run `kern index .` or call `kern_buddy`."
	}
	b, _ := json.MarshalIndent(view, "", "  ")
	return "# kern project map\n\n```json\n" + string(b) + "\n```\n"
}

func (s *Server) resourceSubscribeResponse(id json.RawMessage, params json.RawMessage, subscribe bool) any {
	var p struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.URI == "" {
		return errorResponse(id, -32602, "invalid params: uri is required")
	}
	if p.URI != resourceProjectMapURI && p.URI != resourceProjectHealthURI {
		return errorResponse(id, -32602, "unknown resource uri: "+p.URI)
	}
	s.mu.Lock()
	if s.subscribedResources == nil {
		s.subscribedResources = map[string]bool{}
	}
	if subscribe {
		s.subscribedResources[p.URI] = true
	} else {
		delete(s.subscribedResources, p.URI)
	}
	s.mu.Unlock()
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}}
}

// notifySubscribedResources emits notifications/resources/updated over stdio
// for every URI currently subscribed by the connected MCP client.
func (s *Server) notifySubscribedResources() {
	if s.transport != "stdio" || s.out == nil {
		return
	}
	s.mu.Lock()
	if s.closing || len(s.subscribedResources) == 0 {
		s.mu.Unlock()
		return
	}
	uris := make([]string, 0, len(s.subscribedResources))
	for uri, ok := range s.subscribedResources {
		if ok {
			uris = append(uris, uri)
		}
	}
	s.mu.Unlock()
	for _, uri := range uris {
		_ = s.write(map[string]any{
			"jsonrpc": "2.0",
			"method":  "notifications/resources/updated",
			"params":  map[string]any{"uri": uri},
		})
	}
}
