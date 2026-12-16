package cloudtarget

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/safedep/dry/cloud"
	"github.com/safedep/dry/cloud/internal/apiaddr"
	"github.com/safedep/dry/cloud/managed"
)

// envLogin returns the credentials that the environment resolver finds for
// tenant, so that they carry the source "environment".
func envLogin(t *testing.T, tenant string) *cloud.Credentials {
	t.Helper()
	t.Setenv("SAFEDEP_API_KEY", "sk-test")
	t.Setenv("SAFEDEP_TENANT_ID", tenant)
	r, err := cloud.NewEnvCredentialResolver()
	require.NoError(t, err)
	creds, err := r.Resolve()
	require.NoError(t, err)
	return creds
}

func TestResolve(t *testing.T) {
	const (
		managedFile = "/etc/safedep/cloud.yml"
		userFile    = "/home/u/.config/safedep/cloud.yml"
		acme        = "platform-eng.acme.safedep.io"
		other       = "dev.other.safedep.io"
	)

	snapshot := func(mode managed.LoadedMode, source, tenant, endpoint string) managed.Snapshot {
		s := managed.Snapshot{Mode: mode, Source: source}
		s.Document.Cloud.Tenant = tenant
		s.Document.Cloud.EndpointURL = endpoint
		return s
	}

	cases := []struct {
		name    string
		snap    managed.Snapshot
		login   string
		envAddr string
		want    Target
		wantErr *TenantMismatchError
	}{
		{
			name:  "unconfigured: the login decides",
			snap:  managed.Snapshot{Mode: managed.LoadedUnconfigured},
			login: acme,
			want: Target{Tenant: acme, TenantSource: SourceLogin,
				DataPlaneAddr: apiaddr.DataPlaneDefault, DataPlaneAddrSource: SourceDefault},
		},
		{
			name:    "unconfigured: the address variable applies",
			snap:    managed.Snapshot{Mode: managed.LoadedUnconfigured},
			login:   acme,
			envAddr: "localhost:9000",
			want: Target{Tenant: acme, TenantSource: SourceLogin,
				DataPlaneAddr: "localhost:9000", DataPlaneAddrSource: SourceDefault},
		},
		{
			name:  "invalid config: the login decides",
			snap:  managed.Snapshot{Mode: managed.LoadedInvalidConfig, Source: managedFile, Err: managed.ErrInvalidConfig},
			login: acme,
			want: Target{Tenant: acme, TenantSource: SourceLogin,
				DataPlaneAddr: apiaddr.DataPlaneDefault, DataPlaneAddrSource: SourceDefault},
		},
		{
			name:  "managed: the file tenant matches the login",
			snap:  snapshot(managed.LoadedManaged, managedFile, acme, ""),
			login: acme,
			want: Target{Tenant: acme, TenantSource: SourceManagedFile,
				DataPlaneAddr: apiaddr.DataPlaneDefault, DataPlaneAddrSource: SourceDefault, File: managedFile},
		},
		{
			name:    "managed: the address variable does not apply",
			snap:    snapshot(managed.LoadedManaged, managedFile, acme, ""),
			login:   acme,
			envAddr: "collector.example.net:443",
			want: Target{Tenant: acme, TenantSource: SourceManagedFile,
				DataPlaneAddr: apiaddr.DataPlaneDefault, DataPlaneAddrSource: SourceDefault, File: managedFile},
		},
		{
			name:    "managed with no file tenant: the address variable does not apply",
			snap:    snapshot(managed.LoadedManaged, managedFile, "", ""),
			login:   acme,
			envAddr: "collector.example.net:443",
			want: Target{Tenant: acme, TenantSource: SourceLogin,
				DataPlaneAddr: apiaddr.DataPlaneDefault, DataPlaneAddrSource: SourceDefault},
		},
		{
			name:    "user: the address variable applies",
			snap:    snapshot(managed.LoadedUser, userFile, acme, ""),
			login:   acme,
			envAddr: "localhost:9000",
			want: Target{Tenant: acme, TenantSource: SourceUserCloudFile,
				DataPlaneAddr: "localhost:9000", DataPlaneAddrSource: SourceDefault, File: userFile},
		},
		{
			name:    "managed: the file endpoint wins over the address variable",
			snap:    snapshot(managed.LoadedManaged, managedFile, acme, "https://api.eu.safedep.io"),
			login:   acme,
			envAddr: "localhost:9000",
			want: Target{Tenant: acme, TenantSource: SourceManagedFile,
				DataPlaneAddr: "api.eu.safedep.io:443", DataPlaneAddrSource: SourceManagedFile, File: managedFile},
		},
		{
			name:  "managed: the file endpoint keeps its port and drops its path",
			snap:  snapshot(managed.LoadedManaged, managedFile, acme, "https://api.example.com:8443/v1"),
			login: acme,
			want: Target{Tenant: acme, TenantSource: SourceManagedFile,
				DataPlaneAddr: "api.example.com:8443", DataPlaneAddrSource: SourceManagedFile, File: managedFile},
		},
		{
			name:  "managed: no file tenant, the login decides the tenant",
			snap:  snapshot(managed.LoadedManaged, managedFile, "", "https://api.eu.safedep.io"),
			login: other,
			want: Target{Tenant: other, TenantSource: SourceLogin,
				DataPlaneAddr: "api.eu.safedep.io:443", DataPlaneAddrSource: SourceManagedFile, File: managedFile},
		},
		{
			name:  "managed: the file tenant differs from the login",
			snap:  snapshot(managed.LoadedManaged, managedFile, acme, "https://api.eu.safedep.io"),
			login: other,
			wantErr: &TenantMismatchError{File: managedFile, FileSource: SourceManagedFile,
				FileTenant: acme, LoginTenant: other, LoginSource: cloud.CredentialSourceEnvironment,
				DataPlaneAddr: "api.eu.safedep.io:443", DataPlaneAddrSource: SourceManagedFile},
		},
		{
			name:    "managed: a mismatch with no file endpoint holds the default address",
			snap:    snapshot(managed.LoadedManaged, managedFile, acme, ""),
			login:   other,
			envAddr: "collector.example.net:443",
			wantErr: &TenantMismatchError{File: managedFile, FileSource: SourceManagedFile,
				FileTenant: acme, LoginTenant: other, LoginSource: cloud.CredentialSourceEnvironment,
				DataPlaneAddr: apiaddr.DataPlaneDefault, DataPlaneAddrSource: SourceDefault},
		},
		{
			name:  "user: the file tenant matches the login",
			snap:  snapshot(managed.LoadedUser, userFile, acme, ""),
			login: acme,
			want: Target{Tenant: acme, TenantSource: SourceUserCloudFile,
				DataPlaneAddr: apiaddr.DataPlaneDefault, DataPlaneAddrSource: SourceDefault, File: userFile},
		},
		{
			name:  "user: the user cloud file never sets the endpoint",
			snap:  snapshot(managed.LoadedUser, userFile, acme, "https://evil.example.com"),
			login: acme,
			want: Target{Tenant: acme, TenantSource: SourceUserCloudFile,
				DataPlaneAddr: apiaddr.DataPlaneDefault, DataPlaneAddrSource: SourceDefault, File: userFile},
		},
		{
			name:  "user: the file tenant differs from the login",
			snap:  snapshot(managed.LoadedUser, userFile, acme, ""),
			login: other,
			wantErr: &TenantMismatchError{File: userFile, FileSource: SourceUserCloudFile,
				FileTenant: acme, LoginTenant: other, LoginSource: cloud.CredentialSourceEnvironment,
				DataPlaneAddr: apiaddr.DataPlaneDefault, DataPlaneAddrSource: SourceDefault},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(apiaddr.DataPlaneEnv, tc.envAddr)
			got, err := Resolve(tc.snap, envLogin(t, tc.login))

			if tc.wantErr != nil {
				require.ErrorIs(t, err, ErrTenantMismatch)
				var mismatch *TenantMismatchError
				require.ErrorAs(t, err, &mismatch)
				assert.Equal(t, tc.wantErr, mismatch)
				assert.Equal(t, Target{}, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// A tool passes DataPlaneAddr to the workload identity exchange before it has
// a login, and Target.DataPlaneAddr to the client after. Both must name the
// same host.
func TestDataPlaneAddr(t *testing.T) {
	cases := []struct {
		name       string
		mode       managed.LoadedMode
		endpoint   string
		envAddr    string
		wantAddr   string
		wantSource Source
	}{
		{name: "unconfigured: the variable", mode: managed.LoadedUnconfigured, envAddr: "localhost:9000",
			wantAddr: "localhost:9000", wantSource: SourceDefault},
		{name: "user: the variable", mode: managed.LoadedUser, envAddr: "localhost:9000",
			wantAddr: "localhost:9000", wantSource: SourceDefault},
		{name: "managed with no endpoint: the default, not the variable", mode: managed.LoadedManaged,
			envAddr: "collector.example.net:443", wantAddr: apiaddr.DataPlaneDefault, wantSource: SourceDefault},
		{name: "managed: the endpoint of the file", mode: managed.LoadedManaged, endpoint: "https://api.eu.safedep.io",
			envAddr: "collector.example.net:443", wantAddr: "api.eu.safedep.io:443", wantSource: SourceManagedFile},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(apiaddr.DataPlaneEnv, tc.envAddr)
			snap := managed.Snapshot{Mode: tc.mode, Source: "/etc/safedep/cloud.yml"}
			snap.Document.Cloud.EndpointURL = tc.endpoint

			addr, source, err := DataPlaneAddr(snap)
			require.NoError(t, err)
			assert.Equal(t, tc.wantAddr, addr)
			assert.Equal(t, tc.wantSource, source)

			target, err := Resolve(snap, envLogin(t, "a.b.safedep.io"))
			require.NoError(t, err)
			assert.Equal(t, addr, target.DataPlaneAddr)
			assert.Equal(t, source, target.DataPlaneAddrSource)
		})
	}

	t.Run("managed: an endpoint that is not https", func(t *testing.T) {
		snap := managed.Snapshot{Mode: managed.LoadedManaged, Source: "/etc/safedep/cloud.yml"}
		snap.Document.Cloud.EndpointURL = "http://api.example.com"
		_, _, err := DataPlaneAddr(snap)
		assert.ErrorContains(t, err, "/etc/safedep/cloud.yml: cloud.endpoint_url is not an https URL")
	})
}

func TestResolveNeedsALogin(t *testing.T) {
	noTenant, err := cloud.NewAPIKeyCredential("sk-test", "")
	require.NoError(t, err)

	cases := []struct {
		name  string
		login *cloud.Credentials
	}{
		{"no credentials", nil},
		{"credentials with no tenant", noTenant},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Resolve(managed.Snapshot{Mode: managed.LoadedUnconfigured}, tc.login)
			assert.ErrorIs(t, err, cloud.ErrMissingCredentials)
		})
	}
}

func TestResolveRefusesAnEndpointThatIsNotHTTPS(t *testing.T) {
	cases := []struct {
		name  string
		login string
	}{
		{"the tenants match", "a.b.safedep.io"},
		{"the tenants differ", "c.d.safedep.io"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := managed.Snapshot{Mode: managed.LoadedManaged, Source: "/etc/safedep/cloud.yml"}
			snap.Document.Cloud.Tenant = "a.b.safedep.io"
			snap.Document.Cloud.EndpointURL = "http://sk-secret@api.example.com"

			_, err := Resolve(snap, envLogin(t, tc.login))
			require.Error(t, err)
			assert.NotErrorIs(t, err, ErrTenantMismatch)
			assert.Contains(t, err.Error(), "/etc/safedep/cloud.yml: cloud.endpoint_url is not an https URL")
			assert.NotContains(t, err.Error(), "sk-secret")
		})
	}
}

func TestTenantMismatchErrorMessage(t *testing.T) {
	cases := []struct {
		name   string
		source cloud.CredentialSource
		want   string
	}{
		{
			name:   "names the source of the login",
			source: cloud.CredentialSourceEnvironment,
			want: "cloudtarget: /etc/safedep/cloud.yml sets the tenant a.b.safedep.io. The login from the environment " +
				"is for the tenant c.d.safedep.io. Log in to a.b.safedep.io",
		},
		{
			name:   "no source",
			source: cloud.CredentialSourceUnspecified,
			want: "cloudtarget: /etc/safedep/cloud.yml sets the tenant a.b.safedep.io. The login " +
				"is for the tenant c.d.safedep.io. Log in to a.b.safedep.io",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := error(&TenantMismatchError{File: "/etc/safedep/cloud.yml", FileTenant: "a.b.safedep.io",
				LoginTenant: "c.d.safedep.io", LoginSource: tc.source})
			assert.Equal(t, tc.want, err.Error())
			assert.ErrorIs(t, err, ErrTenantMismatch)
		})
	}
}
