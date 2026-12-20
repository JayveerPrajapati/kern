package code

import (
	"strings"
	"testing"
)

func TestSummarizeGoBlockAndReceivers(t *testing.T) {
	src := `package accel

var (
	sharedMu int
	shared   *Client
)

type Client struct{}

func (c *Client) IndexDelta() {}

func IndexDelta() {}
`
	sum := Summarize("accel.go", []byte(src), 100)
	rendered := sum.Render()
	if strings.Contains(rendered, "block var (") {
		t.Fatalf("unexpected malformed block symbol in render:\n%s", rendered)
	}
	if !strings.Contains(rendered, "func Client.IndexDelta") {
		t.Fatalf("expected receiver-prefixed method Client.IndexDelta in render:\n%s", rendered)
	}
	if !strings.Contains(rendered, "func IndexDelta") {
		t.Fatalf("expected package-level func IndexDelta in render:\n%s", rendered)
	}
}
