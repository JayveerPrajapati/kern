//go:build windows

package daemon

import (
	"net"
	"os/exec"
	"syscall"
)

// Supported reports whether this platform can host the daemon. Windows 10+
// supports AF_UNIX sockets natively via Go's net package.
func Supported() bool { return true }

func listenUnix(path string) (net.Listener, error) {
	return net.Listen("unix", path)
}

// detach starts the daemon without a console window and detached from the
// parent process group so it outlives the CLI invocation.
func detach(cmd *exec.Cmd) {
	const detachedProcess = 0x00000008
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | createNoWindow}
}
