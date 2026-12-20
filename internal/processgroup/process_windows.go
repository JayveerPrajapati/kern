//go:build windows

// Package processgroup provides a cross-platform way to run a command in its
// own process group so the whole group can be killed together on timeout.
package processgroup

import (
	"os/exec"
	"strconv"
)

// Set is a no-op on Windows: there is no POSIX process group. Kill terminates
// the full process tree via taskkill /T /F.
func Set(cmd *exec.Cmd) {}

// Kill terminates the process and any child processes it spawned so grandchild
// processes do not outlive the parent or hold stdout/stderr pipes open.
func Kill(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	_ = cmd.Process.Kill()
}
