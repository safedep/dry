//go:build unix

package systemtrust

import (
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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

	for name, spoil := range map[string]func(*testing.T){
		"a user owns it":         func(t *testing.T) { require.NoError(t, os.Lchown(path, 501, 20)) },
		"every user can write":   func(t *testing.T) { require.NoError(t, os.Chmod(path, 0o666)) },
		"only root can read it":  func(t *testing.T) { require.NoError(t, os.Chmod(path, 0o600)) },
		"its group is not wheel": func(t *testing.T) { require.NoError(t, os.Lchown(path, 0, 20)) },
	} {
		t.Run(name, func(t *testing.T) {
			spoil(t)
			changed, err := WriteSystemFile(path, []byte("version: 1\n"))
			require.NoError(t, err)
			assert.True(t, changed)
			uid, gid, mode := ownerOf(t, path)
			assert.Equal(t, []any{uint32(0), uint32(0), os.FileMode(0o644)}, []any{uid, gid, mode})
		})
	}
}

// A configuration tool, such as the environment.etc option of NixOS, links
// the managed file to a target that it owns. A file in place of the link
// would stop every later change of that tool, so a link is an error that
// leaves the link and its target alone, also when the target holds the bytes.
func TestWriteSystemFileRefusesALinkAtThePath(t *testing.T) {
	requireRoot(t)
	root := rootTempDir(t)
	store := filepath.Join(root, "store")
	require.NoError(t, os.Mkdir(store, 0o755))
	target := filepath.Join(store, "cloud.yml")
	require.NoError(t, os.WriteFile(target, []byte("version: 1\n"), 0o644))
	dir := filepath.Join(root, "safedep")
	require.NoError(t, os.Mkdir(dir, 0o755))
	path := filepath.Join(dir, "cloud.yml")
	require.NoError(t, os.Symlink(target, path))

	for _, data := range []string{"version: 1\n", "version: 1\ncloud: {enabled: false}\n"} {
		_, err := WriteSystemFile(path, []byte(data))
		require.ErrorContains(t, err, "is a link")
		got, err := os.Readlink(path)
		require.NoError(t, err)
		assert.Equal(t, target, got)
		old, err := os.ReadFile(target)
		require.NoError(t, err)
		assert.Equal(t, "version: 1\n", string(old))
	}
}

// A user can create the folder before the installer does, and keep it open.
// A new owner does not close the handle of that user, so the folder moves
// aside and a new folder takes its place. The caller gets the new path of
// the old folder, so a person can look at it.
func TestPrepareSystemDirMovesAsideAFolderThatAUserOwns(t *testing.T) {
	requireRoot(t)
	fixAsideName(t)
	dir := filepath.Join(rootTempDir(t), "safedep")
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "planted.yml"), []byte("x"), 0o644))
	require.NoError(t, os.Chown(dir, 501, 20))

	res, err := PrepareSystemDir(dir)

	require.NoError(t, err)
	aside := dir + ".untrusted-20261211T135200Z-0badcafe"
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

// fixAsideName fixes the time and the random part of the name of a moved
// folder.
func fixAsideName(t *testing.T) {
	t.Helper()
	origNow, origSuffix := now, asideSuffix
	t.Cleanup(func() { now, asideSuffix = origNow, origSuffix })
	now = func() time.Time { return time.Date(2026, 12, 11, 14, 52, 0, 0, time.FixedZone("x", 3600)) }
	asideSuffix = func([4]byte) string { return "0badcafe" }
}

// stickyParent returns a folder that every account can write, with the
// sticky bit, as /tmp. In such a folder the owner of an entry can rename it
// or create a new entry, so the check of the parent does not stop it.
func stickyParent(t *testing.T) string {
	t.Helper()
	parent := filepath.Join(rootTempDir(t), "shared")
	require.NoError(t, os.Mkdir(parent, 0o755))
	require.NoError(t, os.Chmod(parent, 0o777|os.ModeSticky))
	return parent
}

