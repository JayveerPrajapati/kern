package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"
)

func TestMCPElicitationApprovalFlow(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	srv := NewServer(c2sR, s2cW)
	done := make(chan error, 1)
	go func() { done <- srv.Serve() }()
	defer func() {
		_ = c2sW.Close()
		_ = s2cR.Close()
		srv.Close()
		<-done
	}()

	reader := bufio.NewReader(s2cR)
	writeFrame := func(msg any) {
		b, _ := json.Marshal(msg)
		_, _ = c2sW.Write(append(b, '\n'))
	}
	readFrame := func() map[string]any {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			t.Fatalf("readFrame: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return m
	}

	writeFrame(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{"elicitation": map[string]any{}},
		},
	})
	_ = readFrame()

	if !srv.ElicitationCapable() {
		t.Fatal("expected ElicitationCapable() to be true")
	}

	type result struct {
		ok  bool
		err error
	}
	ch := make(chan result, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		ok, err := srv.RequestApprovalElicitation(ctx, "kern_exec", "go test ./...")
		ch <- result{ok: ok, err: err}
	}()

	req := readFrame()
	if req["method"] != "elicitation/create" {
		t.Fatalf("expected elicitation/create, got %v", req)
	}
	writeFrame(map[string]any{
		"jsonrpc": "2.0",
		"id":      req["id"],
		"result": map[string]any{
			"action":  "accept",
			"content": map[string]any{"approve": true},
		},
	})
	res := <-ch
	if res.err != nil || !res.ok {
		t.Fatalf("RequestApprovalElicitation = (%v, %v), want (true, nil)", res.ok, res.err)
	}
}
