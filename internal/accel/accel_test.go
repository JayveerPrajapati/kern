package accel

import (
	"bufio"
	"context"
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

func TestAccelPingAndVerifyVersion(t *testing.T) {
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
				Result: json.RawMessage(`{"status":"ok","engine":"rust","version":"0.10.0"}`),
			})
			_, _ = respW.Write(append(b, '\n'))
		}
	}()

	client := NewPipeClient(reqW, respR)
	defer client.Close()

	ping, err := client.Ping(context.Background())
	if err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if ping.Version != "0.10.0" {
		t.Fatalf("Ping.Version = %q, want 0.10.0", ping.Version)
	}
	if err := VerifyVersion("v0.10.0", ping.Version); err != nil {
		t.Fatalf("VerifyVersion matching failed: %v", err)
	}
	if err := VerifyVersion("v0.10.0+047105f", "0.10.0"); err != nil {
		t.Fatalf("VerifyVersion build metadata should be ignored: %v", err)
	}
	if err := VerifyVersion("v0.10.0+047105f", "0.9.15"); err == nil {
		t.Fatal("VerifyVersion build metadata mismatch expected error, got nil")
	}
	if err := VerifyVersion("dev", ""); err != nil {
		t.Fatalf("VerifyVersion dev should skip strict parity: %v", err)
	}
	if err := VerifyVersion("v0.10.0", "0.9.15"); err == nil {
		t.Fatal("VerifyVersion mismatch expected error, got nil")
	}
	if err := VerifyVersion("v0.10.0", ""); err == nil {
		t.Fatal("VerifyVersion empty actual expected error, got nil")
	}
}

func TestAccelRequireEnabled(t *testing.T) {
	t.Setenv("KERN_ACCEL", "0")
	if err := RequireEnabled(); err != nil {
		t.Fatalf("RequireEnabled with KERN_ACCEL=0 should pass: %v", err)
	}
	t.Setenv("KERN_ACCEL", "")
	t.Setenv("KERN_ACCEL_DISABLE", "")
	t.Setenv("PATH", t.TempDir())
	if err := RequireEnabled(); err == nil {
		t.Fatal("RequireEnabled with missing binary should fail")
	}
}
