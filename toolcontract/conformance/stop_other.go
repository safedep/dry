//go:build !unix

package conformance

import "os/exec"

// stopGroupOnCancel stops only the process on this system. The wait delay
// of the command still ends the case.
func stopGroupOnCancel(*exec.Cmd) {}

func stopGroup(*exec.Cmd) error { return nil }
