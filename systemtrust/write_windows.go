package systemtrust

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/safedep/dry/log"
	"github.com/safedep/dry/safefile"
)

// systemDirSDDL is the descriptor of a system folder. The entries inherit to
// the files in it, and P stops the inheritance of the entry of %ProgramData%
// that lets every user create a file.
const systemDirSDDL = "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)"

// systemFileSDDL is the descriptor of a system file: SYSTEM and
// Administrators have full control, and Users can read.
const systemFileSDDL = "O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x1200a9;;;BU)"

func securityAttributes(sddl string) (*windows.SecurityAttributes, *windows.SECURITY_DESCRIPTOR, error) {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	return sa, sd, nil
}

// prepareSystemDir creates the folder with its descriptor in one call, so no
// other account can create a file in it before the DACL applies.
//
// An existing folder is used as it is only when it passes the check of a
// system folder. Every other folder moves aside, also one that
// Administrators own. A change of the DACL in place applies the protected
// descriptor to the entries in the folder too, and strips the inherited
// entries that let another account write them. A file that such an account
// wrote then looks like a file of the system.
//
// A file, a link or a junction at path moves aside too. %ProgramData% lets
// every user create one, so a refusal would let a user block each setup
// until an administrator deletes it.
func prepareSystemDir(path string) (Prepared, error) {
	if err := requireNoReplace(filepath.Dir(path)); err != nil {
		return Prepared{}, err
	}
	sa, _, err := securityAttributes(systemDirSDDL)
	if err != nil {
		return Prepared{}, err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return Prepared{}, err
	}
	err = windows.CreateDirectory(name, sa)
	if err == nil {
		return Prepared{Changed: true}, nil
	}
	if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return Prepared{}, fmt.Errorf("systemtrust: failed to create %s: %w", path, err)
	}

	// The folder of another account can refuse READ_CONTROL to
	// Administrators. DELETE comes from the right of Administrators to
	// delete an entry of the folder above, so the folder can still move. A
	// folder that refuses every right to Administrators cannot be opened
	// that way, because CreateFile also asks for SYNCHRONIZE. The backup and
	// restore privileges of an administrator then open it, so the folder
	// still moves aside. Without them, the setup stops and names the
	// commands that remove the folder. A program that holds the folder open
	// without FILE_SHARE_DELETE refuses DELETE. A folder that passes the
	// check needs no move, so the check reads it without DELETE.
	readable, movable := true, true
	handle, err := openFolderNoFollow(name, windows.READ_CONTROL|windows.DELETE|windows.FILE_READ_ATTRIBUTES)
	switch {
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		readable = false
		handle, err = openFolderNoFollow(name, windows.DELETE|windows.FILE_READ_ATTRIBUTES)
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			readable = true
			err = withBackupAndRestorePrivileges(func() error {
				var openErr error
				handle, openErr = openFolderNoFollow(name, windows.READ_CONTROL|windows.DELETE|windows.FILE_READ_ATTRIBUTES)
				return openErr
			})
		}
	case errors.Is(err, windows.ERROR_SHARING_VIOLATION):
		movable = false
		handle, err = openFolderNoFollow(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES)
	}
	if err != nil {
		return Prepared{}, fmt.Errorf("%w: %s is not safe from other accounts, and this process cannot open it to move it aside. "+
			"As an administrator, run takeown /f %q /r /d y and then rmdir /s /q %q, then run the setup again: %w",
			ErrNotSystemControlled, path, path, path, err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return Prepared{}, fmt.Errorf("systemtrust: failed to inspect %s: %w", path, err)
	}
	// The handle opened the entry at path and not the target of a link or a
	// junction, so the rename moves that entry and never its target.
	folder := info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 &&
		info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	if folder && readable {
		current, err := securityOf(handle, path)
		if err != nil {
			return Prepared{}, err
		}
		if requireDirectoryControl(current, path) == nil {
			return letUsersRead(handle, name, path, current)
		}
	}
	if !movable {
		return Prepared{}, moveAsideError(path, windows.ERROR_SHARING_VIOLATION)
	}
	return moveAsideAndCreate(handle, path, name, sa)
}

