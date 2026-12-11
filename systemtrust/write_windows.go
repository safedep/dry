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
// other account can create a file in it before the DACL applies. It inspects
// an existing folder through a handle that does not follow a link or a
// junction, and moves or repairs that same object.
func prepareSystemDir(path string) (Prepared, error) {
	if err := requireNoReplace(filepath.Dir(path)); err != nil {
		return Prepared{}, err
	}
	sa, sd, err := securityAttributes(systemDirSDDL)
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

	handle, err := windows.CreateFile(name, windows.READ_CONTROL|windows.WRITE_DAC|windows.WRITE_OWNER|windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return Prepared{}, fmt.Errorf("systemtrust: failed to open %s: %w", path, err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return Prepared{}, fmt.Errorf("systemtrust: failed to inspect %s: %w", path, err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return Prepared{}, notControlled("%s is a link, a junction or not a folder", path)
	}
	current, err := securityOf(handle, path)
	if err != nil {
		return Prepared{}, err
	}
	owner, _, err := current.Owner()
	if err != nil {
		return Prepared{}, fmt.Errorf("systemtrust: failed to read the owner of %s: %w", path, err)
	}
	if owner == nil || !isAdministrativeSid(owner) {
		return moveAsideAndCreate(handle, path, name, sa)
	}
	if validateAdministrativeControl(current, path, writeRights) == nil {
		return Prepared{}, nil
	}
	newOwner, _, err := sd.Owner()
	if err != nil {
		return Prepared{}, err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return Prepared{}, err
	}
	err = windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		newOwner, nil, dacl, nil)
	if err != nil {
		return Prepared{}, fmt.Errorf("systemtrust: failed to set the owner and the DACL of %s: %w", path, err)
	}
	return Prepared{Changed: true}, nil
}

// moveAsideAndCreate renames the folder of another account through its
// handle, so the rename moves the object that the check read, and then
// creates a new folder. The account can hold a handle to the old folder
// that keeps a right to delete or to change the DACL, and a new owner does
// not take that handle away.
func moveAsideAndCreate(handle windows.Handle, path string, name *uint16, sa *windows.SecurityAttributes) (Prepared, error) {
	aside := asidePath(path)
	if err := renameByHandle(handle, aside); err != nil {
		return Prepared{}, moveAsideError(path, err)
	}
	if err := windows.CreateDirectory(name, sa); err != nil {
		return Prepared{Changed: true, MovedAside: aside},
			fmt.Errorf("systemtrust: %s moved to %s, but the new folder cannot be created: %w", path, aside, err)
	}
	log.Warnf("systemtrust: %s was owned by another account, so it moved to %s", path, aside)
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
