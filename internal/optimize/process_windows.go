//go:build windows

package optimize

import (
	"os/exec"
	"strconv"
)

// Windows has no POSIX process groups. setProcessGroup is a no-op; on
// timeout/cancel we kill the full process tree via taskkill /T /F so
// grandchild processes do not hold stdout/stderr pipes open.
func setProcessGroup(cmd *exec.Cmd) {}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	_ = cmd.Process.Kill()
}