func openFolderNoFollow(name *uint16, access uint32) (windows.Handle, error) {
	return windows.CreateFile(name, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
}

// requireDirectoryControl is the check of a system folder. The folder passes
// the check of a managed file: Administrators or SYSTEM own it, and no allow
// entry gives another account a right to write, delete or change it. No
// inheritable entry gives such a right to the entries in it either, so a new
// file cannot inherit it. CREATOR OWNER stands for the account that creates
// an entry, and only Administrators and SYSTEM can create one there. pmg
// applies the same rule to its folders.
func requireDirectoryControl(sd *windows.SECURITY_DESCRIPTOR, path string) error {
	if err := validateAdministrativeControl(sd, path, writeRights); err != nil {
		return err
	}
	entries, err := daclEntries(sd, path)
	if err != nil {
		return err
	}
	for _, ace := range entries {
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0 {
			continue
		}
		sid := aceSid(ace)
		if isAdministrativeSid(sid) || sid.IsWellKnown(windows.WinCreatorOwnerSid) || ace.Mask&writeRights == 0 {
			continue
		}
		return notControlled("%s lets %s write or delete the entries in it", path, accountName(sid))
	}
	return nil
}

// moveAsideAndCreate renames the entry through its handle, so the rename
// moves the object that the check read, and then creates a new folder. An
// account can hold a handle to the old folder that keeps a right to delete it
// or to change its DACL, and a new DACL does not take that handle away.
func moveAsideAndCreate(handle windows.Handle, path string, name *uint16, sa *windows.SecurityAttributes) (Prepared, error) {
	aside, err := asidePath(path)
	if err != nil {
		return Prepared{}, err
	}
	if err := renameByHandle(handle, aside); err != nil {
		return Prepared{}, moveAsideError(path, err)
	}
	if err := windows.CreateDirectory(name, sa); err != nil {
		return Prepared{Changed: true, MovedAside: aside},
			fmt.Errorf("%w: %s moved to %s, but the new folder cannot be created: %w", ErrNotSystemControlled, path, aside, err)
	}
	log.Warnf("systemtrust: %s was not safe from other accounts, so it moved to %s", path, aside)
	return Prepared{Changed: true, MovedAside: aside}, nil
}

// renameByHandle renames the object of handle to the absolute path to,
// with FILE_RENAME_INFO. It does not replace an entry at to:
// https://learn.microsoft.com/windows/win32/api/winbase/ns-winbase-file_rename_info
func renameByHandle(handle windows.Handle, to string) error {
	target, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	type renameInfo struct {
		Flags          uint32
		RootDirectory  windows.Handle
		FileNameLength uint32
		FileName       [1]uint16
	}
	nameBytes := (len(target) - 1) * 2
	size := int(unsafe.Offsetof(renameInfo{}.FileName)) + len(target)*2
	// A []uint64 keeps the buffer aligned for the handle field.
	buf := make([]uint64, (size+7)/8)
	info := (*renameInfo)(unsafe.Pointer(&buf[0]))
	info.FileNameLength = uint32(nameBytes)
	copy(unsafe.Slice(&info.FileName[0], len(target)), target)
	return windows.SetFileInformationByHandle(handle, windows.FileRenameInfo, (*byte)(unsafe.Pointer(&buf[0])), uint32(size))
}

// usersRead is the right that systemFileSDDL gives to Users: read and
// execute.
const usersRead = 0x1200a9

// systemFileAccess reports whether the file has the access of
// systemFileSDDL: only trusted accounts control it, and Users can read it.
// A file that every tool must read but Users cannot read is written again.
func systemFileAccess(path string, _ os.FileInfo) bool {
	handle, err := openNoFollow(path)
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	sd, err := securityOf(handle, path)
	if err != nil || validateAdministrativeControl(sd, path, writeRights) != nil {
		return false
	}
	// A deny entry for any account can stop a reader, and the write gives the
	// file a DACL with none.
	if hasAnyDenyEntry(sd, path) {
		return false
	}
	return usersCanRead(sd, path)
}

func hasAnyDenyEntry(sd *windows.SECURITY_DESCRIPTOR, path string) bool {
	entries, err := daclEntries(sd, path)
	if err != nil {
		return true
	}
	for _, ace := range entries {
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0 {
			return true
		}
	}
	return false
}

// usersCanRead reports whether Users can read the object of sd. Windows reads
// the entries in order, explicit before inherited, so the first entry that
// allows or denies the read decides.
func usersCanRead(sd *windows.SECURITY_DESCRIPTOR, path string) bool {
	entries, err := daclEntries(sd, path)
	if err != nil {
		return false
	}
	for _, ace := range entries {
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		if deniesUsersRead(ace) {
			return false
		}
		if ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE && aceSid(ace).IsWellKnown(windows.WinBuiltinUsersSid) &&
			(ace.Mask&usersRead == usersRead || ace.Mask&(windows.GENERIC_READ|windows.GENERIC_ALL) != 0) {
			return true
		}
	}
	return false
}

// letUsersRead adds a read entry for Users to a folder that passes the check
// but that Users cannot read. A tool that runs as a user cannot then read the
// managed file in it, and it uses the config of the user instead. The new
// entry inherits to the entries in the folder. The other entries and the
// protection of the DACL stay as they are, so an administrator keeps the
// rules that they set.
func letUsersRead(handle windows.Handle, name *uint16, path string, sd *windows.SECURITY_DESCRIPTOR) (Prepared, error) {
	if usersCanRead(sd, path) {
		return Prepared{}, nil
	}
	if hasDenyEntry(sd, path) {
		return Prepared{}, usersCannotRead(path)
	}
	writable, err := openFolderNoFollow(name, windows.READ_CONTROL|windows.WRITE_DAC|windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return Prepared{}, fmt.Errorf("systemtrust: failed to open %s to let Users read it: %w", path, err)
	}
	defer func() { _ = windows.CloseHandle(writable) }()
	if !sameObject(handle, writable) {
		return Prepared{}, notControlled("another account replaced %s while the setup ran", path)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return Prepared{}, fmt.Errorf("systemtrust: failed to read the DACL of %s: %w", path, err)
	}
	control, _, err := sd.Control()
	if err != nil {
		return Prepared{}, fmt.Errorf("systemtrust: failed to read the DACL of %s: %w", path, err)
	}
	users, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		return Prepared{}, err
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: usersRead,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(users),
		},
	}}, dacl)
	if err != nil {
		return Prepared{}, fmt.Errorf("systemtrust: failed to add a read entry for Users to %s: %w", path, err)
	}
	info := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	if control&windows.SE_DACL_PROTECTED != 0 {
		info = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	if err := windows.SetSecurityInfo(writable, windows.SE_FILE_OBJECT, info, nil, nil, acl, nil); err != nil {
		return Prepared{}, fmt.Errorf("systemtrust: failed to let Users read %s: %w", path, err)
	}
	res := Prepared{Changed: true}
	current, err := securityOf(writable, path)
	if err != nil {
		return res, err
	}
	if !usersCanRead(current, path) {
		return res, usersCannotRead(path)
	}
	log.Warnf("systemtrust: Users could not read %s, so the setup added a read entry for Users", path)
	return res, nil
}

