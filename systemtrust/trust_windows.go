package systemtrust

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// writeRights let an account change, replace or remove an object, or, on a
// folder, remove or rename what is inside it. FILE_DELETE_CHILD is 0x40 in
// winnt.h, which x/sys does not carry:
// https://learn.microsoft.com/windows/win32/fileio/file-access-rights-constants
const writeRights = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA |
	windows.FILE_WRITE_ATTRIBUTES | 0x40 | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER |
	windows.GENERIC_WRITE | windows.GENERIC_ALL

// replaceRights let an account remove, rename or replace a folder or an
// entry in it, or take the folder over. They leave out the rights to create
// an entry: %ProgramData% gives every user FILE_WRITE_DATA and
// FILE_APPEND_DATA, so a user can add a folder to it but cannot replace the
// folder of an administrator.
const replaceRights = 0x40 | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER |
	windows.GENERIC_WRITE | windows.GENERIC_ALL

// requireSystemControlled checks path alone. RequireManagedFile also checks
// the two folders above the file, and %ProgramData% lets any user create a
// folder or a file. It does not check a folder higher up. With the default
// layout that folder is the root of the volume, whose owner and DACL differ
// between Windows versions and installs, so a fixed rule there can refuse a
// valid machine. A standard user cannot rename or delete %ProgramData% on a
// default install. The check reads the owner and the DACL through one
// handle that does not follow a link, so the check reads the object at path
// and not a target that a user chose.
//
// An administrator or MDM can create a managed file with inherited entries.
// The check accepts that file when only trusted accounts control it.
func requireSystemControlled(path string) error {
	return checkObject(path, writeRights, isAdministrativeSid)
}

// requireNoReplace checks the folder above the folder of a managed file. On a
// default install it is %ProgramData%, and every user can create an entry in
// it. The folder of the file must stay in place, so no other account may
// remove or rename an entry, or change the owner or the DACL.
func requireNoReplace(path string) error {
	return checkObject(path, replaceRights, isAdministrativeSid)
}

// requireSystemBinary checks the binary, its folder and the folder above
// with the rules of RequireManagedFile, and also accepts TrustedInstaller.
// TrustedInstaller owns Program Files and has full control of each folder
// below it, and a standard user cannot act as TrustedInstaller.
func requireSystemBinary(path string) error {
	dir := filepath.Dir(path)
	if err := checkObject(filepath.Dir(dir), replaceRights, isInstallerSid); err != nil {
		return err
	}
	if err := checkObject(dir, writeRights, isInstallerSid); err != nil {
		return err
	}
	if err := checkObject(path, writeRights, isInstallerSid); err != nil {
		return err
	}
	return requireRegularFile(path)
}

func checkObject(path string, rights windows.ACCESS_MASK, trusted func(*windows.SID) bool) error {
	handle, err := openNoFollow(path)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(handle) }()

	sd, err := securityOf(handle, path)
	if err != nil {
		return err
	}
	return validateControl(sd, path, rights, trusted)
}

func securityOf(handle windows.Handle, path string) (*windows.SECURITY_DESCRIPTOR, error) {
	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, fmt.Errorf("failed to read the security descriptor of %s: %w", path, err)
	}
	return sd, nil
}

// resolveSystemControlled checks path. The check refuses a link or a
// junction, so the resolved path is path.
func resolveSystemControlled(path string) (string, error) {
	return path, requireSystemControlled(path)
}

// The ACL check of requireSystemControlled already refuses a folder in which
// a standard user can create an entry.
func requireExclusiveSystemDir(string) error { return nil }

// openNoFollow opens path to read its security descriptor. It does not follow
// a link or a junction, and it refuses one. FILE_FLAG_OPEN_REPARSE_POINT
// opens the reparse point itself and not its target, and
// FILE_FLAG_BACKUP_SEMANTICS lets the call open a folder:
// https://learn.microsoft.com/windows/win32/api/fileapi/nf-fileapi-createfilew
func openNoFollow(path string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, fmt.Errorf("failed to open %s: %w", path, err)
	}
	handle, err := windows.CreateFile(name, windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, fmt.Errorf("failed to open %s: %w", path, err)
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		_ = windows.CloseHandle(handle)
		return 0, fmt.Errorf("failed to inspect %s: %w", path, err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = windows.CloseHandle(handle)
		return 0, notControlled("%s is a link or a junction, which the check does not follow", path)
	}
	return handle, nil
}

