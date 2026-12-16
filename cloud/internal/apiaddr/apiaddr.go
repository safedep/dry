// Package apiaddr holds the address of the SafeDep API that the data plane
// clients dial when no cloud config file names one. Package cloud dials it,
// and package cloudtarget reports it.
package apiaddr

import "os"

const (
	// DataPlaneEnv names the variable that replaces the default address,
	// for example for local development.
	DataPlaneEnv = "SAFEDEP_CLOUD_DATA_ADDR"

	// DataPlaneDefault is the address of the public SafeDep API.
	DataPlaneDefault = "api.safedep.io:443"

	// DefaultPort is the port of an address or a URL that names no port.
	DefaultPort = "443"
)

// DataPlane returns DataPlaneEnv when it is set, else DataPlaneDefault.
func DataPlane() string {
	if v := os.Getenv(DataPlaneEnv); v != "" {
		return v
	}
	return DataPlaneDefault
}
