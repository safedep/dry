// Package managed decides how this machine links to SafeDep Cloud. The mode
// comes from files only. A shared managed file that IT installs makes a
// managed endpoint. The user cloud file that the SafeDep CLI writes after
// sign-in makes user mode. With neither file the machine is unconfigured.
//
// Every SafeDep tool calls Detect, so that all tools on one machine agree on
// the mode.
package managed

import (
	"github.com/safedep/dry/cloud"
	"github.com/safedep/dry/cloud/internal/managedpath"
)

// Mode is how this machine links to SafeDep Cloud.
type Mode string

const (
	// ModeManaged is a machine with a managed source: the shared managed
	// file or, on macOS, the managed preferences profile of SafeDep.
	ModeManaged Mode = "managed"
	// ModeUser is a machine with no managed source and a user cloud file
	// that names a tenant.
	ModeUser Mode = "user"
	// ModeUnconfigured is a machine with no managed source and no tenant in
	// a user cloud file.
	ModeUnconfigured Mode = "unconfigured"
)

// Status is the mode of this machine and the file that decides it.
type Status struct {
	Mode Mode `json:"mode"`
	// Source is the path of the file that decides the mode. It is empty in
	// unconfigured mode.
	Source string `json:"source,omitempty"`
	// Tenant is cloud.tenant of the user cloud file in user mode. It is
	// empty in the other modes.
	Tenant string `json:"tenant,omitempty"`
}

// probe is a variable so that tests can replace the sources and the stat.
var probe = managedpath.DefaultProbe()

// Sources returns the managed sources of this OS, in the order that Detect
// checks them:
//   - Linux: /etc/safedep/cloud.yml
//   - macOS: /Library/Managed Preferences/io.safedep.cloud.plist, then
//     /Library/Application Support/safedep/cloud.yml, then
//     /etc/safedep/cloud.yml
//   - Windows: %ProgramData%\safedep\cloud.yml, with the folder from the
//     shell and not from the variable
//
// On macOS only the device-scope profile counts. A per-user folder under
// Managed Preferences is not a managed source.
//
// It returns an error when the folder of the sources cannot be found. Only
// Windows can fail, when the shell gives no ProgramData folder.
func Sources() ([]string, error) {
	return managedpath.Sources()
}

// Detect returns the mode of this machine.
//
// The first managed source that is present makes ModeManaged, and Detect
// then does not read the user cloud file. A source that the process cannot
// check counts as present, so that a refused check does not let a user
// setting win on a managed endpoint. When the folder of the sources cannot
// be found, the machine also counts as managed, and Source is
// %ProgramData%\safedep\cloud.yml.
//
// With no managed source, a user cloud file with cloud.tenant makes
// ModeUser. Otherwise the mode is ModeUnconfigured. A user cloud file that
// is not valid is an error that wraps cloud.ErrInvalidUserCloudFile and
// names the file. Detect returns no other error.
func Detect() (Status, error) {
	if source, ok := probe.Find(); ok {
		return Status{Mode: ModeManaged, Source: source}, nil
	}

	f, err := cloud.ReadUserCloudFile()
	if err != nil {
		return Status{}, err
	}
	if f.Tenant == "" {
		return Status{Mode: ModeUnconfigured}, nil
	}
	return Status{Mode: ModeUser, Source: f.Path, Tenant: f.Tenant}, nil
}
