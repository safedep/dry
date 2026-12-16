// Package cloudtarget decides the tenant and the SafeDep API that a tool
// uses. The cloud config file wins over the login of the user, so that the
// policy and the events of one machine never split across two tenants.
//
// It is a package of its own because it joins package cloud, which holds the
// login, and package cloud/managed, which reads the files. The tests of
// cloud/managed import package cloud, so package cloud cannot import
// cloud/managed.
package cloudtarget

import (
	"errors"
	"fmt"
	"net"
	"net/url"

	"github.com/safedep/dry/cloud"
	"github.com/safedep/dry/cloud/internal/apiaddr"
	"github.com/safedep/dry/cloud/managed"
)

// Source says what decided a value of a Target. A tool names it in a
// message, so that the user learns why the tool uses that tenant or API.
type Source string

const (
	// SourceManagedFile is the shared managed file that IT installs.
	SourceManagedFile Source = "managed_file"

	// SourceUserCloudFile is the user cloud file that the SafeDep CLI writes.
	SourceUserCloudFile Source = "user_cloud_file"

	// SourceLogin is the credentials of the tool. cloud.Credentials.Source
	// says where the resolver found them.
	SourceLogin Source = "login"

	// SourceDefault is the default address. In managed mode it is always
	// api.safedep.io:443. In the other modes it is the address that
	// cloud.NewDataPlaneClient dials: SAFEDEP_CLOUD_DATA_ADDR, else
	// api.safedep.io:443.
	SourceDefault Source = "default"
)

// ErrTenantMismatch is the error of Resolve when the cloud config file names
// a tenant and the login is for another tenant.
var ErrTenantMismatch = errors.New("cloudtarget: the login is for another tenant than the cloud config file")

// TenantMismatchError names the file, the two tenants and the source of the
// login, so that a tool can tell the user what to change. It also holds the
// address that Resolve found, so that a tool that still runs knows the API.
// It wraps ErrTenantMismatch.
type TenantMismatchError struct {
	// File is the path of the cloud config file.
	File string
	// FileSource is SourceManagedFile or SourceUserCloudFile.
	FileSource Source
	// FileTenant is the tenant that the file names.
	FileTenant string
	// LoginTenant is the tenant of the login.
	LoginTenant string
	// LoginSource is where the resolver found the login.
	LoginSource cloud.CredentialSource
	// DataPlaneAddr and DataPlaneAddrSource are the address of the SafeDep
	// API, as Target holds it on success.
	DataPlaneAddr       string
	DataPlaneAddrSource Source
}

func (e *TenantMismatchError) Error() string {
	login := "The login"
	if e.LoginSource != cloud.CredentialSourceUnspecified {
		login += " from the " + e.LoginSource.String()
	}
	return fmt.Sprintf("cloudtarget: %s sets the tenant %s. %s is for the tenant %s. Log in to %s",
		e.File, e.FileTenant, login, e.LoginTenant, e.FileTenant)
}

// Unwrap returns ErrTenantMismatch.
func (e *TenantMismatchError) Unwrap() error { return ErrTenantMismatch }

// Target is the tenant and the SafeDep API that a tool must use.
type Target struct {
	Tenant       string
	TenantSource Source

	// DataPlaneAddr is the host:port of the SafeDep API. The tool passes it
	// to cloud.NewDataPlaneClientWithOptions with cloud.WithDataPlaneAddr.
	DataPlaneAddr       string
	DataPlaneAddrSource Source

	// File is the path of the cloud config file that decided a value. It is
	// empty when no file decided.
	File string
}

