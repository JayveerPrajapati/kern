package mcp

import (
	"context"
	"fmt"
	"time"
)

const elicitationTimeout = 60 * time.Second

// ElicitationCapable reports whether the connected MCP host announced
// capabilities.elicitation during initialize over stdio.
func (s *Server) ElicitationCapable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clientElicitationCapable && s.transport == "stdio"
}

// RequestElicitation sends an MCP elicitation/create request to the connected
// stdio host and returns ("accept"|"decline"|"cancel", content, error).
func (s *Server) RequestElicitation(ctx context.Context, message string, schema map[string]any) (string, map[string]any, error) {
	if !s.ElicitationCapable() {
		return "", nil, fmt.Errorf("mcp: client does not support elicitation")
	}
	res, err := s.sendClientRequest(ctx, "elicitation/create", map[string]any{
		"message":         message,
		"requestedSchema": schema,
	}, elicitationTimeout)
	if err != nil {
		return "", nil, err
	}
	action, _ := res["action"].(string)
	content, _ := res["content"].(map[string]any)
	return action, content, nil
}

// RequestApprovalElicitation asks the connected host for interactive approval
// of a gated command or tool action using an MCP boolean form schema.
func (s *Server) RequestApprovalElicitation(ctx context.Context, toolName, command string) (bool, error) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"approve": map[string]any{
				"type":        "boolean",
				"title":       "Approve execution",
				"description": fmt.Sprintf("Allow %s to execute: %s", toolName, command),
				"default":     false,
			},
		},
		"required": []string{"approve"},
	}
	action, content, err := s.RequestElicitation(ctx, fmt.Sprintf("Approval required for %s: %s", toolName, command), schema)
	if err != nil {
		return false, err
	}
	if action != "accept" || content == nil {
		return false, nil
	}
	approved, _ := content["approve"].(bool)
	return approved, nil
}
