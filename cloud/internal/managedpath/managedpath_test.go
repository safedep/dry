package managedpath

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/safedep/dry/systemtrust"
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

// A managed source decides the mode of every account. A source that the
// process cannot stat must count as present, or a refused stat lets a user
// setting win on a managed endpoint. A source that another account can
// change, or that the process cannot inspect, must not count as managed, or
// a standard user can plant it. A refused stat gets the check too, so a file
// that refuses the stat to other accounts does not count as trusted.
func TestProbeFind(t *testing.T) {
	const (
		missing    = "missing.yml"
		present    = "present.yml"
		refused    = "refused.yml"    // the stat fails
		planted    = "planted.yml"    // another account can change it
		unreadable = "unreadable.yml" // the check cannot inspect it
	)
	lstat := func(path string) (fs.FileInfo, error) {
		switch path {
		case present, planted, unreadable:
			return nil, nil
		case refused:
			return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrPermission}
		default:
			return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrNotExist}
		}
	}
	check := func(path string) error {
		switch path {
		case planted:
			return fmt.Errorf("%w: %s lets its group write it", systemtrust.ErrNotSystemControlled, path)
		case unreadable, refused:
			return fmt.Errorf("failed to inspect %s: %w", path, fs.ErrPermission)
		}
		return nil
	}

	cases := []struct {
		name      string
		paths     []string
		wantPath  string
		wantKind  error  // the error that the result wraps, besides ErrUntrustedSource
		wantFixed string // a part of the fix in the error
	}{
		{name: "no path", paths: nil},
		{name: "only missing paths", paths: []string{missing}},
		{name: "the first present path wins", paths: []string{missing, present, refused}, wantPath: present},
		{
			name:      "a path whose stat fails is present, and its check decides",
			paths:     []string{missing, refused, present},
			wantPath:  refused,
			wantKind:  fs.ErrPermission,
			wantFixed: systemtrust.Remedy(refused, fs.ErrPermission),
		},
		{
			name:      "a path that another account can change is an error",
			paths:     []string{missing, planted, present},
			wantPath:  planted,
			wantKind:  systemtrust.ErrNotSystemControlled,
			wantFixed: systemtrust.Remedy(planted, systemtrust.ErrNotSystemControlled),
		},
		{
			name:      "a path that the check cannot inspect is an error",
			paths:     []string{unreadable, present},
			wantPath:  unreadable,
			wantKind:  fs.ErrPermission,
			wantFixed: systemtrust.Remedy(unreadable, fs.ErrPermission),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := Probe{Sources: func() ([]string, error) { return tc.paths, nil }, Lstat: lstat, RequireSystemControlled: check}
			path, err := p.Find()
			assert.Equal(t, tc.wantPath, path)
			if tc.wantKind == nil {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, ErrUntrustedSource)
			assert.ErrorIs(t, err, tc.wantKind)
			assert.ErrorContains(t, err, tc.wantPath)
			assert.ErrorContains(t, err, tc.wantFixed)
		})
	}
}

// The probe of this OS checks the owner and the mode of a source. A file
// that the test writes is not under the control of the system account alone:
// the user owns the temp folder, or every user can write the file.
func TestDefaultProbeChecksTheSource(t *testing.T) {
	present := filepath.Join(t.TempDir(), "cloud.yml")
	require.NoError(t, os.WriteFile(present, nil, 0o600))
	require.NoError(t, os.Chmod(present, 0o666))
	p := DefaultProbe()
	p.Sources = func() ([]string, error) { return []string{filepath.Join(t.TempDir(), "missing.yml"), present}, nil }

	path, err := p.Find()
	assert.Equal(t, present, path)
	assert.ErrorIs(t, err, ErrUntrustedSource)
	assert.ErrorIs(t, err, systemtrust.ErrNotSystemControlled)
}

// A standard user can plant a source with a DACL that refuses the stat to
// other accounts. The source must then not count as managed and trusted:
// the check of this OS runs and fails on the planted file.
func TestDefaultProbeChecksASourceWhoseStatFails(t *testing.T) {
	planted := filepath.Join(t.TempDir(), "cloud.yml")
	require.NoError(t, os.WriteFile(planted, nil, 0o600))
	require.NoError(t, os.Chmod(planted, 0o666))
	p := DefaultProbe()
	p.Sources = func() ([]string, error) { return []string{planted}, nil }
	p.Lstat = func(path string) (fs.FileInfo, error) {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrPermission}
	}

	path, err := p.Find()
	assert.Equal(t, planted, path)
	assert.ErrorIs(t, err, ErrUntrustedSource)
	assert.ErrorIs(t, err, systemtrust.ErrNotSystemControlled)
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

	path, err := DefaultProbe().Find()
	require.NoError(t, err)
	assert.Equal(t, UnresolvedSource, path)
}
