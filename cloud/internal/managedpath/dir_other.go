//go:build !windows

package managedpath

import "runtime"

func dir() string {
	if runtime.GOOS == "darwin" {
		return "/Library/Application Support/safedep"
	}
	return "/etc/safedep"
}
