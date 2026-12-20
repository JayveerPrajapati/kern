//go:build windows

package flock

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// Lock acquires an exclusive advisory byte-range lock on path using Windows
// LockFileEx, blocking until the lock is granted.
func Lock(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	var ol windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &ol); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// TryLock is Lock without blocking (LOCKFILE_FAIL_IMMEDIATELY).
func TryLock(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	var ol windows.Overlapped
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	if err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &ol); err != nil {
		_ = f.Close()
		return nil, ErrLocked
	}
	return f, nil
}

// Release unlocks and closes the lock file.
func Release(f *os.File) error {
	if f == nil {
		return nil
	}
	var ol windows.Overlapped
	uerr := windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)
	cerr := f.Close()
	if uerr != nil {
		return uerr
	}
	return cerr
}
