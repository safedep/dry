package systemtrust

import (
	"errors"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The arguments of fchmod_extended that leave the owner, the group and the
// mode as they are, and the security argument that removes the ACL
// (_FILESEC_REMOVE_ACL). The values come from sys/kauth.h and sys/acl.h of
// macOS.
const (
	kauthNone        = ^uint32(0) - 100
	filesecRemoveACL = 1
)

// filesecNoEntries is KAUTH_FILESEC_SIZE(0) of sys/kauth.h: the size of a
// filesec with no ACL entry. fstat64_extended gives a larger size only for a
// folder with at least one entry.
const filesecNoEntries = 44

// hasACL reports whether the file or folder of f has an ACL with at least
// one entry.
func hasACL(f *os.File) (bool, error) {
	st, sec, size := new(unix.Stat_t), make([]byte, filesecNoEntries), new(uint64)
	*size = filesecNoEntries
	//nolint:staticcheck // x/sys has no wrapper of fstat64_extended, and dry builds with no cgo.
	_, _, errno := unix.Syscall6(unix.SYS_FSTAT64_EXTENDED, f.Fd(), uintptr(unsafe.Pointer(st)),
		uintptr(unsafe.Pointer(&sec[0])), uintptr(unsafe.Pointer(size)), 0, 0)
	runtime.KeepAlive(st)
	runtime.KeepAlive(sec)
	runtime.KeepAlive(size)
	if errno != 0 {
		return false, errno
	}
	return *size > filesecNoEntries, nil
}

// removeACL removes the ACL of the folder through its handle and reports
// whether the folder had one. The check of the owner does not read a macOS
// ACL, so an ACL that lets another account write must go. A file system with
// no ACL support is no error.
func removeACL(f *os.File) (bool, error) {
	has, err := hasACL(f)
	if err != nil || !has {
		return false, err
	}
	//nolint:staticcheck // x/sys has no wrapper of fchmodx_np, and dry builds with no cgo.
	_, _, errno := unix.Syscall6(unix.SYS_FCHMOD_EXTENDED, f.Fd(), uintptr(kauthNone), uintptr(kauthNone),
		^uintptr(0), filesecRemoveACL, 0)
	if errno == 0 {
		return true, nil
	}
	if errors.Is(errno, unix.ENOTSUP) {
		return false, nil
	}
	return false, errno
}