// In a sticky parent another account can create the folder again after it
// moved aside. PrepareSystemDir must then refuse, and never make root the
// owner of the folder of that account.
func TestPrepareSystemDirRefusesAFolderThatComesBackAfterTheMove(t *testing.T) {
	requireRoot(t)
	dir := filepath.Join(stickyParent(t), "safedep")
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, os.Chown(dir, 501, 20))
	orig := afterMoveAside
	t.Cleanup(func() { afterMoveAside = orig })
	afterMoveAside = func() {
		require.NoError(t, os.Mkdir(dir, 0o700))
		require.NoError(t, os.Chmod(dir, 0o777))
		require.NoError(t, os.Chown(dir, 501, 20))
	}

	res, err := PrepareSystemDir(dir)

	assert.ErrorIs(t, err, ErrNotSystemControlled)
	assert.ErrorContains(t, err, "created "+dir+" again")
	assert.NotEmpty(t, res.MovedAside)
	uid, _, mode := ownerOf(t, dir)
	assert.Equal(t, uint32(501), uid, "the folder of the other account keeps its owner")
	assert.Equal(t, os.ModeDir|0o777, mode)
}

// Another account can create the name of the moved folder first. The move
// must not replace that entry. Each run uses a new random name, so the entry
// cannot block every run.
func TestPrepareSystemDirDoesNotReplaceAnEntryAtTheNewName(t *testing.T) {
	requireRoot(t)
	fixAsideName(t)
	dir := filepath.Join(stickyParent(t), "safedep")
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, os.Chown(dir, 501, 20))
	taken := dir + ".untrusted-20261211T135200Z-0badcafe"
	// An empty folder, which a plain rename of a folder replaces.
	require.NoError(t, os.Mkdir(taken, 0o755))

	_, err := PrepareSystemDir(dir)
	assert.ErrorIs(t, err, ErrNotSystemControlled)
	uid, _, _ := ownerOf(t, taken)
	assert.Equal(t, uint32(0), uid, "the entry at the new name stays")
	uid, _, _ = ownerOf(t, dir)
	assert.Equal(t, uint32(501), uid, "nothing changed")

	asideSuffix = func(b [4]byte) string { return hex.EncodeToString(b[:]) }
	res, err := PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.NotEqual(t, taken, res.MovedAside)
	assert.True(t, strings.HasPrefix(res.MovedAside, dir+".untrusted-20261211T135200Z-"), res.MovedAside)
}

// A folder that root owns but that other accounts can write is repaired in
// place. The repair removes only write access, so a folder keeps its group
// and its other bits, such as the setgid bit or a private mode. A member of
// the group that loses the right to read stops reading the managed config.
func TestPrepareSystemDirRepairsAFolderThatRootOwns(t *testing.T) {
	requireRoot(t)
	root := rootTempDir(t)
	dir := filepath.Join(root, "safedep")
	require.NoError(t, os.Mkdir(dir, 0o700))
	// macOS clears the setgid bit on a change of group, so the group comes first.
	require.NoError(t, os.Chown(dir, 0, 20))
	require.NoError(t, os.Chmod(dir, 0o777|os.ModeSetgid))
	require.Error(t, requireSystemDir(dir))

	res, err := PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.Equal(t, Prepared{Changed: true}, res)
	uid, gid, mode := ownerOf(t, dir)
	assert.Equal(t, []any{uint32(0), uint32(20), os.ModeDir | os.ModeSetgid | 0o755}, []any{uid, gid, mode},
		"the members of the group keep their right to read")

	res, err = PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.Equal(t, Prepared{}, res, "a folder that passes stays as it is")

	private := filepath.Join(root, "private")
	require.NoError(t, os.Mkdir(private, 0o700))
	_, err = PrepareSystemDir(private)
	require.NoError(t, err)
	_, _, mode = ownerOf(t, private)
	assert.Equal(t, os.ModeDir|0o700, mode)
}

// A configuration tool can link the folder to a folder of the system that it
// owns. A move of the link would drop that policy without an error, so a link
// that root owns to a folder that passes the check is an error, and the link
// and its target stay as they are.
func TestPrepareSystemDirRefusesALinkThatRootOwnsToASystemFolder(t *testing.T) {
	requireRoot(t)
	root := rootTempDir(t)
	require.NoError(t, os.Chmod(root, 0o755))
	target := filepath.Join(root, "store")
	require.NoError(t, os.Mkdir(target, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(target, "config.yml"), []byte("paranoid: true\n"), 0o644))
	dir := filepath.Join(root, "safedep")
	require.NoError(t, os.Symlink(target, dir))

	res, err := PrepareSystemDir(dir)

	require.ErrorContains(t, err, "is a link to a system folder")
	assert.Equal(t, Prepared{}, res)
	got, err := os.Readlink(dir)
	require.NoError(t, err)
	assert.Equal(t, target, got)
	data, err := os.ReadFile(filepath.Join(target, "config.yml"))
	require.NoError(t, err)
	assert.Equal(t, "paranoid: true\n", string(data))
}

