package systemtrust

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The check of the owner does not read a macOS ACL, so an ACL can let
// another account write a folder that passes the check. PrepareSystemDir
// removes it.
func TestPrepareSystemDirRemovesTheACLOnMacOS(t *testing.T) {
	requireRoot(t)
	dir := filepath.Join(rootTempDir(t), "safedep")
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, os.Chown(dir, 0, 0))
	require.NoError(t, os.Chmod(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "keep.yml"), []byte("x"), 0o644))
	out, err := exec.Command("/bin/chmod", "+a", "everyone allow add_file,delete_child", dir).CombinedOutput()
	require.NoError(t, err, string(out))
	out, err = exec.Command("/bin/ls", "-led", dir).CombinedOutput()
	require.NoError(t, err)
	require.Contains(t, string(out), "everyone allow", "the test sets an ACL")

	res, err := PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.Equal(t, Prepared{Changed: true}, res, "the folder already had the owner and the mode, so only the ACL changed")

	out, err = exec.Command("/bin/ls", "-led", dir).CombinedOutput()
	require.NoError(t, err)
	assert.NotContains(t, string(out), "everyone allow")
	assert.FileExists(t, filepath.Join(dir, "keep.yml"), "the folder stays in place")

	res, err = PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.Equal(t, Prepared{}, res, "a folder with no ACL needs no change")
}
