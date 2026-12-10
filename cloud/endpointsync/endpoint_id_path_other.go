//go:build !windows

package endpointsync

import "runtime"

func managedEndpointIDFile() string {
	if runtime.GOOS == "darwin" {
		return "/Library/Application Support/safedep/endpoint-id"
	}
	return "/etc/safedep/endpoint-id"
}
