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

// A folder of the system is used as it is. A second run changes nothing.
func TestPrepareSystemDirKeepsAFolderThatPassesTheCheck(t *testing.T) {
	dir := filepath.Join(fakeProgramData(t), "safedep")
	require.NoError(t, os.Mkdir(dir, 0o755))
	applySDDL(t, dir, lockedFolderSDDL)

	res, err := PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.Equal(t, Prepared{}, res)

	file := filepath.Join(filepath.Dir(dir), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o644))
	_, err = PrepareSystemDir(file)
	assert.ErrorIs(t, err, ErrNotSystemControlled, "a file at the path is refused")
}

// Every folder that fails the check moves aside, also one that
// Administrators own. A new DACL in place would apply to the files in the
// folder and strip the inherited entries that let a user write them, so a
// file that the user wrote would look like a file of the system. pmg applies
// the same rule, so pmg and dry agree on one folder.
func TestPrepareSystemDirMovesAsideEachFolderThatFailsTheCheck(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	userSid := user.User.Sid.String()
	tests := []struct {
		name string
		sddl string
	}{
		{name: "a user owns it", sddl: "O:" + userSid + "D:(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + userSid + ")"},
		{name: "Administrators own it and it inherits the entry of ProgramData that lets Users create a file", sddl: "O:BAD:(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;CI;0x116;;;BU)"},
		{name: "Administrators own it and Users have full control", sddl: "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;BU)"},
		{name: "Administrators own it and Users may change the DACL", sddl: "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;;WD;;;BU)"},
		{name: "an inheritable entry lets Users write the files in it", sddl: "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OIIO;FW;;;BU)"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origNow, origSuffix := now, asideSuffix
			t.Cleanup(func() { now, asideSuffix = origNow, origSuffix })
			now = func() time.Time { return time.Date(2026, 12, 11, 14, 52, 0, 0, time.UTC) }
			asideSuffix = func([4]byte) string { return "0badcafe" }
			dir := filepath.Join(fakeProgramData(t), "safedep")
			require.NoError(t, os.Mkdir(dir, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "cloud.yml"), []byte("x"), 0o644))
			applySDDL(t, dir, tc.sddl)

			res, err := PrepareSystemDir(dir)

			require.NoError(t, err)
			assert.Equal(t, Prepared{Changed: true, MovedAside: dir + ".untrusted-20261211T145200Z-0badcafe"}, res)
			require.NoError(t, requireSystemDir(dir))
			assert.NoFileExists(t, filepath.Join(dir, "cloud.yml"))
			assert.FileExists(t, filepath.Join(res.MovedAside, "cloud.yml"))
		})
	}
}

// The folder of another account can refuse every right to Administrators.
// The setup cannot open it, so it must stop, change nothing, and name the
// commands that take the folder back. A setup that went on would write into a
// folder that another account controls.
func TestPrepareSystemDirRefusesAFolderThatAdministratorsCannotOpen(t *testing.T) {
	dir := filepath.Join(fakeProgramData(t), "safedep")
	require.NoError(t, os.Mkdir(dir, 0o755))
	// Guests own the folder and only Guests have a right. Setting another
	// account as the owner needs SeRestorePrivilege for a moment.
	withPrivilege(t, "SeRestorePrivilege", func() {
		applySDDL(t, dir, "O:S-1-5-32-546D:P(A;OICI;FA;;;S-1-5-32-546)")
	})

	// The temp folder of the test must be able to delete the folder.
	t.Cleanup(func() {
		withPrivilege(t, "SeRestorePrivilege", func() { applySDDL(t, dir, "O:BAD:P(A;OICI;FA;;;BA)") })
	})

	res, err := PrepareSystemDir(dir)

	require.ErrorIs(t, err, ErrNotSystemControlled)
	assert.Contains(t, err.Error(), "takeown")
	assert.Equal(t, Prepared{}, res)
	assert.DirExists(t, dir)
	matches, globErr := filepath.Glob(dir + ".untrusted-*")
	require.NoError(t, globErr)
	assert.Empty(t, matches, "nothing moved")
}

// withPrivilege enables a privilege of the process while fn runs.
func withPrivilege(t *testing.T, name string, fn func()) {
	t.Helper()
	var token windows.Token
	require.NoError(t, windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token))
	defer func() { _ = token.Close() }()
	var luid windows.LUID
	require.NoError(t, windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr(name), &luid))
	set := func(attr uint32) {
		tp := windows.Tokenprivileges{PrivilegeCount: 1}
		tp.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: attr}
		require.NoError(t, windows.AdjustTokenPrivileges(token, false, &tp, 0, nil, nil))
	}
	set(windows.SE_PRIVILEGE_ENABLED)
	defer set(0)
	fn()
}
