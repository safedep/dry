package systemtrust

import (
	"errors"

	"golang.org/x/sys/unix"
)

// renameNoReplace renames from to to, and fails when to exists. A folder
// that another account created at to must not be replaced.
func renameNoReplace(from, to string) error {
	err := unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) {
		return renameIfAbsent(from, to)
	}
	return err
}
