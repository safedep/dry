package systemtrust

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// programDataSDDL is the default descriptor of C:\ProgramData. CO is the
// creator owner. 0x116 is FILE_WRITE_DATA, FILE_APPEND_DATA, FILE_WRITE_EA
// and FILE_WRITE_ATTRIBUTES: every user can create a file or a folder in it.
const programDataSDDL = "O:SYD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICIIO;FA;;;CO)(A;OICI;0x1200a9;;;BU)(A;CI;0x116;;;BU)"

// The owner and DACL rule runs on descriptors built from SDDL, so every case
// runs without elevation. BA is Administrators, SY is SYSTEM, BU is Users, WD
// is Everyone. FA is full access, FW write, SD delete, WD change the DACL,
// 0x1200a9 read and execute, 0x40 delete an entry of a folder. A is allow, D
// is deny, XA a conditional allow. ID marks an inherited entry, OICIIO an
// inherit-only entry.
//
// The file and its folder take the write rule. The folder above takes the
// replace rule, which accepts %ProgramData%.
func TestValidateAdministrativeControl(t *testing.T) {
	tests := []struct {
		name       string
		sddl       string
		wantErr    string // for the write rule
		replaceErr string // for the replace rule
	}{
		{name: "Administrators own, Users read and execute", sddl: "O:BAD:(A;;FA;;;BA)(A;;FA;;;SY)(A;;0x1200a9;;;BU)"},
		{name: "SYSTEM owns, inherited entries as an MDM copy has", sddl: "O:SYD:(A;ID;FA;;;SY)(A;ID;FA;;;BA)(A;ID;0x1200a9;;;BU)"},
		{name: "a deny entry takes nothing away from the rule", sddl: "O:BAD:(D;;FW;;;BU)(A;;FA;;;BA)"},
		{name: "an inherit-only entry does not apply to the file", sddl: "O:BAD:(A;;FA;;;BA)(A;OICIIO;FW;;;BU)"},
		{name: "Users own", sddl: "O:BUD:(A;;FA;;;BA)", wantErr: `owned by BUILTIN\Users, not by a system account`, replaceErr: "not by a system account"},
		{name: "a domain account owns", sddl: "O:S-1-5-21-1-2-3-1001D:(A;;FA;;;BA)", wantErr: "not by a system account", replaceErr: "not by a system account"},
		{name: "no owner", sddl: "D:(A;;FA;;;BA)", wantErr: "has no owner", replaceErr: "has no owner"},
		{name: "Users may write", sddl: "O:BAD:(A;;FA;;;BA)(A;;FW;;;BU)", wantErr: `lets BUILTIN\Users change or delete it`},
		{name: "Users have generic write", sddl: "O:BAD:(A;;FA;;;BA)(A;;GW;;;BU)", wantErr: "change or delete it", replaceErr: "change or delete it"},
		{name: "Everyone may delete", sddl: "O:BAD:(A;;FA;;;BA)(A;;SD;;;WD)", wantErr: "lets Everyone change or delete it", replaceErr: "lets Everyone change or delete it"},
		{name: "a domain group may change the DACL", sddl: "O:BAD:(A;;FA;;;BA)(A;;WD;;;S-1-5-21-1-2-3-1105)", wantErr: "change or delete it", replaceErr: "change or delete it"},
		{name: "Users may delete an entry of the folder", sddl: "O:BAD:(A;;FA;;;BA)(A;;0x40;;;BU)", wantErr: "change or delete it", replaceErr: "change or delete it"},
		{name: "every user may create an entry, as in ProgramData", sddl: programDataSDDL, wantErr: `lets BUILTIN\Users change or delete it`},
		{name: "no DACL", sddl: "O:BA", wantErr: "has no DACL", replaceErr: "has no DACL"},
		{name: "an entry that the check does not evaluate", sddl: `O:BAD:(A;;FA;;;BA)(XA;;FW;;;BU;(Member_of {SID(BA)}))`, wantErr: "does not evaluate", replaceErr: "does not evaluate"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sd, err := windows.SecurityDescriptorFromString(tt.sddl)
			require.NoError(t, err)

			for _, rule := range []struct {
				rights  windows.ACCESS_MASK
				wantErr string
			}{{writeRights, tt.wantErr}, {replaceRights, tt.replaceErr}} {
				err = validateAdministrativeControl(sd, `C:\ProgramData\safedep\cloud.yml`, rule.rights)
				if rule.wantErr == "" {
					assert.NoError(t, err)
					continue
				}
				assert.ErrorIs(t, err, ErrNotSystemControlled)
				assert.ErrorContains(t, err, rule.wantErr)
			}
		})
	}
}

