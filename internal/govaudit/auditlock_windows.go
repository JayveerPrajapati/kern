//go:build windows

package govaudit

import (
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// lockAuditFile acquires an advisory byte-range lock on the audit store's lock
// file via Windows LockFileEx, serializing persisted writes across processes.
// The kernel releases LockFileEx automatically when the holding process exits
// or crashes, so orphaned lock files never stall future calls.
func lockAuditFile(path string) (unlock func(), err error) {
	const (
		totalTimeout = 1 * time.Second
		retrySleep   = 25 * time.Millisecond
	)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	deadline := time.Now().Add(totalTimeout)
	for {
		var ol windows.Overlapped
		err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &ol)
		if err == nil {
			return func() {
				var uol windows.Overlapped
				_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &uol)
				_ = f.Close()
			}, nil
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("audit lock: timed out waiting for %s", path)
		}
		time.Sleep(retrySleep)
	}
}
