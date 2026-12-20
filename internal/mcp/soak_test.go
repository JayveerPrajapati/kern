package mcp

import (
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"
)

// TestMCPConcurrentSoakNoGoroutineLeak hammers a single MCP server with
// concurrent tools/list and kern_search calls and verifies there are no errors
// and no runaway goroutine leak after calls finish.
func TestMCPConcurrentSoakNoGoroutineLeak(t *testing.T) {
	root := fixtureRoot(t)
	s := e2eDefaultServer(t, root)

	// Warm up index and caches before snapshotting baseline goroutines.
	warm := e2eCall(t, s, 9100, "kern_search", map[string]any{
		"root":  root,
		"query": "NewServer",
		"limit": 5,
	})
	assertE2EContract(t, "soak/warmup", warm, e2eContract{
		Success:     true,
		MustContain: []string{"NewServer"},
	})

	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	base := runtime.NumGoroutine()

	const workers = 8
	const iters = 15
	errCh := make(chan error, workers*iters)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				id := 10000 + workerID*100 + i
				if i%2 == 0 {
					res := e2eCall(t, s, id, "kern_search", map[string]any{
						"root":  root,
						"query": "NewServer",
						"limit": 5,
					})
					if isErr, _ := res["isError"].(bool); isErr {
						errCh <- fmt.Errorf("worker %d iter %d kern_search error: %v", workerID, i, res)
					}
				} else {
					resp := doHTTP(t, s, "POST", "application/json",
						fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/list"}`, id), nil)
					if resp.Code != 200 {
						errCh <- fmt.Errorf("worker %d iter %d tools/list status %d", workerID, i, resp.Code)
					}
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Error(err)
	}

	// Give background goroutines a brief window to settle.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= base+8 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	after := runtime.NumGoroutine()
	if after > base+8 {
		t.Fatalf("possible goroutine leak after %d concurrent MCP calls: baseline=%d after=%d", workers*iters, base, after)
	}
}
