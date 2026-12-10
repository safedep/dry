package endpointsync

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode"

	"github.com/safedep/dry/environment"
	"github.com/safedep/dry/systemtrust"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fixedHost struct {
	kind environment.HostKind
	id   string
}

func (h fixedHost) Kind() environment.HostKind { return h.kind }
func (h fixedHost) EndpointID() string         { return h.id }

type fixedHostDetector struct{ host environment.Host }

func (d fixedHostDetector) DetectHost() (environment.Host, bool) { return d.host, true }

var (
	ciHost         = fixedHost{kind: environment.HostKindCI, id: "gh:safedep/pmg"}
	kubernetesHost = fixedHost{kind: environment.HostKindKubernetes, id: "k8s:prod-eu/payments/checkout"}
	selfHostedCI   = fixedHost{kind: environment.HostKindCI}
)

// Every SafeDep tool on one endpoint must send the same id, or SafeDep Cloud
// shows one machine as many endpoints. One variable names the endpoint for
// every tool, and a tool's own id still wins for that tool.
func TestResolveEndpointID(t *testing.T) {
	cases := []struct {
		name     string
		toolID   string
		variable string
		hosts    []environment.Host
		want     ResolvedEndpointID
	}{
		{
			name:     "the tool id wins over every other source",
			toolID:   "team/service",
			variable: "runner-7",
			hosts:    []environment.Host{ciHost, kubernetesHost},
			want:     ResolvedEndpointID{ID: "team/service", Source: EndpointIDSourceTool},
		},
		{
			name:   "the tool id is used as given",
			toolID: "CICD GHA PMG",
			want:   ResolvedEndpointID{ID: "CICD GHA PMG", Source: EndpointIDSourceTool},
		},
		{
			name:     "SAFEDEP_ENDPOINT_ID wins over every host",
			variable: "runner-7",
			hosts:    []environment.Host{ciHost, kubernetesHost},
			want:     ResolvedEndpointID{ID: "runner-7", Source: EndpointIDSourceVariable},
		},
		{
			name:  "the first host names the endpoint",
			hosts: []environment.Host{ciHost, kubernetesHost},
			want:  ResolvedEndpointID{ID: "gh:safedep/pmg", Source: EndpointIDSourceCI},
		},
		{
			name:  "a host with no id lets the next host apply",
			hosts: []environment.Host{selfHostedCI, kubernetesHost},
			want:  ResolvedEndpointID{ID: "k8s:prod-eu/payments/checkout", Source: EndpointIDSourceKubernetes},
		},
		{
			name:  "the host of a tool names its own source",
			hosts: []environment.Host{fixedHost{kind: "vdi", id: "vdi:pool-7"}},
			want:  ResolvedEndpointID{ID: "vdi:pool-7", Source: "vdi"},
		},
		{
			name: "no host is the machine id",
			want: ResolvedEndpointID{Source: EndpointIDSourceMachine},
		},
		{
			name:  "hosts with no id give the machine id",
			hosts: []environment.Host{selfHostedCI, fixedHost{kind: environment.HostKindKubernetes}},
			want:  ResolvedEndpointID{Source: EndpointIDSourceMachine},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EndpointIDEnvVar, tc.variable)
			var env *environment.Environment
			if tc.hosts != nil {
				env = environment.New(tc.hosts...)
			}

			got, err := ResolveEndpointID(tc.toolID, env)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// Under an admin lockdown, the user sets SAFEDEP_ENDPOINT_ID and the admin
// sets the config of the tool. A user value must not move the endpoint, and
// an invalid user value must not stop the check-in.
func TestResolveEndpointIDWithoutTheVariable(t *testing.T) {
	cases := []struct {
		name     string
		toolID   string
		variable string
		hosts    []environment.Host
		want     ResolvedEndpointID
	}{
		{
			name:     "the first host names the endpoint",
			variable: "runner-7",
			hosts:    []environment.Host{ciHost, kubernetesHost},
			want:     ResolvedEndpointID{ID: "gh:safedep/pmg", Source: EndpointIDSourceCI},
		},
		{
			name:     "with no host id the machine id applies",
			variable: "runner-7",
			hosts:    []environment.Host{selfHostedCI},
			want:     ResolvedEndpointID{Source: EndpointIDSourceMachine},
		},
		{
			name:     "an invalid variable is no error",
			variable: "runner 7",
			want:     ResolvedEndpointID{Source: EndpointIDSourceMachine},
		},
		{
			name:     "the tool id still wins",
			toolID:   "team/service",
			variable: "runner-7",
			hosts:    []environment.Host{ciHost},
			want:     ResolvedEndpointID{ID: "team/service", Source: EndpointIDSourceTool},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EndpointIDEnvVar, tc.variable)
			var env *environment.Environment
			if tc.hosts != nil {
				env = environment.New(tc.hosts...)
			}

			got, err := ResolveEndpointID(tc.toolID, env, WithoutEndpointIDVariable())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// A bad SAFEDEP_ENDPOINT_ID usually comes from a script error. A fall back to
// the machine id would merge a pool of machines with a cloned machine id
// into one endpoint, so the resolver fails and names the variable.
func TestResolveEndpointIDRejectsAnInvalidVariable(t *testing.T) {
	for _, value := range []string{"runner 7", "runner-7\n", " runner-7", "runner\t7", "runner\x1b7"} {
		t.Run(strings.ToValidUTF8(value, "?"), func(t *testing.T) {
			t.Setenv(EndpointIDEnvVar, value)

			got, err := ResolveEndpointID("", environment.New(ciHost))
			require.ErrorIs(t, err, ErrInvalidEndpointID)
			assert.ErrorContains(t, err, EndpointIDEnvVar)
			assert.Equal(t, ResolvedEndpointID{}, got)
		})
	}

	// A CI file that maps a CI variable with no value sets the variable to
	// empty. That must not stop the check-in of every tool.
	t.Run("an empty variable is the same as an unset one", func(t *testing.T) {
		t.Setenv(EndpointIDEnvVar, "")

		got, err := ResolveEndpointID("", environment.New(ciHost))
		require.NoError(t, err)
		assert.Equal(t, ResolvedEndpointID{ID: "gh:safedep/pmg", Source: EndpointIDSourceCI}, got)
	})

	// KUBE_CLUSTER_NAME is free text from the operator. SafeDep Cloud
	// rejects an id that is too long, so each sync would fail later with no
	// name of the cause. The next host or the machine id must not apply.
	t.Run("an invalid host id is an error", func(t *testing.T) {
		for name, id := range map[string]string{
			"too long":      "k8s:" + strings.Repeat("c", 200) + "/payments/checkout",
			"holds a space": "k8s:prod eu/payments/checkout",
		} {
			t.Run(name, func(t *testing.T) {
				t.Setenv(EndpointIDEnvVar, "")
				bad := fixedHost{kind: environment.HostKindKubernetes, id: id}

				got, err := ResolveEndpointID("", environment.New(bad, ciHost))
				require.ErrorIs(t, err, ErrInvalidEndpointID)
				assert.ErrorContains(t, err, "kubernetes endpoint id")
				assert.ErrorContains(t, err, EndpointIDEnvVar)
				assert.Equal(t, ResolvedEndpointID{}, got)
			})
		}
	})

	t.Run("a tool id hides an invalid variable", func(t *testing.T) {
		t.Setenv(EndpointIDEnvVar, "runner 7")

		got, err := ResolveEndpointID("pmg-runner", nil)
		require.NoError(t, err)
		assert.Equal(t, ResolvedEndpointID{ID: "pmg-runner", Source: EndpointIDSourceTool}, got)
	})
}

// The daemon of a managed endpoint is the only sender there. A user must not
// move the endpoint with a variable or a tool id, and a pool with a cloned
// machine id must not merge into one endpoint when the file is bad.
func TestResolveManagedEndpointID(t *testing.T) {
	cases := []struct {
		name    string
		setup   func(t *testing.T, path string)
		want    ResolvedEndpointID
		wantErr error
	}{
		{
			name:  "no file is the machine id",
			setup: func(*testing.T, string) {},
			want:  ResolvedEndpointID{Source: EndpointIDSourceMachine},
		},
		{
			name:  "the file names the endpoint, trimmed",
			setup: func(t *testing.T, path string) { writeFile(t, path, " vdi-7-a\r\n") },
			want:  ResolvedEndpointID{ID: "vdi-7-a", Source: EndpointIDSourceFile},
		},
		{
			name:  "a leading byte order mark is removed",
			setup: func(t *testing.T, path string) { writeFile(t, path, "\ufeffvdi-17\r\n") },
			want:  ResolvedEndpointID{ID: "vdi-17", Source: EndpointIDSourceFile},
		},
		{
			name:    "a second byte order mark is an error",
			setup:   func(t *testing.T, path string) { writeFile(t, path, "\ufeff\ufeffvdi-17") },
			wantErr: ErrInvalidEndpointID,
		},
		{
			name:    "an empty file is an error",
			setup:   func(t *testing.T, path string) { writeFile(t, path, " \n") },
			wantErr: ErrInvalidEndpointID,
		},
		{
			name:    "inner white space is an error",
			setup:   func(t *testing.T, path string) { writeFile(t, path, "vdi 7\n") },
			wantErr: ErrInvalidEndpointID,
		},
		{
			name:    "a control character is an error",
			setup:   func(t *testing.T, path string) { writeFile(t, path, "vdi\x1b7") },
			wantErr: ErrInvalidEndpointID,
		},
		{
			name: "a file larger than the limit is an error",
			setup: func(t *testing.T, path string) {
				writeFile(t, path, strings.Repeat("a", maxManagedEndpointIDFileSize+1))
			},
			wantErr: ErrInvalidEndpointID,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EndpointIDEnvVar, "user-chosen")
			path := setManagedEndpointIDPath(t)
			tc.setup(t, path)

			got, err := ResolveManagedEndpointID()
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				assert.ErrorContains(t, err, path)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("a directory at the path is an error", func(t *testing.T) {
		path := setManagedEndpointIDPath(t)
		require.NoError(t, os.Mkdir(path, 0o700))

		_, err := ResolveManagedEndpointID()
		assert.ErrorContains(t, err, path)
	})
}

// The CLI writes the endpoint id file at this path, and the daemon reads it.
func TestManagedEndpointIDFilePath(t *testing.T) {
	switch runtime.GOOS {
	case "linux":
		assert.Equal(t, "/etc/safedep/endpoint-id", ManagedEndpointIDFilePath())
	case "darwin":
		assert.Equal(t, "/Library/Application Support/safedep/endpoint-id", ManagedEndpointIDFilePath())
	case "windows":
		t.Setenv("ProgramData", t.TempDir())
		assert.True(t, strings.HasSuffix(ManagedEndpointIDFilePath(), `\safedep\endpoint-id`))
		assert.NotContains(t, ManagedEndpointIDFilePath(), os.Getenv("ProgramData"))
	default:
		t.Skipf("no endpoint id file path is defined for %s", runtime.GOOS)
	}
}

// setManagedEndpointIDPath points the resolver at a temp file. The test owns
// the file, so the check of the owner accepts it.
func setManagedEndpointIDPath(t *testing.T) string {
	t.Helper()
	path := useManagedEndpointIDPath(t)
	orig := requireManagedFile
	t.Cleanup(func() { requireManagedFile = orig })
	requireManagedFile = func(string) error { return nil }
	return path
}

// useManagedEndpointIDPath points the resolver at a temp file and keeps the
// check of the owner of this OS.
func useManagedEndpointIDPath(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "endpoint-id")
	orig := managedEndpointIDPath
	t.Cleanup(func() { managedEndpointIDPath = orig })
	managedEndpointIDPath = func() (string, error) { return path, nil }
	return path
}

// The endpoint id file names the endpoint of every account of the machine.
// On Windows any standard user can create it in %ProgramData%. A file that
// another account can change, or that the daemon cannot inspect, must be an
// error and never an id, and the error must name the fix.
func TestResolveManagedEndpointIDRequiresASystemControlledFile(t *testing.T) {
	cases := []struct {
		name     string
		checkErr error
		wantKind error
	}{
		{
			name:     "another account can change the file",
			checkErr: fmt.Errorf("%w: endpoint-id lets its group write it", systemtrust.ErrNotSystemControlled),
			wantKind: systemtrust.ErrNotSystemControlled,
		},
		{
			name:     "the daemon cannot inspect the file",
			checkErr: fmt.Errorf("failed to inspect endpoint-id: %w", fs.ErrPermission),
			wantKind: fs.ErrPermission,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := setManagedEndpointIDPath(t)
			writeFile(t, path, "vdi-7\n")
			requireManagedFile = func(string) error { return tc.checkErr }

			got, err := ResolveManagedEndpointID()
			require.ErrorIs(t, err, tc.wantKind)
			assert.ErrorContains(t, err, path)
			assert.ErrorContains(t, err, systemtrust.Remedy(path, tc.checkErr))
			assert.Equal(t, ResolvedEndpointID{}, got)
		})
	}

	t.Run("the check of this OS refuses a file that every user can write", func(t *testing.T) {
		path := useManagedEndpointIDPath(t)
		writeFile(t, path, "vdi-7\n")
		require.NoError(t, os.Chmod(path, 0o666))

		got, err := ResolveManagedEndpointID()
		require.ErrorIs(t, err, systemtrust.ErrNotSystemControlled)
		assert.Equal(t, ResolvedEndpointID{}, got)
	})

	t.Run("no file needs no check", func(t *testing.T) {
		useManagedEndpointIDPath(t)

		got, err := ResolveManagedEndpointID()
		require.NoError(t, err)
		assert.Equal(t, ResolvedEndpointID{Source: EndpointIDSourceMachine}, got)
	})
}

// On Windows the shell can fail to give the ProgramData folder. A guess at
// the folder can read an endpoint id file that a user wrote, so the daemon
// must fail and not use the guess or the machine id.
func TestResolveManagedEndpointIDFailsWhenTheFolderCannotBeFound(t *testing.T) {
	orig := managedEndpointIDPath
	t.Cleanup(func() { managedEndpointIDPath = orig })
	managedEndpointIDPath = func() (string, error) { return "", errors.New("no ProgramData folder") }

	got, err := ResolveManagedEndpointID()
	require.ErrorContains(t, err, "no ProgramData folder")
	assert.Equal(t, ResolvedEndpointID{}, got)
	assert.Empty(t, ManagedEndpointIDFilePath())
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func TestValidateEndpointID(t *testing.T) {
	cases := []struct {
		id    string
		valid bool
	}{
		{"runner-7", true},
		{"gh:safedep/pmg", true},
		{"k8s:prod-eu/payments/checkout", true},
		{"ordinateur-de-zo\u00e9", true},
		{strings.Repeat("a", maxEndpointIDLength), true},
		{strings.Repeat("\u00e9", maxEndpointIDLength), true},
		{"", false},
		{strings.Repeat("a", maxEndpointIDLength+1), false},
		{"runner 7", false},
		{"runner-7\n", false},
		{"runner\u00a07", false},
		{"runner\u20287", false},
		{"runner\x7f7", false},
		{"\ufeffrunner-7", false},
		{"runner\u200b7", false},
		{"runner\u00ad7", false},
		{"runner\xff7", false},
	}

	for _, tc := range cases {
		t.Run(strings.ToValidUTF8(tc.id, "?"), func(t *testing.T) {
			err := ValidateEndpointID(tc.id)
			if tc.valid {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, ErrInvalidEndpointID)
		})
	}
}

// FuzzValidateEndpointID checks that an id that passes is one that SafeDep
// Cloud accepts and that names one endpoint: valid UTF-8, 1 to 200
// characters, and no character that a script or a terminal can hide.
func FuzzValidateEndpointID(f *testing.F) {
	for _, seed := range []string{
		"runner-7", "gh:safedep/pmg", "", " ", "a b", "a\n", "\x00", "\xff", "\u00e9", "\u2028", "\ufeffa", "a\u200bb",
		strings.Repeat("a", maxEndpointIDLength+1),
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, id string) {
		if ValidateEndpointID(id) != nil {
			return
		}
		require.True(t, utf8ValidAndBounded(id), "accepted %q", id)
		for _, r := range id {
			require.False(t, r <= ' ' || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == 0x85 || r == 0xa0 ||
				r == 0x1680 || (r >= 0x2000 && r <= 0x200a) || r == 0x2028 || r == 0x2029 ||
				r == 0x202f || r == 0x205f || r == 0x3000 ||
				r == 0xfeff || (r >= 0x200b && r <= 0x200f) || r == 0x00ad || unicode.In(r, unicode.Cf),
				"accepted %q with %U", id, r)
		}
	})
}

func utf8ValidAndBounded(id string) bool {
	if id == "" || strings.ToValidUTF8(id, "\x00") != id {
		return false
	}
	return len([]rune(id)) <= maxEndpointIDLength
}
