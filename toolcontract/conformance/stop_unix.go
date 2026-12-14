//go:build unix

package conformance

import (
	"errors"
	"os/exec"
	"syscall"
)

// stopGroupOnCancel runs the command in a process group of its own and
// stops the whole group at the deadline, so a child of the tool stops too.
func stopGroupOnCancel(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return stopGroup(cmd) }
}

// stopGroup stops the process group of the command. A group with no process
// left is no error.
func stopGroup(cmd *exec.Cmd) error {
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
