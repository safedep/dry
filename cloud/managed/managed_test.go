package managed

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/safedep/dry/cloud"
)

// useUserConfigDir points the user config folder of every OS at a temp
// folder and returns the path of the user cloud file in it.
func useUserConfigDir(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg"))
	t.Setenv("APPDATA", filepath.Join(root, "appdata"))
	path, err := cloud.UserCloudFilePath()
	require.NoError(t, err)
	return path
}

// useSources replaces the managed sources with paths.
func useSources(t *testing.T, paths ...string) {
	t.Helper()
	orig := sources
	t.Cleanup(func() { sources = orig })
	sources = func() []string { return paths }
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

// A tool that follows the user cloud file on a managed endpoint goes around
// the setup of IT, and a status that names the wrong mode sends the person
// to the wrong fix. Each mode comes from its files, a managed source wins
// over the user cloud file, and a broken user cloud file names itself.
func TestDetect(t *testing.T) {
	tests := []struct {
		name      string
		profile   bool
		shared    bool
		unchecked bool // the shared managed file cannot be checked
		userFile  string

		wantMode    Mode
		wantSource  string // "profile", "shared", "user" or ""
		wantTenant  string
		wantInvalid bool
	}{
		{name: "no file is unconfigured", wantMode: ModeUnconfigured},
		{
			name:       "a user cloud file with a tenant is user mode",
			userFile:   "version: 1\ncloud:\n  tenant: acme.safedep.io\n",
			wantMode:   ModeUser,
			wantSource: "user",
			wantTenant: "acme.safedep.io",
		},
		{
			name:     "a user cloud file with no tenant is unconfigured",
			userFile: "cloud:\n  key_storage: file\n",
			wantMode: ModeUnconfigured,
		},
		{
			name:       "a shared managed file wins over the user cloud file",
			shared:     true,
			userFile:   "cloud:\n  tenant: acme.safedep.io\n",
			wantMode:   ModeManaged,
			wantSource: "shared",
		},
		{
			name:       "a managed endpoint does not read a broken user cloud file",
			shared:     true,
			userFile:   "cloud:\n  key_storage: vault\n",
			wantMode:   ModeManaged,
			wantSource: "shared",
		},
		{name: "the managed profile is managed", profile: true, wantMode: ModeManaged, wantSource: "profile"},
		{name: "the managed profile wins over the shared managed file", profile: true, shared: true, wantMode: ModeManaged, wantSource: "profile"},
		{name: "a managed source that cannot be checked is managed", unchecked: true, wantMode: ModeManaged, wantSource: "shared"},
		{name: "an unknown key storage is an invalid user cloud file", userFile: "cloud:\n  key_storage: vault\n", wantInvalid: true},
		{name: "a user cloud file that does not parse is invalid", userFile: "cloud: [tenant\n", wantInvalid: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unchecked && runtime.GOOS == "windows" {
				t.Skip("Windows reports a file in the parent path as a missing path")
			}
			userPath := useUserConfigDir(t)
			dir := t.TempDir()
			profile := filepath.Join(dir, "io.safedep.cloud.plist")
			shared := filepath.Join(dir, "cloud.yml")
			if tc.profile {
				writeFile(t, profile, "<plist/>")
			}
			if tc.shared {
				writeFile(t, shared, "version: 1\n")
			}
			if tc.unchecked {
				// A file in place of the folder makes the check fail with an
				// error other than "does not exist", also for root.
				writeFile(t, filepath.Join(dir, "blocker"), "")
				shared = filepath.Join(dir, "blocker", "cloud.yml")
			}
			useSources(t, profile, shared)
			if tc.userFile != "" {
				writeFile(t, userPath, tc.userFile)
			}
			paths := map[string]string{"profile": profile, "shared": shared, "user": userPath}

			st, err := Detect()
			if tc.wantInvalid {
				require.ErrorIs(t, err, cloud.ErrInvalidUserCloudFile)
				assert.ErrorContains(t, err, userPath)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, Status{Mode: tc.wantMode, Source: paths[tc.wantSource], Tenant: tc.wantTenant}, st)
		})
	}
}
