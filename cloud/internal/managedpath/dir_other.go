//go:build !windows

package managedpath

import "runtime"

func dir() (string, error) {
	if runtime.GOOS == "darwin" {
		return "/Library/Application Support/safedep", nil
	}
	return "/etc/safedep", nil
}
