package accel

import (
	"bufio"
	"encoding/json"
	"io"
	"testing"
)

func TestAccelPipeRoundTrip(t *testing.T) {
	reqR, reqW := io.Pipe()
	respR, respW := io.Pipe()

	go func() {
		defer respW.Close()
		scanner := bufio.NewScanner(reqR)
		for scanner.Scan() {
			var req Request
			if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
				continue
			}
			b, _ := json.Marshal(Response{
				ID:     req.ID,
				OK:     true,
				Result: json.RawMessage(`{"status":"ok","engine":"rust"}`),
			})
			_, _ = respW.Write(append(b, '\n'))
		}
	}()

	client := NewPipeClient(reqW, respR)
	defer client.Close()

	resp, err := client.Call(Request{Op: "ping"})
	if err != nil {
		t.Fatalf("Call(ping): %v", err)
	}
	if !resp.OK || len(resp.Result) == 0 {
		t.Fatalf("unexpected response: %+v", resp)
	}
}
