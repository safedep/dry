//go:build unix

package systemtrust

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// requireRoot skips a test that changes the owner of a file. The CI runs the
// tests of the writer as root in a step of their own.
func requireRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("the test sets root as the owner of a file, which needs root")
	}
}

// rootTempDir returns a temp folder whose chain passes the check. A temp
// folder of a user, such as the one of macOS, fails it.
func rootTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "systemtrust-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	resolved, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	return resolved
}

func ownerOf(t *testing.T, path string) (uint32, uint32, os.FileMode) {
	t.Helper()
	info, err := os.Lstat(path)
	require.NoError(t, err)
	st := info.Sys().(*syscall.Stat_t)
	return st.Uid, st.Gid, info.Mode()
}

// The CLI and pmg write the shared managed file and other system files with
// WriteSystemFile. The result must pass the check of every reader, or the
// machine is not managed. A second run with the same bytes must not touch the
// file: on macOS a new file time starts each launchd job that watches it.
func TestWriteSystemFileWritesOnlyWhenTheFileDiffers(t *testing.T) {
	requireRoot(t)
	dir := filepath.Join(rootTempDir(t), "safedep")
	path := filepath.Join(dir, "cloud.yml")

	changed, err := WriteSystemFile(path, []byte("version: 1\n"))
	require.NoError(t, err)
	assert.True(t, changed)
	require.NoError(t, RequireManagedFile(path))
	uid, gid, mode := ownerOf(t, path)
	assert.Equal(t, []any{uint32(0), uint32(0), os.FileMode(0o644)}, []any{uid, gid, mode})
	uid, gid, mode = ownerOf(t, dir)
	assert.Equal(t, []any{uint32(0), uint32(0), os.ModeDir | 0o755}, []any{uid, gid, mode})

	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, os.Chtimes(path, old, old))
	changed, err = WriteSystemFile(path, []byte("version: 1\n"))
	require.NoError(t, err)
	assert.False(t, changed)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, old, info.ModTime(), "the same bytes leave the file time")

	changed, err = WriteSystemFile(path, []byte("version: 1\ncloud: {enabled: false}\n"))
	require.NoError(t, err)
	assert.True(t, changed)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "version: 1\ncloud: {enabled: false}\n", string(got))
}

// A file with the right bytes but an owner or a mode that lets another
// account change it fails the check of every reader. The write repairs it.
func TestWriteSystemFileRepairsTheOwnerAndTheMode(t *testing.T) {
	requireRoot(t)
	dir := filepath.Join(rootTempDir(t), "safedep")
	path := filepath.Join(dir, "cloud.yml")
	_, err := WriteSystemFile(path, []byte("version: 1\n"))
	require.NoError(t, err)

	for name, spoil := range map[string]func(){
		"a user owns it":         func() { require.NoError(t, os.Lchown(path, 501, 20)) },
		"every user can write":   func() { require.NoError(t, os.Chmod(path, 0o666)) },
		"only root can read it":  func() { require.NoError(t, os.Chmod(path, 0o600)) },
		"a link replaces it":     func() { require.NoError(t, os.Remove(path)); require.NoError(t, os.Symlink("/etc/hosts", path)) },
		"its group is not wheel": func() { require.NoError(t, os.Lchown(path, 0, 20)) },
	} {
		t.Run(name, func(t *testing.T) {
			spoil()
			changed, err := WriteSystemFile(path, []byte("version: 1\n"))
			require.NoError(t, err)
			assert.True(t, changed)
			uid, gid, mode := ownerOf(t, path)
			assert.Equal(t, []any{uint32(0), uint32(0), os.FileMode(0o644)}, []any{uid, gid, mode})
		})
	}
}

// A user can create the folder before the installer does. The folder must
// then come under the control of root, or the machine is never managed.
func TestPrepareSystemDirRepairsAFolderThatAUserCreated(t *testing.T) {
	requireRoot(t)
	dir := filepath.Join(rootTempDir(t), "safedep")
	require.NoError(t, os.Mkdir(dir, 0o700))
	require.NoError(t, os.Chmod(dir, 0o777|os.ModeSticky))
	require.NoError(t, os.Chown(dir, 501, 20))
	require.Error(t, requireSystemDir(dir))

	changed, err := PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.True(t, changed)
	uid, gid, mode := ownerOf(t, dir)
	assert.Equal(t, []any{uint32(0), uint32(0), os.ModeDir | 0o755}, []any{uid, gid, mode})

	changed, err = PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.False(t, changed, "a folder that passes stays as it is")

	// A private folder keeps its mode. The repair only removes write access.
	private := filepath.Join(filepath.Dir(dir), "private")
	require.NoError(t, os.Mkdir(private, 0o700))
	_, err = PrepareSystemDir(private)
	require.NoError(t, err)
	_, _, mode = ownerOf(t, private)
	assert.Equal(t, os.ModeDir|0o700, mode)
}

// A link at the path of the folder can point at a folder of another account.
// A change of its owner would then hand that folder to root, or a write would
// go through the link.
func TestPrepareSystemDirRefusesALink(t *testing.T) {
	requireRoot(t)
	root := rootTempDir(t)
	target := filepath.Join(root, "target")
	require.NoError(t, os.Mkdir(target, 0o777))
	require.NoError(t, os.Chown(target, 501, 20))
	link := filepath.Join(root, "safedep")
	require.NoError(t, os.Symlink(target, link))

	_, err := PrepareSystemDir(link)
	assert.ErrorIs(t, err, ErrNotSystemControlled)
	uid, _, _ := ownerOf(t, target)
	assert.Equal(t, uint32(501), uid, "the target of the link keeps its owner")

	_, err = WriteSystemFile(filepath.Join(link, "cloud.yml"), []byte("version: 1\n"))
	assert.ErrorIs(t, err, ErrNotSystemControlled)
	assert.NoFileExists(t, filepath.Join(target, "cloud.yml"))
}

// The folder above must already be safe. A folder above that another account
// can change lets that account swap the folder after the write.
func TestPrepareSystemDirRefusesAFolderAboveThatAUserControls(t *testing.T) {
	requireRoot(t)
	parent := filepath.Join(rootTempDir(t), "parent")
	require.NoError(t, os.Mkdir(parent, 0o755))
	require.NoError(t, os.Chown(parent, 501, 20))

	_, err := PrepareSystemDir(filepath.Join(parent, "safedep"))
	assert.ErrorIs(t, err, ErrNotSystemControlled)
	assert.NoDirExists(t, filepath.Join(parent, "safedep"))
}
