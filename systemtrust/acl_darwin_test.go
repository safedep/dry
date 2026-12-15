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

// A new file takes the inheritable ACL entries of its folder before the
// writer sets its owner and mode, so another account could keep a handle
// that writes the managed file. WriteSystemFile refuses such a folder.
func TestWriteSystemFileRefusesAFolderWithAnACLOnMacOS(t *testing.T) {
	requireRoot(t)
	dir := filepath.Join(rootTempDir(t), "safedep")
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, os.Chown(dir, 0, 0))
	out, err := exec.Command("/bin/chmod", "+a", "everyone allow write,append,file_inherit", dir).CombinedOutput()
	require.NoError(t, err, string(out))
	path := filepath.Join(dir, "cloud.yml")

	_, err = WriteSystemFile(path, []byte("version: 1\n"))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "has an ACL")
	assert.NoFileExists(t, path)
}

// A file that already holds the bytes, with no ACL of its own, must not hide
// the ACL of its folder. The folder gets the ACL after the file exists, so
// the file inherits nothing and the check for the same bytes would pass.
func TestWriteSystemFileRefusesTheSameBytesInAFolderWithAnACLOnMacOS(t *testing.T) {
	requireRoot(t)
	dir := filepath.Join(rootTempDir(t), "safedep")
	_, err := PrepareSystemDir(dir)
	require.NoError(t, err)
	path := filepath.Join(dir, "cloud.yml")
	data := []byte("version: 1\n")
	_, err = WriteSystemFile(path, data)
	require.NoError(t, err)
	out, err := exec.Command("/bin/chmod", "+a", "everyone allow add_file,delete_child", dir).CombinedOutput()
	require.NoError(t, err, string(out))
	out, err = exec.Command("/bin/ls", "-le", path).CombinedOutput()
	require.NoError(t, err)
	require.NotContains(t, string(out), "everyone allow", "the file must have no ACL, or the test misses the folder check")
	require.True(t, sameSystemFile(path, data), "the call must reach the check for the same bytes")

	_, err = WriteSystemFile(path, data)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "has an ACL")
}

// The owner and the mode do not show an ACL entry on the file itself. A
// write of the same bytes replaces a file with an ACL, so the file ends with
// none.
func TestWriteSystemFileReplacesAFileWithAnACLOnMacOS(t *testing.T) {
	requireRoot(t)
	dir := filepath.Join(rootTempDir(t), "safedep")
	_, err := PrepareSystemDir(dir)
	require.NoError(t, err)
	path := filepath.Join(dir, "cloud.yml")
	data := []byte("version: 1\n")
	_, err = WriteSystemFile(path, data)
	require.NoError(t, err)
	out, err := exec.Command("/bin/chmod", "+a", "everyone allow write,append", path).CombinedOutput()
	require.NoError(t, err, string(out))

	changed, err := WriteSystemFile(path, data)

	require.NoError(t, err)
	assert.True(t, changed)
	out, err = exec.Command("/bin/ls", "-le", path).CombinedOutput()
	require.NoError(t, err)
	assert.NotContains(t, string(out), "everyone allow")
}