// Resolve returns the tenant and the SafeDep API that a tool must use with
// the login. snap is the config of the machine from managed.Load. The tool
// passes the snapshot that its cloud gate reads, so that both decisions see
// the same files.
//
// The cloud config file wins over the login:
//   - In managed mode, cloud.tenant of the shared managed file is the tenant,
//     and cloud.endpoint_url is the API. The address takes the host and the
//     port of the URL, with 443 as the default port, and drops the path.
//     With no cloud.endpoint_url the address is api.safedep.io:443. Managed
//     mode never reads SAFEDEP_CLOUD_DATA_ADDR, because a user can set that
//     variable and send the key and the events of the managed tenant to
//     another host.
//   - In user mode, cloud.tenant of the user cloud file is the tenant. The
//     user cloud file has no cloud.endpoint_url.
//   - A tenant that the file does not set, and every value in user,
//     unconfigured and invalid_config mode that no file sets, comes from the
//     login as before: the tenant of the credentials, and the address that
//     cloud.NewDataPlaneClient dials. In invalid_config mode the tool reports
//     Snapshot.Err itself.
//
// A file that names a tenant other than the tenant of the login is an error
// that is a *TenantMismatchError. The tool shows it. It sends no event of the
// tenant of the file with that login, because the policy and the events of
// one machine must not split across two tenants. A tool that still runs, as
// vet endpoint audit does, dials the DataPlaneAddr of the error. A
// cloud.endpoint_url that is not valid is an error also when the tenants
// differ.
func Resolve(snap managed.Snapshot, login *cloud.Credentials) (Target, error) {
	if login == nil {
		return Target{}, fmt.Errorf("%w: credentials are required", cloud.ErrMissingCredentials)
	}
	loginTenant, err := login.GetTenantDomain()
	if err != nil {
		return Target{}, err
	}

	addr, addrSource, err := DataPlaneAddr(snap)
	if err != nil {
		return Target{}, err
	}
	t := Target{
		Tenant:              loginTenant,
		TenantSource:        SourceLogin,
		DataPlaneAddr:       addr,
		DataPlaneAddrSource: addrSource,
	}
	if addrSource == SourceManagedFile {
		t.File = snap.Source
	}

	var fileSource Source
	switch snap.Mode {
	case managed.LoadedManaged:
		fileSource = SourceManagedFile
	case managed.LoadedUser:
		fileSource = SourceUserCloudFile
	default:
		return t, nil
	}

	if fileTenant := snap.Document.Cloud.Tenant; fileTenant != "" {
		if fileTenant != loginTenant {
			return Target{}, &TenantMismatchError{
				File:                snap.Source,
				FileSource:          fileSource,
				FileTenant:          fileTenant,
				LoginTenant:         loginTenant,
				LoginSource:         login.Source(),
				DataPlaneAddr:       t.DataPlaneAddr,
				DataPlaneAddrSource: t.DataPlaneAddrSource,
			}
		}
		t.TenantSource, t.File = fileSource, snap.Source
	}

	return t, nil
}

// DataPlaneAddr returns the address of the SafeDep API that snap decides,
// with its source, by the rules of Resolve. It needs no login. A tool calls it
// before it resolves the credentials, and passes the address to
// cloud.WithWorkloadExchangeAddr, so that the workload identity exchange goes
// to the same host as the data plane. Resolve returns the same address.
func DataPlaneAddr(snap managed.Snapshot) (string, Source, error) {
	if snap.Mode != managed.LoadedManaged {
		return apiaddr.DataPlane(), SourceDefault, nil
	}
	endpoint := snap.Document.Cloud.EndpointURL
	if endpoint == "" {
		return apiaddr.DataPlaneDefault, SourceDefault, nil
	}
	addr, err := hostPort(endpoint)
	if err != nil {
		return "", "", fmt.Errorf("cloudtarget: %s: cloud.endpoint_url %w", snap.Source, err)
	}
	return addr, SourceManagedFile, nil
}

// hostPort returns the host:port of an https URL. The error does not quote
// the URL, because a person can paste a secret into the file.
func hostPort(endpoint string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return "", errors.New("is not an https URL with a host")
	}
	port := u.Port()
	if port == "" {
		port = apiaddr.DefaultPort
	}
	return net.JoinHostPort(u.Hostname(), port), nil
}
