package safefile

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create a symlink: %v", err)
	}
}

func tempFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), TempPrefix) {
			names = append(names, e.Name())
		}
	}
	return names
}

// Another user can plant a link at the path of a cache or a credential file.
// A write through the link would overwrite the file that it points at, so the
// write must replace the link and leave its target as it was.
func TestWriteFileReplacesALinkAndNotItsTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "victim")
	require.NoError(t, os.WriteFile(target, []byte("keep"), 0o600))
	path := filepath.Join(dir, "state.json")
	symlink(t, target, path)

	require.NoError(t, WriteFile(path, []byte("new"), 0o600))

	got, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "keep", string(got))
	info, err := os.Lstat(path)
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular())
	got, err = os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "new", string(got))
	assert.Empty(t, tempFiles(t, dir))
}

// A cache that several users read needs the mode that the caller asks for,
// not the 0600 of a temporary file.
func TestWriteFileSetsTheMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix mode bits")
	}
	path := filepath.Join(t.TempDir(), "policy.yml")

	require.NoError(t, WriteFile(path, []byte("x"), 0o644))

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), info.Mode().Perm())
}

// A file system allows a name of 255 bytes. The temporary name must fit in
// the same limit, or the write of a valid target fails.
func TestWriteFileReplacesATargetWithALongName(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, strings.Repeat("a", 255))

	require.NoError(t, WriteFile(path, []byte("x"), 0o600))

	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "x", string(got))
	assert.Empty(t, tempFiles(t, dir))
}

// An installer checks the digest of the bytes that it copied. A failed check
// must keep the working file in place and leave no temporary file.
func TestWriteFileFromKeepsTheOldFileWhenTheCheckFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pmg")
	require.NoError(t, os.WriteFile(path, []byte("v1"), 0o700))
	errChanged := errors.New("the source changed")

	err := WriteFileFrom(path, strings.NewReader("v2"), 0o700, func() error { return errChanged })

	require.ErrorIs(t, err, errChanged)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "v1", string(got))
	assert.Empty(t, tempFiles(t, dir))
}

// A read or a digest through a planted link would report the content of a
// file that the tool does not own.
func TestReadRegularAndSHA256RefuseALink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	require.NoError(t, os.WriteFile(target, []byte("data"), 0o600))
	link := filepath.Join(dir, "link")
	symlink(t, target, link)

	_, err := ReadRegular(link)
	var unsafe *UnsafeFileError
	assert.ErrorAs(t, err, &unsafe)
	_, err = SHA256(link)
	assert.ErrorAs(t, err, &unsafe)

	data, err := ReadRegular(target)
	require.NoError(t, err)
	assert.Equal(t, "data", string(data))
	sum := sha256.Sum256([]byte("data"))
	digest, err := SHA256(target)
	require.NoError(t, err)
	assert.Equal(t, hex.EncodeToString(sum[:]), digest)
}

// A cache folder holds credentials and binaries. A new folder must be private,
// an existing folder keeps the mode that its owner chose, and a link in its
// place is refused so a later write cannot go through it.
func TestMkdirPrivate(t *testing.T) {
	base := t.TempDir()

	path := filepath.Join(base, "a", "b")
	created, err := MkdirPrivate(path)
	require.NoError(t, err)
	assert.True(t, created)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	}

	created, err = MkdirPrivate(path)
	require.NoError(t, err)
	assert.False(t, created)

	file := filepath.Join(base, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	_, err = MkdirPrivate(file)
	var unsafe *UnsafeFileError
	assert.ErrorAs(t, err, &unsafe)

	link := filepath.Join(base, "link")
	symlink(t, t.TempDir(), link)
	_, err = MkdirPrivate(link)
	assert.ErrorAs(t, err, &unsafe)
	_, err = MkdirPrivate(link + string(filepath.Separator))
	assert.ErrorAs(t, err, &unsafe)

	// An empty path from a config with no value must not name the working
	// folder.
	created, err = MkdirPrivate("")
	assert.ErrorContains(t, err, "the folder path is empty")
	assert.False(t, created)
}

// A caller removes only the paths inside its own folder. A path that climbs
// out with ".." must not count as inside.
func TestWithin(t *testing.T) {
	root := filepath.Join(string(filepath.Separator)+"cache", "tools")
	cases := []struct {
		path string
		want bool
	}{
		{root, true},
		{filepath.Join(root, "pmg", "1.0.0"), true},
		{filepath.Join(root, "..", "tools", "pmg"), true},
		{filepath.Join(root, ".."), false},
		{filepath.Join(root, "..", "other"), false},
		{filepath.Join(root, "..", "tools..", "x"), false},
		{filepath.Join(root, "..x"), true},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			assert.Equal(t, tc.want, Within(root, tc.path))
		})
	}
}

// An uninstall removes the link that it made, never the file that the link
// points at, and a missing entry is already done.
func TestRemoveInRemovesTheLinkAndNotItsTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "pmg")
	require.NoError(t, os.WriteFile(target, []byte("bin"), 0o700))
	link := filepath.Join(dir, "pmg")
	symlink(t, target, link)

	removed, err := RemoveIn(dir, link)
	require.NoError(t, err)
	assert.True(t, removed)
	_, err = os.Lstat(link)
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, err = os.Stat(target)
	assert.NoError(t, err)

	removed, err = RemoveIn(dir, link)
	require.NoError(t, err)
	assert.False(t, removed)

	removed, err = RemoveIn(filepath.Join(dir, "absent"), filepath.Join(dir, "absent", "x"))
	require.NoError(t, err)
	assert.False(t, removed)
}

// A folder inside dir can turn into a link to another folder after the caller
// checked it. The removal must then fail and keep the file outside dir.
func TestRemoveInRefusesAPathThroughALinkedFolder(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	victim := filepath.Join(outside, "pmg")
	require.NoError(t, os.WriteFile(victim, []byte("bin"), 0o700))
	symlink(t, outside, filepath.Join(dir, "1.0.0"))

	removed, err := RemoveIn(dir, filepath.Join(dir, "1.0.0", "pmg"))

	assert.Error(t, err)
	assert.False(t, removed)
	_, err = os.Stat(victim)
	assert.NoError(t, err)
}
