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
	const createNewProcessGroup = 0x00000200
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | createNewProcessGroup | createNoWindow}
}

// normalizePath uppercases the Windows drive letter to match filepath.Abs and
// os.TempDir, so `C:\repo` and `c:\repo` derive the exact same socket hash.
func normalizePath(p string) string {
	if len(p) >= 2 && p[1] == ':' && p[0] >= 'a' && p[0] <= 'z' {
		return string(p[0]-('a'-'A')) + p[1:]
	}
	return p
}
