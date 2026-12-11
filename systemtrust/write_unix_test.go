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

// A user can create the folder before the installer does, and keep it open.
// A new owner does not close the handle of that user, so the folder moves
// aside and a new folder takes its place. The caller gets the new path of
// the old folder, so a person can look at it.
func TestPrepareSystemDirMovesAsideAFolderThatAUserOwns(t *testing.T) {
	requireRoot(t)
	orig := now
	t.Cleanup(func() { now = orig })
	now = func() time.Time { return time.Date(2026, 12, 11, 14, 52, 0, 0, time.FixedZone("x", 3600)) }
	dir := filepath.Join(rootTempDir(t), "safedep")
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "planted.yml"), []byte("x"), 0o644))
	require.NoError(t, os.Chown(dir, 501, 20))

	res, err := PrepareSystemDir(dir)

	require.NoError(t, err)
	aside := dir + ".untrusted-20261211T135200Z"
	assert.Equal(t, Prepared{Changed: true, MovedAside: aside}, res)
	uid, gid, mode := ownerOf(t, dir)
	assert.Equal(t, []any{uint32(0), uint32(0), os.ModeDir | 0o755}, []any{uid, gid, mode})
	assert.NoFileExists(t, filepath.Join(dir, "planted.yml"))
	assert.FileExists(t, filepath.Join(aside, "planted.yml"))
	uid, _, _ = ownerOf(t, aside)
	assert.Equal(t, uint32(501), uid, "the old folder keeps its owner")

	// WriteSystemFile does not move or change an existing folder. A folder
	// such as /usr/local/bin holds the files of other programs.
	other := filepath.Join(filepath.Dir(dir), "bin")
	require.NoError(t, os.Mkdir(other, 0o755))
	require.NoError(t, os.Chown(other, 501, 20))
	_, err = WriteSystemFile(filepath.Join(other, "tool.conf"), []byte("x"))
	assert.ErrorIs(t, err, ErrNotSystemControlled)
	uid, _, _ = ownerOf(t, other)
	assert.Equal(t, uint32(501), uid)
	assert.NoFileExists(t, filepath.Join(other, "tool.conf"))
}

// A folder that root owns but that other accounts can write is repaired in
// place. The repair removes only write access, so a folder keeps its other
// bits, such as the setgid bit or a private mode.
func TestPrepareSystemDirRepairsAFolderThatRootOwns(t *testing.T) {
	requireRoot(t)
	root := rootTempDir(t)
	dir := filepath.Join(root, "safedep")
	require.NoError(t, os.Mkdir(dir, 0o700))
	require.NoError(t, os.Chmod(dir, 0o777|os.ModeSetgid))
	require.NoError(t, os.Chown(dir, 0, 20))
	require.Error(t, requireSystemDir(dir))

	res, err := PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.Equal(t, Prepared{Changed: true}, res)
	uid, gid, mode := ownerOf(t, dir)
	assert.Equal(t, []any{uint32(0), uint32(0), os.ModeDir | os.ModeSetgid | 0o755}, []any{uid, gid, mode})

	res, err = PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.Equal(t, Prepared{}, res, "a folder that passes stays as it is")

	private := filepath.Join(root, "private")
	require.NoError(t, os.Mkdir(private, 0o700))
	_, err = PrepareSystemDir(private)
	require.NoError(t, err)
	_, _, mode = ownerOf(t, private)
	assert.Equal(t, os.ModeDir|0o700, mode)

	file := filepath.Join(root, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o644))
	_, err = PrepareSystemDir(file)
	assert.ErrorIs(t, err, ErrNotSystemControlled, "a file at the path is refused")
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
