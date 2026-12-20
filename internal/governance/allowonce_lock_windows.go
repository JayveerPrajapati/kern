//go:build windows

package governance

import (
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// lockAllowOnceRegistry acquires the cross-process advisory lock that
// serializes the allow-once registry's read→mark→rename window using Windows
// LockFileEx on the `.lock` sidecar. Unlike O_EXCL lock files, LockFileEx is
// released automatically by the kernel when the holding process exits or
// crashes, so a crashed holder can never wedge the registry. Acquisition is
// bounded by totalTimeout and fails closed.
func lockAllowOnceRegistry(path string) (func(), error) {
	const (
		totalTimeout = 10 * time.Second
		retrySleep   = 50 * time.Millisecond
	)
	lockPath := path + ".lock"
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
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
			return nil, fmt.Errorf("allow-once registry lock %s: timed out waiting for %s", lockPath, lockPath)
		}
		time.Sleep(retrySleep)
	}
}