// A file that a test creates carries the descriptor that it inherits from the
// temp folder of the user. A file that a standard user plants in
// %ProgramData% looks the same.
func TestRequireManagedFileRejectsAFileOfTheUser(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "safedep")
	require.NoError(t, os.Mkdir(dir, 0o755))
	file := filepath.Join(dir, "cloud.yml")
	require.NoError(t, os.WriteFile(file, []byte("version: 1\n"), 0o644))

	err := RequireManagedFile(file)
	assert.ErrorIs(t, err, ErrNotSystemControlled)
	assert.Contains(t, Remedy(file, err), "Make Administrators the owner")
}

// A junction needs no privilege. A user can put one at the managed path to
// point the check at a folder that an administrator controls.
func TestRequireManagedFileRefusesAJunction(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	require.NoError(t, os.Mkdir(target, 0o755))
	link := filepath.Join(base, "link")
	require.NoError(t, exec.Command("cmd", "/c", "mklink", "/J", link, target).Run())

	err := requireSystemControlled(link)
	assert.ErrorIs(t, err, ErrNotSystemControlled)
	assert.ErrorContains(t, err, "is a link or a junction")
}

// lockedFolderSDDL is the descriptor that an installer gives to
// %ProgramData%\safedep. Administrators own it, SYSTEM and Administrators
// have full control, Users read, and P stops the inheritance from
// %ProgramData%.
const lockedFolderSDDL = "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)"

// The folder above the folder of the file is %ProgramData%, where every
// user can create an entry. A tree that an installer locks must pass, or no
// Windows machine is managed. The same tree must fail when every user can
// create a file in the folder of the managed file, or a user can plant it.
// The test sets Administrators as the owner, which needs an elevated
// process. The Windows runner of the CI runs elevated.
func TestRequireManagedFileOnALockedTreeUnderProgramData(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("the test sets Administrators as the owner of a file, which needs an elevated process")
	}
	programData := filepath.Join(t.TempDir(), "ProgramData")
	dir := filepath.Join(programData, "safedep")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	file := filepath.Join(dir, "cloud.yml")
	require.NoError(t, os.WriteFile(file, []byte("version: 1\n"), 0o644))
	applySDDL(t, file, "O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x1200a9;;;BU)")
	applySDDL(t, dir, lockedFolderSDDL)
	// The owner of the real %ProgramData% is SYSTEM. A process needs
	// SeRestorePrivilege to set SYSTEM, so the test uses Administrators.
	applySDDL(t, programData, "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICIIO;FA;;;CO)(A;OICI;0x1200a9;;;BU)(A;CI;0x116;;;BU)")

	require.NoError(t, RequireManagedFile(file))

	applySDDL(t, dir, lockedFolderSDDL+"(A;CI;0x116;;;BU)")
	err := RequireManagedFile(file)
	assert.ErrorIs(t, err, ErrNotSystemControlled)
	assert.ErrorContains(t, err, `safedep lets BUILTIN\Users change or delete it`)
}

func applySDDL(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	require.NoError(t, err)
	owner, _, err := sd.Owner()
	require.NoError(t, err)
	dacl, _, err := sd.DACL()
	require.NoError(t, err)
	control, _, err := sd.Control()
	require.NoError(t, err)
	// A DACL with no P flag takes the inheritable entries of the parent.
	var inherit windows.SECURITY_INFORMATION = windows.UNPROTECTED_DACL_SECURITY_INFORMATION
	if control&windows.SE_DACL_PROTECTED != 0 {
		inherit = windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	require.NoError(t, windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|inherit,
		owner, nil, dacl, nil))
}

// An MSI installs a tool under Program Files, where TrustedInstaller owns the
// folder and has full control of each folder below it. The binary check must
// accept that layout, or a tool from the MSI shows an update notice that
// tells the user to replace a file that IT owns. A managed file in the same
// place still fails, and a folder that Users can write fails both checks.
func TestRequireSystemBinaryAcceptsAToolUnderProgramFiles(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("the test creates a folder in Program Files, which needs an elevated process")
	}
	programFiles := os.Getenv("ProgramFiles")
	require.NotEmpty(t, programFiles)
	dir, err := os.MkdirTemp(programFiles, "safedep-systemtrust-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	tool := filepath.Join(dir, "tool.exe")
	require.NoError(t, os.WriteFile(tool, []byte("tool"), 0o755))

	require.NoError(t, RequireSystemBinary(tool))
	err = RequireManagedFile(tool)
	assert.ErrorIs(t, err, ErrNotSystemControlled, "TrustedInstaller is not the account of IT")

	applySDDL(t, dir, "O:BAD:(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1301bf;;;BU)")
	err = RequireSystemBinary(tool)
	assert.ErrorIs(t, err, ErrNotSystemControlled)
	assert.ErrorContains(t, err, `lets BUILTIN\Users change or delete it`)
}
