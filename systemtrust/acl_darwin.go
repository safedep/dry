package systemtrust

import (
	"errors"
	"os"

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

// removeACL removes the ACL of the folder through its handle. The check of
// the owner does not read a macOS ACL, so an ACL that lets another account
// write must go. A file system with no ACL support is no error.
func removeACL(f *os.File) error {
	//nolint:staticcheck // x/sys has no wrapper of fchmodx_np, and dry builds with no cgo.
	_, _, errno := unix.Syscall6(unix.SYS_FCHMOD_EXTENDED, f.Fd(), uintptr(kauthNone), uintptr(kauthNone),
		^uintptr(0), filesecRemoveACL, 0)
	if errno == 0 || errors.Is(errno, unix.ENOTSUP) {
		return nil
	}
	return errno
}
