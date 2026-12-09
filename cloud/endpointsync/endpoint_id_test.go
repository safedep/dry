package endpointsync

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode"

	drylog "github.com/safedep/dry/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clearEndpointIDEnv clears each variable that ResolveEndpointID reads, so
// that the values of a CI runner or a Pod that runs the test do not leak in.
func clearEndpointIDEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"GITHUB_ACTIONS", "GITHUB_RUN_ID", "GITHUB_REPOSITORY", "RUNNER_ENVIRONMENT",
		"KUBERNETES_SERVICE_HOST", "KUBE_NAMESPACE", "KUBE_POD_NAME",
		"KUBE_WORKLOAD_NAME", "KUBE_CLUSTER_NAME", "KUBE_WORKLOAD_KIND", "KUBE_POD_UID",
	} {
		t.Setenv(key, "")
	}
	t.Setenv(EndpointIDEnvVar, "")
	setKubernetesNamespaceFile(t, false, "")
	setKubernetesHostname(t, "", nil)
}

// setKubernetesNamespaceFile points the resolver at a temp namespace file, or
// at an absent path when present is false, so that the test does not depend
// on the service account mount of the host.
func setKubernetesNamespaceFile(t *testing.T, present bool, content string) {
	t.Helper()
	orig := kubernetesNamespacePath
	t.Cleanup(func() { kubernetesNamespacePath = orig })
	if !present {
		kubernetesNamespacePath = filepath.Join(t.TempDir(), "absent")
		return
	}
	path := filepath.Join(t.TempDir(), "namespace")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	kubernetesNamespacePath = path
}

func setKubernetesHostname(t *testing.T, name string, err error) {
	t.Helper()
	orig := kubernetesHostname
	t.Cleanup(func() { kubernetesHostname = orig })
	kubernetesHostname = func() (string, error) { return name, err }
}

var hostedRunnerEnv = map[string]string{
	"GITHUB_ACTIONS":     "true",
	"GITHUB_RUN_ID":      "12345",
	"GITHUB_REPOSITORY":  "safedep/pmg",
	"RUNNER_ENVIRONMENT": "github-hosted",
}

func withEnv(base map[string]string, extra map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// Every SafeDep tool on one endpoint must send the same id, or SafeDep Cloud
// shows one machine as many endpoints. One variable names the endpoint for
// every tool, and a tool's own id still wins for that tool.
func TestResolveEndpointID(t *testing.T) {
	kubernetesEnv := map[string]string{
		"KUBE_NAMESPACE":     "payments",
		"KUBE_WORKLOAD_NAME": "checkout",
		"KUBE_CLUSTER_NAME":  "prod-eu",
	}

	cases := []struct {
		name   string
		toolID string
		env    map[string]string
		want   ResolvedEndpointID
	}{
		{
			name:   "the tool id wins over every other source",
			toolID: "team/service",
			env:    withEnv(withEnv(hostedRunnerEnv, kubernetesEnv), map[string]string{EndpointIDEnvVar: "runner-7"}),
			want:   ResolvedEndpointID{ID: "team/service", Source: EndpointIDSourceTool},
		},
		{
			name:   "the tool id is used as given",
			toolID: "CICD GHA PMG",
			want:   ResolvedEndpointID{ID: "CICD GHA PMG", Source: EndpointIDSourceTool},
		},
		{
			name: "SAFEDEP_ENDPOINT_ID wins over hosted CI and Kubernetes",
			env:  withEnv(withEnv(hostedRunnerEnv, kubernetesEnv), map[string]string{EndpointIDEnvVar: "runner-7"}),
			want: ResolvedEndpointID{ID: "runner-7", Source: EndpointIDSourceEnvironment},
		},
		{
			name: "a hosted GitHub runner names the repository",
			env:  withEnv(hostedRunnerEnv, kubernetesEnv),
			want: ResolvedEndpointID{ID: "gh:safedep/pmg", Source: EndpointIDSourceCI},
		},
		{
			name: "a self-hosted runner keeps the machine id",
			env:  withEnv(hostedRunnerEnv, map[string]string{"RUNNER_ENVIRONMENT": "self-hosted"}),
			want: ResolvedEndpointID{Source: EndpointIDSourceMachine},
		},
		{
			name: "a hosted runner with no repository keeps the machine id",
			env:  withEnv(hostedRunnerEnv, map[string]string{"GITHUB_REPOSITORY": ""}),
			want: ResolvedEndpointID{Source: EndpointIDSourceMachine},
		},
		{
			name: "GitHub Actions with no run id is not CI",
			env:  withEnv(hostedRunnerEnv, map[string]string{"GITHUB_RUN_ID": ""}),
			want: ResolvedEndpointID{Source: EndpointIDSourceMachine},
		},
		{
			name: "a Kubernetes workload names the workload",
			env:  kubernetesEnv,
			want: ResolvedEndpointID{ID: "k8s:prod-eu/payments/checkout", Source: EndpointIDSourceKubernetes},
		},
		{
			name: "no source is the machine id",
			want: ResolvedEndpointID{Source: EndpointIDSourceMachine},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEndpointIDEnv(t)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}

			got, err := ResolveEndpointID(tc.toolID)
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
			clearEndpointIDEnv(t)
			for key, v := range hostedRunnerEnv {
				t.Setenv(key, v)
			}
			t.Setenv(EndpointIDEnvVar, value)

			got, err := ResolveEndpointID("")
			require.ErrorIs(t, err, ErrInvalidEndpointID)
			assert.ErrorContains(t, err, EndpointIDEnvVar)
			assert.Equal(t, ResolvedEndpointID{}, got)
		})
	}

	// A CI file that maps a CI variable with no value sets the variable to
	// empty. That must not stop the check-in of every tool.
	t.Run("an empty variable is the same as an unset one", func(t *testing.T) {
		clearEndpointIDEnv(t)
		for key, v := range hostedRunnerEnv {
			t.Setenv(key, v)
		}
		t.Setenv(EndpointIDEnvVar, "")

		got, err := ResolveEndpointID("")
		require.NoError(t, err)
		assert.Equal(t, ResolvedEndpointID{ID: "gh:safedep/pmg", Source: EndpointIDSourceCI}, got)
	})

	// KUBE_CLUSTER_NAME is free text from the operator. SafeDep Cloud
	// rejects an id that is too long, so each sync would fail later with no
	// name of the cause.
	t.Run("an invalid Kubernetes id is an error", func(t *testing.T) {
		for name, cluster := range map[string]string{
			"too long":      strings.Repeat("c", 200),
			"holds a space": "prod eu",
		} {
			t.Run(name, func(t *testing.T) {
				clearEndpointIDEnv(t)
				t.Setenv("KUBE_NAMESPACE", "payments")
				t.Setenv("KUBE_WORKLOAD_NAME", "checkout")
				t.Setenv("KUBE_CLUSTER_NAME", cluster)

				got, err := ResolveEndpointID("")
				require.ErrorIs(t, err, ErrInvalidEndpointID)
				assert.ErrorContains(t, err, "KUBE_CLUSTER_NAME")
				assert.ErrorContains(t, err, EndpointIDEnvVar)
				assert.Equal(t, ResolvedEndpointID{}, got)
			})
		}
	})

	t.Run("a tool id hides an invalid variable", func(t *testing.T) {
		clearEndpointIDEnv(t)
		t.Setenv(EndpointIDEnvVar, "runner 7")

		got, err := ResolveEndpointID("pmg-runner")
		require.NoError(t, err)
		assert.Equal(t, ResolvedEndpointID{ID: "pmg-runner", Source: EndpointIDSourceTool}, got)
	})
}

