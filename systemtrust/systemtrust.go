// Package systemtrust checks that only a system account controls a managed
// file. A managed file governs every account of a machine, so a tool obeys it
// only when a system account owns the file and the two folders above it, no
// other account can write the file or its folder, and no other account can
// replace the folder. Otherwise a standard user can plant the file and make
// the machine look managed.
//
// The system account is root on Linux and macOS, and Administrators or SYSTEM
// on Windows. On Windows, any standard user can create a folder or a file in
// %ProgramData% by default, so the check is necessary there.
package systemtrust

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrNotSystemControlled is the error when an account other than the system
// account can change a managed file or a folder above it. It is also the
// error for a path that is not a regular file, and for a link or a junction
// that the check refuses.
//
// An error from RequireManagedFile that does not wrap ErrNotSystemControlled
// says that the check could not run. A refused inspection wraps
// fs.ErrPermission. A path that does not exist wraps fs.ErrNotExist.
var ErrNotSystemControlled = errors.New("systemtrust: the path is not safe from other accounts")

// RequireManagedFile returns nil when only a system account controls the
// managed file at path. The rules are:
//
//   - A system account owns the file, the folder of the file and the folder
//     above that folder.
//   - No other account can write the file or its folder, or create an entry
//     in the folder. A sticky folder that other accounts can write fails too.
//   - No other account can remove, rename or replace the folder of the file.
//     Other accounts can create an entry in the folder above, as
//     %ProgramData% on Windows and a sticky folder on Linux and macOS allow.
//   - The path is a regular file.
//   - On Linux and macOS, root owns each folder from / down to the file, and
//     no group or other account can write it, except a sticky folder above
//     the folder of the file. A link is followed only when root owns it, and
//     its target must pass the same check. The folder of the target file
//     must refuse new entries of other accounts, as the folder of the path
//     does. A folder on a read-only mount can have write bits.
//   - On Windows, the file and the two folders are not a link or a junction.
//     No allow entry of a DACL gives an account other than Administrators or
//     SYSTEM a right to change or delete the file or its folder. No such entry
//     gives that account a right to delete, rename or change the security of
//     the folder above or of an entry in it.
//
// The caller reads the file after the check. The check of the folders makes
// sure that no other account can replace the file between the check and the
// read.
//
// Remedy gives the help text for the error.
func RequireManagedFile(path string) error {
	dir := filepath.Dir(path)
	if err := requireNoReplace(filepath.Dir(dir)); err != nil {
		return err
	}
	if err := requireSystemControlled(dir); err != nil {
		return err
	}
	if err := requireExclusiveSystemDir(dir); err != nil {
		return err
	}
	resolved, err := resolveSystemControlled(path)
	if err != nil {
		return err
	}
	// A root link can point the file into another folder. That folder must
	// refuse new entries too, or another account can create the target.
	if parent := filepath.Dir(resolved); parent != dir {
		if err := requireExclusiveSystemDir(parent); err != nil {
			return err
		}
	}
	return requireRegularFile(path)
}

// RequireSystemBinary returns nil when only a system account can replace the
// binary at path. It applies the rules of RequireManagedFile, and on Windows
// it also accepts TrustedInstaller as the owner and as a writer, because
// TrustedInstaller owns Program Files and the folders that an MSI installs
// there. A standard user cannot act as TrustedInstaller. Use it for the
// binary of a tool, not for a managed file: TrustedInstaller is not the
// account of IT.
func RequireSystemBinary(path string) error {
	return requireSystemBinary(path)
}

func requireRegularFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("failed to inspect %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return notControlled("%s is not a regular file", path)
	}
	return nil
}

// Remedy returns the help text for err, an error of RequireManagedFile for
// the managed file at path. When err wraps fs.ErrPermission, the account
// cannot inspect the file, and the text tells the user how to give read
// access. Otherwise the text tells the user how to make the system account
// the only account that controls the file and its folders.
func Remedy(path string, err error) string {
	if errors.Is(err, fs.ErrPermission) {
		return readAccessRemedy(path)
	}
	return systemControlRemedy(path)
}

func notControlled(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrNotSystemControlled, fmt.Sprintf(format, args...))
}
