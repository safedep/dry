package managed

import (
	"os"

	"github.com/safedep/dry/systemtrust"
)

// executable and requireSystemBinary are variables so that tests can place
// the binary of the tool.
var (
	executable          = os.Executable
	requireSystemBinary = systemtrust.RequireSystemBinary
)

// Quiet reports whether a tool must turn off its own update check and its
// update notice. It is true when a managed source is present, also one that
// fails the owner check, or when only a system account can replace the binary
// of the tool, as systemtrust.RequireSystemBinary checks it. In both cases IT
// or the package manager of the system owns the update, and a notice such as
// "run brew upgrade" sends the user to a fix that they must not make.
//
// It reads no file content and makes no network call, so a status command
// can call it.
func Quiet() bool {
	if source, _ := probe.Find(); source != "" {
		return true
	}
	exe, err := executable()
	if err != nil {
		return false
	}
	return requireSystemBinary(exe) == nil
}
