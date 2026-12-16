package systemtrust

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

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

	// A file that Users cannot read stops every tool that runs as a user,
	// so the same bytes with that DACL are written again.
	applySDDL(t, path, "O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)")
	changed, err = WriteSystemFile(path, []byte("version: 1\n"))
	require.NoError(t, err)
	assert.True(t, changed, "a file that Users cannot read is written again")
	changed, err = WriteSystemFile(path, []byte("version: 1\n"))
	require.NoError(t, err)
	assert.False(t, changed, "the written file lets Users read it")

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

	// A folder that only SYSTEM and Administrators can open passes the check,
	// but a tool that runs as a user cannot read the managed file in it and
	// uses the config of the user. The setup adds the read entry of Users
	// and keeps the other entries.
	applySDDL(t, dir, "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FR;;;S-1-5-32-551)")
	res, err = PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.Equal(t, Prepared{Changed: true}, res)
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	require.NoError(t, err)
	assert.True(t, usersCanRead(sd, dir))
	control, _, err := sd.Control()
	require.NoError(t, err)
	assert.NotZero(t, control&windows.SE_DACL_PROTECTED, "the DACL stays protected")
	assert.Contains(t, sd.String(), "(A;OICI;FR;;;BO)", "the other entries stay")
	res, err = PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.Equal(t, Prepared{}, res)

	// A deny entry for another account does not stop Users, so the folder
	// stays as it is.
	applySDDL(t, dir, "O:BAD:P(D;;FW;;;BG)"+lockedFolderSDDL[len("O:BAD:P"):])
	res, err = PrepareSystemDir(dir)
	require.NoError(t, err)
	assert.Equal(t, Prepared{}, res)

	// A deny entry that stops Users is an error, and the DACL stays.
	denied := "O:BAD:P(D;;FR;;;BU)" + lockedFolderSDDL[len("O:BAD:P"):]
	applySDDL(t, dir, denied)
	before, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	require.NoError(t, err)
	_, err = PrepareSystemDir(dir)
	require.ErrorIs(t, err, ErrNotSystemControlled)
	after, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	require.NoError(t, err)
	assert.Equal(t, before.String(), after.String())
	applySDDL(t, dir, lockedFolderSDDL)

	// A program that holds the folder open without FILE_SHARE_DELETE does
	// not stop the check of a folder that needs no move.
	held, err := windows.CreateFile(windows.StringToUTF16Ptr(dir), windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	require.NoError(t, err)
	res, err = PrepareSystemDir(dir)
	require.NoError(t, windows.CloseHandle(held))
	require.NoError(t, err)
	assert.Equal(t, Prepared{}, res)
}

