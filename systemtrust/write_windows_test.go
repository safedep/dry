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

	changed, err := PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.True(t, changed)
	require.NoError(t, requireSystemDir(dir))

	changed, err = PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.False(t, changed)
}
