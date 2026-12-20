package mcp

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"testing"
)

// FuzzReadLineLimit exercises the MCP stdio line framing decoder against
// arbitrary byte streams and verifies the per-line cap is enforced cleanly.
func FuzzReadLineLimit(f *testing.F) {
	f.Add([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize"}` + "\n"))
	f.Add([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\r\n"))
	f.Add([]byte("\n\n\n"))
	f.Add([]byte("unterminated frame without newline"))
	f.Add(bytes.Repeat([]byte("A"), 2048))
	f.Add([]byte("\x00\xff\xfe\n{\"id\":3}\n"))

	const maxLine = 1024
	f.Fuzz(func(t *testing.T, data []byte) {
		rd := bufio.NewReader(bytes.NewReader(data))
		for {
			line, err := readLineLimit(rd, maxLine)
			if errors.Is(err, io.EOF) {
				return
			}
			if errors.Is(err, errLineTooLong) {
				continue
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(line) > maxLine {
				t.Fatalf("readLineLimit returned %d bytes > cap %d", len(line), maxLine)
			}
		}
	})
}