// %ProgramData% lets every user create a file, a junction or a link at the
// path before the setup runs. A refusal would block each setup until an
// administrator deletes the entry, so the entry moves aside. A junction needs
// no privilege and can point at a folder of the user, so the move must rename
// the junction and never change or write its target.
func TestPrepareSystemDirMovesAsideAFileOrAJunctionAtThePath(t *testing.T) {
	tests := []struct {
		name  string
		plant func(t *testing.T, path, target string)
	}{
		{name: "a file", plant: func(t *testing.T, path, _ string) {
			require.NoError(t, os.WriteFile(path, []byte("x"), 0o644))
		}},
		{name: "a junction", plant: func(t *testing.T, path, target string) {
			require.NoError(t, exec.Command("cmd", "/c", "mklink", "/J", path, target).Run())
		}},
		{name: "a link to a folder", plant: func(t *testing.T, path, target string) {
			require.NoError(t, os.Symlink(target, path))
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origNow, origSuffix := now, asideSuffix
			t.Cleanup(func() { now, asideSuffix = origNow, origSuffix })
			now = func() time.Time { return time.Date(2026, 12, 11, 14, 52, 0, 0, time.UTC) }
			asideSuffix = func([4]byte) string { return "0badcafe" }
			programData := fakeProgramData(t)
			target := filepath.Join(programData, "target")
			require.NoError(t, os.Mkdir(target, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(target, "cloud.yml"), []byte("x"), 0o644))
			dir := filepath.Join(programData, "safedep")
			tc.plant(t, dir, target)

			res, err := PrepareSystemDir(dir)

			require.NoError(t, err)
			aside := dir + ".untrusted-20261211T145200Z-0badcafe"
			assert.Equal(t, Prepared{Changed: true, MovedAside: aside}, res)
			require.NoError(t, requireSystemDir(dir), "a new folder, not a reparse point, is at the path")
			assert.NoFileExists(t, filepath.Join(dir, "cloud.yml"))
			_, err = os.Lstat(aside)
			require.NoError(t, err, "the planted entry moved")
			got, err := os.ReadFile(filepath.Join(target, "cloud.yml"))
			require.NoError(t, err)
			assert.Equal(t, "x", string(got), "the target keeps its file")

			_, err = WriteSystemFile(filepath.Join(dir, "cloud.yml"), []byte("version: 1\n"))
			require.NoError(t, err)
			got, err = os.ReadFile(filepath.Join(target, "cloud.yml"))
			require.NoError(t, err)
			assert.Equal(t, "x", string(got), "the write does not go through the junction")
		})
	}
}

// Every folder that fails the check moves aside, also one that
// Administrators own. A new DACL in place would apply to the files in the
// folder and strip the inherited entries that let a user write them, so a
// file that the user wrote would look like a file of the system. pmg applies
// the same rule, so pmg and dry agree on one folder.
func TestPrepareSystemDirMovesAsideEachFolderThatFailsTheCheck(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	userSid := user.User.Sid.String()
	tests := []struct {
		name     string
		sddl     string
		inherits bool
	}{
		{name: "a user owns it", sddl: "O:" + userSid + "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + userSid + ")"},
		{name: "Administrators own it and it inherits the entry of ProgramData that lets Users create a file", sddl: "O:BAD:(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)", inherits: true},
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
			if tc.inherits {
				require.True(t, inheritsUsersWrite(t, dir), "the folder inherits the entry of the parent")
			}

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
// A standard user can create such a folder in %ProgramData% before the
// setup. If the setup stopped there, that user would block it until an
// administrator removed the folder by hand. The backup and restore
// privileges of the administrator open the folder, so it moves aside.
func TestPrepareSystemDirMovesAsideAFolderThatAdministratorsCannotOpen(t *testing.T) {
	origNow, origSuffix := now, asideSuffix
	t.Cleanup(func() { now, asideSuffix = origNow, origSuffix })
	now = func() time.Time { return time.Date(2026, 12, 11, 14, 52, 0, 0, time.UTC) }
	asideSuffix = func([4]byte) string { return "0badcafe" }
	dir := filepath.Join(fakeProgramData(t), "safedep")
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cloud.yml"), []byte("x"), 0o644))
	// Guests own the folder and only Guests have a right. Setting another
	// account as the owner needs SeRestorePrivilege for a moment.
	withPrivilege(t, "SeRestorePrivilege", func() {
		applySDDL(t, dir, "O:S-1-5-32-546D:P(A;OICI;FA;;;S-1-5-32-546)")
	})
	aside := dir + ".untrusted-20261211T145200Z-0badcafe"
	// The temp folder of the test must be able to delete the moved folder.
	t.Cleanup(func() {
		withPrivilege(t, "SeRestorePrivilege", func() { applySDDL(t, aside, "O:BAD:P(A;OICI;FA;;;BA)") })
	})

	res, err := PrepareSystemDir(dir)

	require.NoError(t, err)
	assert.Equal(t, Prepared{Changed: true, MovedAside: aside}, res)
	require.NoError(t, requireSystemDir(dir))
	assert.NoFileExists(t, filepath.Join(dir, "cloud.yml"))
}

// withPrivilege enables a privilege of the process while fn runs, and then
// gives the privilege its earlier state. AdjustTokenPrivileges succeeds with
// ERROR_NOT_ALL_ASSIGNED when the token lacks the privilege, so the helper
// reads the token to check that the privilege is on.
func withPrivilege(t *testing.T, name string, fn func()) {
	t.Helper()
	var token windows.Token
	require.NoError(t, windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token))
	defer func() { _ = token.Close() }()
	var luid windows.LUID
	require.NoError(t, windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr(name), &luid))
	tp := windows.Tokenprivileges{PrivilegeCount: 1}
	tp.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
	var prev windows.Tokenprivileges
	var n uint32
	require.NoError(t, windows.AdjustTokenPrivileges(token, false, &tp, uint32(unsafe.Sizeof(prev)), &prev, &n))
	if prev.PrivilegeCount > 0 {
		defer func() { require.NoError(t, windows.AdjustTokenPrivileges(token, false, &prev, 0, nil, nil)) }()
	}
	require.True(t, privilegeEnabled(t, token, luid), "the process holds %s", name)
	fn()
}

