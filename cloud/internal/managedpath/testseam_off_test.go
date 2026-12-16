//go:build !safedep_testseam

package managedpath

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/safedep/dry/systemtrust"
)

// A user must never move the managed config. In a release build the
// variable of the test seam changes no source and no check.
func TestTheTestSeamVariableHasNoEffectInARelease(t *testing.T) {
	wantSources, wantErr := Sources()
	wantPath, wantFindErr := DefaultProbe().Find()

	dir := t.TempDir()
	planted := filepath.Join(dir, "cloud.yml")
	require.NoError(t, os.WriteFile(planted, nil, 0o600))
	require.NoError(t, os.Chmod(planted, 0o666))
	t.Setenv("SAFEDEP_TEST_MANAGED_DIR", dir)

	got, err := Sources()
	assert.Equal(t, wantSources, got)
	assert.Equal(t, wantErr, err)
	assert.NotContains(t, got, planted)

	path, err := DefaultProbe().Find()
	assert.Equal(t, wantPath, path)
	assert.Equal(t, wantFindErr, err)

	assert.ErrorIs(t, requireManagedFile(planted), systemtrust.ErrNotSystemControlled)
}
