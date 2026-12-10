package managed

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/safedep/dry/cloud"
	"github.com/safedep/dry/systemtrust"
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

// useSources replaces the managed sources with paths. The test owns the
// files, so the check of the owner accepts every source unless a test
// replaces it.
func useSources(t *testing.T, paths ...string) {
	t.Helper()
	orig := probe
	t.Cleanup(func() { probe = orig })
	probe.Sources = func() ([]string, error) { return paths, nil }
	probe.RequireSystemControlled = func(string) error { return nil }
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
		unchecked bool  // the stat of the shared managed file is refused
		checkErr  error // the error of the check of the shared managed file
		userFile  string

		wantMode    Mode
		wantSource  string // "profile", "shared", "user" or ""
		wantTenant  string
		wantInvalid bool
		wantKind    error // with ErrUntrustedSource, the error that Detect wraps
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
			name:     "a user cloud file with a blank tenant is unconfigured",
			userFile: "cloud:\n  tenant: ' '\n",
			wantMode: ModeUnconfigured,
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
		{
			name:      "a managed source whose stat and check fail is an error, not user mode",
			unchecked: true,
			checkErr:  fmt.Errorf("failed to inspect cloud.yml: %w", fs.ErrPermission),
			userFile:  "cloud:\n  tenant: acme.safedep.io\n",
			wantKind:  fs.ErrPermission,
		},
		{
			name:     "a managed source that another account can change is an error, not user mode",
			shared:   true,
			checkErr: fmt.Errorf("%w: cloud.yml lets its group write it", systemtrust.ErrNotSystemControlled),
			userFile: "cloud:\n  tenant: acme.safedep.io\n",
			wantKind: systemtrust.ErrNotSystemControlled,
		},
		{
			name:     "a managed source that cannot be inspected is an error with the read fix",
			shared:   true,
			checkErr: fmt.Errorf("failed to inspect cloud.yml: %w", fs.ErrPermission),
			wantKind: fs.ErrPermission,
		},
		{name: "an unknown key storage is an invalid user cloud file", userFile: "cloud:\n  key_storage: vault\n", wantInvalid: true},
		{name: "a user cloud file that does not parse is invalid", userFile: "cloud: [tenant\n", wantInvalid: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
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
			useSources(t, profile, shared)
			if tc.unchecked {
				probe.Lstat = func(path string) (fs.FileInfo, error) {
					if path == shared {
						return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrPermission}
					}
					return os.Lstat(path)
				}
			}
			if tc.checkErr != nil {
				probe.RequireSystemControlled = func(path string) error {
					if path == shared {
						return tc.checkErr
					}
					return nil
				}
			}
			if tc.userFile != "" {
				writeFile(t, userPath, tc.userFile)
			}
			paths := map[string]string{"profile": profile, "shared": shared, "user": userPath}

			st, err := Detect()
			if tc.wantKind != nil {
				require.ErrorIs(t, err, ErrUntrustedSource)
				assert.ErrorIs(t, err, tc.wantKind)
				assert.ErrorContains(t, err, shared)
				assert.ErrorContains(t, err, systemtrust.Remedy(shared, tc.checkErr))
				assert.Equal(t, Status{}, st)
				return
			}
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

// On Windows the shell can fail to give the ProgramData folder. A guess at
// the folder can check a path that a user controls, so the machine counts as
// managed and the user cloud file does not decide.
func TestDetectIsManagedWhenTheSourcesCannotBeFound(t *testing.T) {
	writeFile(t, useUserConfigDir(t), "cloud:\n  tenant: acme.safedep.io\n")
	orig := probe
	t.Cleanup(func() { probe = orig })
	probe.Sources = func() ([]string, error) { return nil, errors.New("no ProgramData folder") }

	st, err := Detect()
	require.NoError(t, err)
	assert.Equal(t, Status{Mode: ModeManaged, Source: `%ProgramData%\safedep\cloud.yml`}, st)
}
