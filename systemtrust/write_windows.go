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
	// folder that refuses every right to Administrators cannot be opened,
	// because CreateFile also asks for SYNCHRONIZE, so the setup stops and
	// names the commands that remove the folder.
	readable := true
	handle, err := openFolderNoFollow(name, windows.READ_CONTROL|windows.DELETE|windows.FILE_READ_ATTRIBUTES)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		readable = false
		handle, err = openFolderNoFollow(name, windows.DELETE|windows.FILE_READ_ATTRIBUTES)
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
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return Prepared{}, notControlled("%s is a link, a junction or not a folder", path)
	}
	if readable {
		current, err := securityOf(handle, path)
		if err != nil {
			return Prepared{}, err
		}
		if requireDirectoryControl(current, path) == nil {
			return Prepared{}, nil
		}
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

// moveAsideAndCreate renames the folder through its handle, so the rename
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

func systemFileAccess(path string, _ os.FileInfo) bool {
	return requireSystemControlled(path) == nil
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