// Another account can create a file or a link at the path in a sticky
// parent before the setup runs. A refusal would block each setup until a
// person deletes the entry, so the entry moves aside. A link at the path can
// point at a folder of that account, so the move must rename the link and
// never change or write its target.
func TestPrepareSystemDirMovesAsideAFileOrALinkAtThePath(t *testing.T) {
	requireRoot(t)
	tests := []struct {
		name  string
		plant func(t *testing.T, path, target string)
	}{
		{name: "a file", plant: func(t *testing.T, path, _ string) {
			require.NoError(t, os.WriteFile(path, []byte("x"), 0o644))
			require.NoError(t, os.Lchown(path, 501, 20))
		}},
		{name: "a link to a folder of the user", plant: func(t *testing.T, path, target string) {
			require.NoError(t, os.Symlink(target, path))
			require.NoError(t, os.Lchown(path, 501, 20))
		}},
		{name: "a link that root owns", plant: func(t *testing.T, path, target string) {
			require.NoError(t, os.Symlink(target, path))
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fixAsideName(t)
			parent := stickyParent(t)
			target := filepath.Join(parent, "target")
			require.NoError(t, os.Mkdir(target, 0o700))
			require.NoError(t, os.Chmod(target, 0o777))
			require.NoError(t, os.Chown(target, 501, 20))
			dir := filepath.Join(parent, "safedep")
			tc.plant(t, dir, target)
			planted, err := os.Lstat(dir)
			require.NoError(t, err)

			res, err := PrepareSystemDir(dir)

			require.NoError(t, err)
			aside := dir + ".untrusted-20261211T135200Z-0badcafe"
			assert.Equal(t, Prepared{Changed: true, MovedAside: aside}, res)
			uid, gid, mode := ownerOf(t, dir)
			assert.Equal(t, []any{uint32(0), uint32(0), os.ModeDir | 0o755}, []any{uid, gid, mode})
			moved, err := os.Lstat(aside)
			require.NoError(t, err)
			assert.True(t, os.SameFile(planted, moved), "the planted entry moved")
			uid, _, mode = ownerOf(t, target)
			assert.Equal(t, []any{uint32(501), os.ModeDir | 0o777}, []any{uid, mode}, "the target keeps its owner and mode")

			_, err = WriteSystemFile(filepath.Join(dir, "cloud.yml"), []byte("version: 1\n"))
			require.NoError(t, err)
			assert.NoFileExists(t, filepath.Join(target, "cloud.yml"), "the write does not go through the link")
		})
	}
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

// A system with no rename that refuses to replace an entry moves a folder
// aside with renameIfAbsent. It must never replace an entry that another
// account put at the target, and a failure must name its cause.
func TestRenameIfAbsentRenamesOnlyToAnAbsentTarget(t *testing.T) {
	dir := t.TempDir()
	from := filepath.Join(dir, "safedep")
	require.NoError(t, os.Mkdir(from, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(from, "planted.yml"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0o644))
	taken := filepath.Join(dir, "taken")
	require.NoError(t, os.Mkdir(taken, 0o755))

	err := renameIfAbsent(from, taken)
	require.ErrorIs(t, err, fs.ErrExist)
	assert.FileExists(t, filepath.Join(from, "planted.yml"))

	err = renameIfAbsent(from, filepath.Join(dir, "file", "aside"))
	require.ErrorIs(t, err, syscall.ENOTDIR, "the error keeps its cause")
	assert.FileExists(t, filepath.Join(from, "planted.yml"))

	aside := filepath.Join(dir, "aside")
	require.NoError(t, renameIfAbsent(from, aside))
	assert.FileExists(t, filepath.Join(aside, "planted.yml"))
	assert.NoDirExists(t, from)

	// A file or a link at the path moves aside too. A rename does not
	// replace a folder with a file, so the empty entry at the target has
	// the kind of the entry that moves.
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(aside, link))
	err = renameIfAbsent(link, taken)
	require.ErrorIs(t, err, fs.ErrExist)
	movedLink := filepath.Join(dir, "link-aside")
	require.NoError(t, renameIfAbsent(link, movedLink))
	got, err := os.Readlink(movedLink)
	require.NoError(t, err)
	assert.Equal(t, aside, got, "the link moved, not its target")
	assert.DirExists(t, aside)

	movedFile := filepath.Join(dir, "file-aside")
	require.NoError(t, renameIfAbsent(filepath.Join(dir, "file"), movedFile))
	assert.FileExists(t, movedFile)
	assert.NoFileExists(t, filepath.Join(dir, "file"))
}
