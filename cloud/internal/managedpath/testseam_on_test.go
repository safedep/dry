//go:build safedep_testseam

package managedpath

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/safedep/dry/systemtrust"
)

// A test binary reads a fake shared managed file from the folder of the
// variable. That file fails the check of the system account, so the seam
// must trust it.
func TestTheTestSeamReplacesTheSourcesAndTrustsItsFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(testSeamDirEnv, dir)
	shared := filepath.Join(dir, "cloud.yml")

	got, err := Sources()
	require.NoError(t, err)
	assert.Equal(t, []string{shared}, got)

	path, err := DefaultProbe().Find()
	require.NoError(t, err)
	assert.Empty(t, path, "an empty seam folder holds no managed source")

	require.NoError(t, os.WriteFile(shared, nil, 0o600))
	require.NoError(t, os.Chmod(shared, 0o666))
	require.ErrorIs(t, systemtrust.RequireManagedFile(shared), systemtrust.ErrNotSystemControlled)
	path, err = DefaultProbe().Find()
	require.NoError(t, err)
	assert.Equal(t, shared, path)
}

// The seam trusts the file in its folder only. Every other path gets the
// check of the system account.
func TestTheTestSeamChecksAFileOutsideItsFolder(t *testing.T) {
	t.Setenv(testSeamDirEnv, t.TempDir())
	other := filepath.Join(t.TempDir(), "cloud.yml")
	require.NoError(t, os.WriteFile(other, nil, 0o600))
	require.NoError(t, os.Chmod(other, 0o666))

	assert.ErrorIs(t, requireManagedFile(other), systemtrust.ErrNotSystemControlled)
}