// validateAdministrativeControl requires Administrators or SYSTEM as the
// owner. No allow entry that applies to the object may give an account
// outside Administrators and SYSTEM one of rights. A deny entry only takes
// rights away, so the check skips it. An entry of a type that this code does
// not evaluate fails.
func validateAdministrativeControl(sd *windows.SECURITY_DESCRIPTOR, path string, rights windows.ACCESS_MASK) error {
	return validateControl(sd, path, rights, isAdministrativeSid)
}

func validateControl(sd *windows.SECURITY_DESCRIPTOR, path string, rights windows.ACCESS_MASK, trusted func(*windows.SID) bool) error {
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("failed to read the owner of %s: %w", path, err)
	}
	if owner == nil {
		return notControlled("%s has no owner", path)
	}
	if !trusted(owner) {
		return notControlled("%s is owned by %s, not by a system account", path, accountName(owner))
	}

	entries, err := daclEntries(sd, path)
	if err != nil {
		return err
	}
	for _, ace := range entries {
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		sid := aceSid(ace)
		if trusted(sid) || ace.Mask&rights == 0 {
			continue
		}
		return notControlled("%s lets %s change or delete it", path, accountName(sid))
	}
	return nil
}

// daclEntries returns the DACL entries. A missing DACL grants every account
// full access and fails. An entry of a type that this code does not evaluate,
// such as a callback or a conditional entry, fails, because a check that
// skips entries is no check. Types:
// https://learn.microsoft.com/windows/win32/api/winnt/ns-winnt-ace_header
func daclEntries(sd *windows.SECURITY_DESCRIPTOR, path string) ([]*windows.ACCESS_ALLOWED_ACE, error) {
	dacl, _, err := sd.DACL()
	if err != nil && !errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
		return nil, fmt.Errorf("failed to read the DACL of %s: %w", path, err)
	}
	if dacl == nil {
		return nil, notControlled("%s has no DACL, which gives every account full access", path)
	}
	entries := make([]*windows.ACCESS_ALLOWED_ACE, 0, dacl.AceCount)
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return nil, fmt.Errorf("failed to read DACL entry %d of %s: %w", i+1, path, err)
		}
		if t := ace.Header.AceType; t != windows.ACCESS_ALLOWED_ACE_TYPE && t != windows.ACCESS_DENIED_ACE_TYPE {
			return nil, notControlled("the DACL of %s has an entry of type %d, which the check does not evaluate", path, t)
		}
		entries = append(entries, ace)
	}
	return entries, nil
}

// An allow entry and a deny entry have one layout, and the SID follows the
// header:
// https://learn.microsoft.com/windows/win32/api/winnt/ns-winnt-access_allowed_ace
func aceSid(ace *windows.ACCESS_ALLOWED_ACE) *windows.SID {
	return (*windows.SID)(unsafe.Pointer(&ace.SidStart))
}

func isAdministrativeSid(sid *windows.SID) bool {
	return sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) || sid.IsWellKnown(windows.WinLocalSystemSid)
}

// trustedInstallerSid is NT SERVICE\TrustedInstaller. It is a service SID,
// which has no well-known type in x/sys. A SID that does not parse matches
// nothing, so the check then refuses the folder.
var trustedInstallerSid = sync.OnceValue(func() *windows.SID {
	sid, err := windows.StringToSid("S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464")
	if err != nil {
		return nil
	}
	return sid
})

func isInstallerSid(sid *windows.SID) bool {
	if isAdministrativeSid(sid) {
		return true
	}
	ti := trustedInstallerSid()
	return ti != nil && sid.Equals(ti)
}

func accountName(sid *windows.SID) string {
	account, domain, _, err := sid.LookupAccount("")
	if err != nil {
		return sid.String()
	}
	if domain == "" {
		return account
	}
	return domain + `\` + account
}
