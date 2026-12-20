//go:build windows

package llm

import (
	"os/exec"
	"strconv"
)

// Windows has no POSIX process groups. setProcessGroup is a no-op; on
// timeout/cancel we kill the entire process tree via taskkill /T /F so
// grandchild processes launched through .cmd/.bat shims do not outlive the
// parent or hold stdout/stderr pipes open.
func setProcessGroup(cmd *exec.Cmd) {}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	_ = cmd.Process.Kill()
}