func privilegeEnabled(t *testing.T, token windows.Token, luid windows.LUID) bool {
	t.Helper()
	var n uint32
	err := windows.GetTokenInformation(token, windows.TokenPrivileges, nil, 0, &n)
	require.ErrorIs(t, err, windows.ERROR_INSUFFICIENT_BUFFER)
	// A []uint64 keeps the buffer aligned for the LUID fields.
	buf := make([]uint64, (n+7)/8)
	require.NoError(t, windows.GetTokenInformation(token, windows.TokenPrivileges, (*byte)(unsafe.Pointer(&buf[0])), uint32(len(buf)*8), &n))
	for _, p := range (*windows.Tokenprivileges)(unsafe.Pointer(&buf[0])).AllPrivileges() {
		if p.Luid == luid {
			return p.Attributes&windows.SE_PRIVILEGE_ENABLED != 0
		}
	}
	return false
}

// inheritsUsersWrite reports whether the DACL of path has an inherited entry
// that lets Users write.
func inheritsUsersWrite(t *testing.T, path string) bool {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	require.NoError(t, err)
	entries, err := daclEntries(sd, path)
	require.NoError(t, err)
	for _, ace := range entries {
		if ace.Header.AceFlags&windows.INHERITED_ACE != 0 && ace.Mask&writeRights != 0 &&
			aceSid(ace).IsWellKnown(windows.WinBuiltinUsersSid) {
			return true
		}
	}
	return false
}

// Windows reads the entries of a DACL in order, explicit before inherited. An
// explicit read entry of Users wins over an inherited deny entry, so such a
// folder needs no change and no error. An explicit deny entry wins over the
// read entry that the setup adds, so the setup stops before it changes the
// DACL.
func TestUsersCanReadFollowsTheOrderOfTheEntries(t *testing.T) {
	tests := []struct {
		name     string
		sddl     string
		canRead  bool
		denyStop bool
	}{
		{name: "explicit read before an inherited deny", sddl: "O:BAD:(A;;0x1200a9;;;BU)(D;ID;FR;;;BU)", canRead: true},
		{name: "explicit deny before a read", sddl: "O:BAD:(D;;FR;;;BU)(A;;0x1200a9;;;BU)", denyStop: true},
		{name: "inherited deny and no read", sddl: "O:BAD:(A;;FA;;;BA)(D;ID;FR;;;BU)"},
		{name: "deny for Guests", sddl: "O:BAD:(D;;FW;;;BG)(A;;0x1200a9;;;BU)", canRead: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sd, err := windows.SecurityDescriptorFromString(tc.sddl)
			require.NoError(t, err)
			assert.Equal(t, tc.canRead, usersCanRead(sd, "folder"))
			assert.Equal(t, tc.denyStop, hasDenyEntry(sd, "folder"))
		})
	}
}
