package managedpath

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every SafeDep tool and the install scripts of IT use these paths. A path
// that moves makes a managed endpoint look like a user machine.
func TestSourcesAreThePathsOfEachOS(t *testing.T) {
	got, err := Sources()
	require.NoError(t, err)
	switch runtime.GOOS {
	case "linux":
		assert.Equal(t, []string{"/etc/safedep/cloud.yml"}, got)
	case "darwin":
		assert.Equal(t, []string{
			"/Library/Managed Preferences/io.safedep.cloud.plist",
			"/Library/Application Support/safedep/cloud.yml",
			"/etc/safedep/cloud.yml",
		}, got)
	case "windows":
		// The folder comes from the shell, so a user variable cannot move it.
		t.Setenv("ProgramData", t.TempDir())
		got, err = Sources()
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.True(t, strings.HasSuffix(got[0], `\safedep\cloud.yml`))
		assert.NotContains(t, got[0], os.Getenv("ProgramData"))
	default:
		t.Skipf("no managed sources are defined for %s", runtime.GOOS)
	}
}

// A managed source that the process cannot check must count as present.
// Otherwise a refused check lets a user setting win on a managed endpoint.
func TestProbeFind(t *testing.T) {
	const missing, present, refused = "missing.yml", "present.yml", "refused.yml"
	lstat := func(path string) (fs.FileInfo, error) {
		switch path {
		case present:
			return nil, nil
		case refused:
			return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrPermission}
		default:
			return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrNotExist}
		}
	}

	cases := []struct {
		name     string
		paths    []string
		wantPath string
		wantOK   bool
	}{
		{name: "no path", paths: nil},
		{name: "only missing paths", paths: []string{missing}},
		{name: "the first present path wins", paths: []string{missing, present, refused}, wantPath: present, wantOK: true},
		{name: "a path that cannot be checked is present", paths: []string{missing, refused, present}, wantPath: refused, wantOK: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := Probe{Sources: func() ([]string, error) { return tc.paths, nil }, Lstat: lstat}
			path, ok := p.Find()
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantPath, path)
		})
	}
}

// The probe of this OS stats real paths.
func TestDefaultProbeFindsAFile(t *testing.T) {
	present := filepath.Join(t.TempDir(), "cloud.yml")
	require.NoError(t, os.WriteFile(present, nil, 0o600))
	p := DefaultProbe()
	p.Sources = func() ([]string, error) { return []string{filepath.Join(t.TempDir(), "missing.yml"), present}, nil }

	path, ok := p.Find()
	assert.True(t, ok)
	assert.Equal(t, present, path)
}

// On Windows the shell can fail to give the ProgramData folder. A guess at
// the folder can check a path that a user controls, so the machine must
// count as managed.
func TestAMachineFolderThatCannotBeFoundIsManaged(t *testing.T) {
	orig := machineDir
	t.Cleanup(func() { machineDir = orig })
	machineDir = func() (string, error) { return "", errors.New("no ProgramData folder") }

	_, err := Sources()
	require.Error(t, err)

	path, ok := DefaultProbe().Find()
	assert.True(t, ok)
	assert.Equal(t, UnresolvedSource, path)
}