// Under a workload credential, SafeDep Cloud accepts only "gh:<repository>"
// of the job. Another id fails each sync, so the resolver ignores the tool
// id and the variable, and warns that they have no effect.
func TestResolveEndpointIDUnderAWorkloadCredential(t *testing.T) {
	t.Run("the workload id wins on a self-hosted runner", func(t *testing.T) {
		clearEndpointIDEnv(t)
		for key, v := range withEnv(hostedRunnerEnv, map[string]string{
			"RUNNER_ENVIRONMENT": "self-hosted",
			EndpointIDEnvVar:     "runner-7",
		}) {
			t.Setenv(key, v)
		}
		var logs bytes.Buffer
		restore := drylog.SwapGlobalForTest(&logs)
		defer restore()

		got, err := ResolveEndpointID("pmg-runner", WithWorkloadCredential())
		require.NoError(t, err)
		assert.Equal(t, ResolvedEndpointID{ID: "gh:safedep/pmg", Source: EndpointIDSourceWorkload}, got)
		assert.Contains(t, logs.String(), "pmg-runner")
		assert.Contains(t, logs.String(), "runner-7")
	})

	t.Run("an id equal to the workload id does not warn", func(t *testing.T) {
		clearEndpointIDEnv(t)
		t.Setenv("GITHUB_REPOSITORY", "safedep/pmg")
		var logs bytes.Buffer
		restore := drylog.SwapGlobalForTest(&logs)
		defer restore()

		got, err := ResolveEndpointID("gh:safedep/pmg", WithWorkloadCredential())
		require.NoError(t, err)
		assert.Equal(t, ResolvedEndpointID{ID: "gh:safedep/pmg", Source: EndpointIDSourceWorkload}, got)
		assert.Empty(t, logs.String())
	})

	t.Run("no repository is an error", func(t *testing.T) {
		clearEndpointIDEnv(t)

		_, err := ResolveEndpointID("pmg-runner", WithWorkloadCredential())
		assert.ErrorContains(t, err, "GITHUB_REPOSITORY")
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
			clearEndpointIDEnv(t)
			for key, value := range hostedRunnerEnv {
				t.Setenv(key, value)
			}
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

func setManagedEndpointIDPath(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "endpoint-id")
	orig := managedEndpointIDPath
	t.Cleanup(func() { managedEndpointIDPath = orig })
	managedEndpointIDPath = func() string { return path }
	return path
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
