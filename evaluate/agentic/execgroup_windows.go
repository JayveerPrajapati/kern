//go:build !unix

package main

import (
	"os/exec"
	"strconv"
)

// setGroupAttr is a no-op where POSIX process groups do not exist.
func setGroupAttr(*exec.Cmd) {}

// killGroup terminates the full process tree on Windows via taskkill /T /F
// before falling back to Kill on the direct child.
func killGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	_ = cmd.Process.Kill()
}
