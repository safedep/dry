package systemtrust

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// fakeProgramData returns a folder with the descriptor of %ProgramData%, so
// that every user can create an entry in it. The owner is Administrators,
// because a process needs SeRestorePrivilege to set SYSTEM.
func fakeProgramData(t *testing.T) string {
	t.Helper()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("the test sets Administrators as the owner of a folder, which needs an elevated process")
	}
	root := filepath.Join(t.TempDir(), "ProgramData")
	require.NoError(t, os.Mkdir(root, 0o755))
	applySDDL(t, root, "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICIIO;FA;;;CO)(A;OICI;0x1200a9;;;BU)(A;CI;0x116;;;BU)")
	return root
}

// The CLI and pmg write the shared managed file with WriteSystemFile. On
// Windows the default owner of a file of an administrator can be the account,
// and %ProgramData% lets every user create a file. The result must still pass
// the check of every reader, and a second run must not touch the file.
func TestWriteSystemFileOnWindows(t *testing.T) {
	dir := filepath.Join(fakeProgramData(t), "safedep")
	path := filepath.Join(dir, "cloud.yml")

	changed, err := WriteSystemFile(path, []byte("version: 1\n"))
	require.NoError(t, err)
	assert.True(t, changed)
	require.NoError(t, RequireManagedFile(path))

	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, os.Chtimes(path, old, old))
	changed, err = WriteSystemFile(path, []byte("version: 1\n"))
	require.NoError(t, err)
	assert.False(t, changed)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, old, info.ModTime())

	changed, err = WriteSystemFile(path, []byte("version: 1\ncloud: {enabled: false}\n"))
	require.NoError(t, err)
	assert.True(t, changed)
}

// A standard user can create %ProgramData%\safedep before the installer does.
// The folder inherits the entry that lets every user create a file, and
// every reader refuses it. PrepareSystemDir must repair it.
func TestPrepareSystemDirRepairsAFolderThatInheritsTheEntryOfProgramData(t *testing.T) {
	dir := filepath.Join(fakeProgramData(t), "safedep")
	require.NoError(t, os.Mkdir(dir, 0o755))
	applySDDL(t, dir, "O:BAD:(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;CI;0x116;;;BU)")
	require.ErrorIs(t, requireSystemDir(dir), ErrNotSystemControlled)

	res, err := PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.Equal(t, Prepared{Changed: true}, res)
	require.NoError(t, requireSystemDir(dir))

	res, err = PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.Equal(t, Prepared{}, res)

	file := filepath.Join(filepath.Dir(dir), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o644))
	_, err = PrepareSystemDir(file)
	assert.ErrorIs(t, err, ErrNotSystemControlled, "a file at the path is refused")
}

// A user who creates %ProgramData%\safedep first owns it, and can hold a
// handle with the right to delete it or to change its DACL. A new owner does
// not take that handle away, so the folder moves aside and a new folder
// takes its place.
func TestPrepareSystemDirMovesAsideAFolderThatAUserOwnsOnWindows(t *testing.T) {
	root := fakeProgramData(t)
	orig := now
	t.Cleanup(func() { now = orig })
	now = func() time.Time { return time.Date(2026, 12, 11, 14, 52, 0, 0, time.UTC) }
	dir := filepath.Join(root, "safedep")
	require.NoError(t, os.Mkdir(dir, 0o755))
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	applySDDL(t, dir, "O:"+user.User.Sid.String()+"D:(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;"+user.User.Sid.String()+")")

	res, err := PrepareSystemDir(dir)

	require.NoError(t, err)
	assert.Equal(t, Prepared{Changed: true, MovedAside: dir + ".untrusted-20261211T145200Z"}, res)
	require.NoError(t, requireSystemDir(dir))
	assert.DirExists(t, res.MovedAside)
}
