// Package managed decides how this machine links to SafeDep Cloud. The mode
// comes from files only. A shared managed file that IT installs makes a
// managed endpoint, when only a system account controls it. The user cloud
// file that the SafeDep CLI writes after sign-in makes user mode. With
// neither file the machine is unconfigured.
//
// Every SafeDep tool calls Detect, so that all tools on one machine agree on
// the mode.
package managed

import (
	"github.com/safedep/dry/cloud/internal/managedpath"
	"github.com/safedep/dry/cloud/internal/usercloud"
)

// Mode is how this machine links to SafeDep Cloud.
type Mode string

const (
	// ModeManaged is a machine with a managed source that only a system
	// account controls: the shared managed file or, on macOS, the managed
	// preferences profile of SafeDep.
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

// probe is a variable so that tests can replace the sources, the stat and
// the check.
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
//
// A test binary built with the tag safedep_testseam reads one source only:
// cloud.yml in the folder of SAFEDEP_TEST_MANAGED_DIR. A release build ignores
// the variable. See docs/cloud-managed.md.
func Sources() ([]string, error) {
	return managedpath.Sources()
}

// ErrUntrustedSource is the error of Detect for a managed source that is
// present but that an account other than the system account can change, or
// that the process cannot inspect. The error names the source and the fix.
// When the process cannot inspect the source, the error also wraps
// fs.ErrPermission, and the fix is read access.
//
// The machine is then neither managed nor in user mode. A caller must refuse
// a change of the user setup and show the error, so that the user or IT
// fixes the owner or the ACL of the source.
var ErrUntrustedSource = managedpath.ErrUntrustedSource

// Detect returns the mode of this machine.
//
// The first managed source that is present decides, and Detect then does
// not read the user cloud file. A source that only a system account controls
// makes ModeManaged (see systemtrust.RequireManagedFile). A source that
// another account can change, or that the process cannot inspect, is an
// error that wraps ErrUntrustedSource. On Windows any standard user can
// create %ProgramData%\safedep\cloud.yml, so the presence of the file alone
// does not make a managed endpoint.
//
// A source whose stat the OS refuses counts as present and gets the same
// check. A refused stat never makes user mode. When the check cannot
// inspect the source either, Detect returns an error that wraps
// ErrUntrustedSource and fs.ErrPermission. When the folder of the sources
// cannot be found, the machine counts as managed, and Source is
// %ProgramData%\safedep\cloud.yml.
//
// With no managed source, a user cloud file with cloud.tenant makes
// ModeUser. Otherwise the mode is ModeUnconfigured. A user cloud file that
// is not valid is an error that wraps cloud.ErrInvalidUserCloudFile and
// names the file. Detect returns no other error.
func Detect() (Status, error) {
	source, err := probe.Find()
	if err != nil {
		return Status{}, err
	}
	if source != "" {
		return Status{Mode: ModeManaged, Source: source}, nil
	}

	// usercloud is the reader of cloud.ReadUserCloudFile. Package cloud
	// imports the SafeDep API, and vet reads cloud.yml with this package
	// where it does not allow the API contract.
	path, err := usercloud.Path()
	if err != nil {
		return Status{Mode: ModeUnconfigured}, nil
	}
	f, _, err := usercloud.Load(path)
	if err != nil {
		return Status{}, err
	}
	if f.Tenant == "" {
		return Status{Mode: ModeUnconfigured}, nil
	}
	return Status{Mode: ModeUser, Source: path, Tenant: f.Tenant}, nil
}