// hasDenyEntry reports whether the DACL has an explicit deny entry that stops
// Users from reading the object. The new allow entry is explicit, so it comes
// after such an entry and does not lift it, and the setup stops and changes
// nothing. An inherited deny entry comes after the new allow entry.
func hasDenyEntry(sd *windows.SECURITY_DESCRIPTOR, path string) bool {
	entries, err := daclEntries(sd, path)
	if err != nil {
		return false
	}
	for _, ace := range entries {
		if ace.Header.AceFlags&(windows.INHERIT_ONLY_ACE|windows.INHERITED_ACE) == 0 && deniesUsersRead(ace) {
			return true
		}
	}
	return false
}

// deniesUsersRead reports whether ace denies a read right to a group that
// holds every standard user.
func deniesUsersRead(ace *windows.ACCESS_ALLOWED_ACE) bool {
	if ace.Header.AceType != windows.ACCESS_DENIED_ACE_TYPE ||
		ace.Mask&(usersRead|windows.GENERIC_READ|windows.GENERIC_EXECUTE|windows.GENERIC_ALL) == 0 {
		return false
	}
	sid := aceSid(ace)
	return sid.IsWellKnown(windows.WinBuiltinUsersSid) || sid.IsWellKnown(windows.WinWorldSid) ||
		sid.IsWellKnown(windows.WinAuthenticatedUserSid) || sid.IsWellKnown(windows.WinInteractiveSid)
}

func usersCannotRead(path string) error {
	return fmt.Errorf("%w: Users cannot read %s, so a tool that runs as a user does not read the managed files in it. "+
		"Remove the deny entries of the folder, or delete it, then run the setup again", ErrNotSystemControlled, path)
}

// sameObject reports whether two handles open the same file.
func sameObject(a, b windows.Handle) bool {
	var ia, ib windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(a, &ia) != nil || windows.GetFileInformationByHandle(b, &ib) != nil {
		return false
	}
	return ia.VolumeSerialNumber == ib.VolumeSerialNumber && ia.FileIndexHigh == ib.FileIndexHigh && ia.FileIndexLow == ib.FileIndexLow
}

// writeSystemFile creates the temporary file with its descriptor in one call.
// The default owner of a file that an administrator creates can be the
// account and not Administrators, so the descriptor sets the owner.
func writeSystemFile(path string, data []byte) error {
	sa, _, err := securityAttributes(systemFileSDDL)
	if err != nil {
		return err
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(path), safefile.TempPrefix+hex.EncodeToString(suffix[:]))
	name, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(handle), tmp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = safefile.RenameReplace(tmp, path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return nil
}

// A new file takes the protected DACL of the writer, so it inherits no entry
// of its folder.
func requireNoFolderACL(string) error { return nil }
