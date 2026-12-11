//go:build unix

package conformance

import (
	"os/exec"
	"syscall"
)

// stopGroupOnCancel runs the command in a process group of its own and
// stops the whole group at the deadline, so a child of the tool stops too.
func stopGroupOnCancel(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
