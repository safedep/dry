package managedpath

import (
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
	got := Sources()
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
		got = Sources()
		require.Len(t, got, 1)
		assert.True(t, strings.HasSuffix(got[0], `\safedep\cloud.yml`))
		assert.NotContains(t, got[0], os.Getenv("ProgramData"))
	default:
		t.Skipf("no managed sources are defined for %s", runtime.GOOS)
	}
}

// A managed source that the process cannot check must count as present.
// Otherwise a refused check lets a user setting win on a managed endpoint.
func TestFirstPresent(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.yml")
	present := filepath.Join(dir, "present.yml")
	require.NoError(t, os.WriteFile(present, nil, 0o600))
	blocker := filepath.Join(dir, "blocker")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	// A file in place of the folder fails the check with an error other
	// than "does not exist", also for root.
	unchecked := filepath.Join(blocker, "cloud.yml")

	cases := []struct {
		name     string
		paths    []string
		wantPath string
		wantOK   bool
	}{
		{name: "no path", paths: nil},
		{name: "only missing paths", paths: []string{missing}},
		{name: "the first present path wins", paths: []string{missing, present, unchecked}, wantPath: present, wantOK: true},
		{name: "a path that cannot be checked is present", paths: []string{missing, unchecked, present}, wantPath: unchecked, wantOK: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.wantPath == unchecked && runtime.GOOS == "windows" {
				t.Skip("Windows reports a file in the parent path as a missing path")
			}
			path, ok := FirstPresent(tc.paths)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantPath, path)
		})
	}
}
