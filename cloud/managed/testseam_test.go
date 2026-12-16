//go:build safedep_testseam

package managed

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The acceptance suite of a tool runs a test binary against a fake shared
// managed file. Detect and Load must read it as a managed endpoint.
func TestTheTestSeamMakesAManagedEndpoint(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SAFEDEP_TEST_MANAGED_DIR", dir)
	shared := filepath.Join(dir, "cloud.yml")
	require.NoError(t, os.WriteFile(shared, []byte("version: 1\ncloud:\n  tenant: platform-eng.acme.safedep.io\n"), 0o600))

	got, err := Sources()
	require.NoError(t, err)
	assert.Equal(t, []string{shared}, got)

	st, err := Detect()
	require.NoError(t, err)
	assert.Equal(t, Status{Mode: ModeManaged, Source: shared}, st)

	snap := Load()
	require.NoError(t, snap.Err)
	assert.Equal(t, LoadedManaged, snap.Mode)
	assert.Equal(t, shared, snap.Source)
	assert.Equal(t, "platform-eng.acme.safedep.io", snap.Document.Cloud.Tenant)
}
