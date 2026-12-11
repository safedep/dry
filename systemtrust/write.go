package systemtrust

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Prepared is the result of PrepareSystemDir.
type Prepared struct {
	// Changed reports whether PrepareSystemDir created, moved or changed a
	// folder.
	Changed bool
	// MovedAside is the new path of a folder that another account owned, or
	// "" when no folder moved. A caller reports it, so that a person can
	// look at the folder and delete it.
	MovedAside string
}

// now is a variable so that tests can fix the name of a folder that moves
// aside.
var now = time.Now

// PrepareSystemDir creates the folder path, or makes it safe, so that only a
// system account controls it. The folder above path must exist, and only a
// system account may replace it, as RequireManagedFile checks.
// PrepareSystemDir does not create or change that folder.
//
//   - A folder that does not exist is created. On Linux and macOS it gets
//     the owner root, the group 0 (wheel on macOS) and the mode 0755. On
//     Windows it gets the protected DACL
//     O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU) in the
//     call that creates it: Administrators own it, SYSTEM and
//     Administrators have full control, Users can read, and the folder does
//     not inherit the entry of %ProgramData% that lets every user create a
//     file.
//   - A folder that an account other than root, Administrators or SYSTEM
//     owns moves aside to "<name>.untrusted-<UTC time>" in the same folder,
//     and a new folder is created as above. A change of the owner in place
//     does not stop a program of that account that holds the folder open.
//     When the folder cannot move, PrepareSystemDir changes nothing and
//     returns an error that names the folder.
//   - A folder that a system account owns, but that other accounts can
//     change, is repaired in place. On Linux and macOS it gets the owner
//     root and the group 0, and loses the write bits of its group and of
//     other accounts. It keeps its other bits, such as the setgid bit. On
//     macOS its ACL is removed. On Windows it gets the owner and the DACL
//     above.
//   - A link, a junction or a file at path is an error. PrepareSystemDir
//     never follows a link.
//
// The folder lets every account read the files in it. Do not use it for the
// folder of the API key, which no account other than the system account and
// the daemon may read.
//
// PrepareSystemDir runs as root or as an elevated administrator. It checks
// the result: the error of a folder that still fails is the error of
// RequireManagedFile.
func PrepareSystemDir(path string) (Prepared, error) {
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) {
		return Prepared{}, fmt.Errorf("systemtrust: %s is not an absolute path", path)
	}
	res, err := prepareSystemDir(path)
	if err != nil {
		return res, err
	}
	return res, requireSystemDir(path)
}

// WriteSystemFile writes data to path, a file that every account reads and
// only a system account changes, such as the shared managed file.
//
// It prepares only the folder of the file, and only when the folder does
// not exist: it creates the folder as PrepareSystemDir does. An existing
// folder must already pass the check. WriteSystemFile does not move or
// change an existing folder, because the folder can hold the files of other
// programs, such as /usr/local/bin. A caller that owns the folder calls
// PrepareSystemDir first.
//
// It writes only when the file differs: other bytes, or an owner, a group or
// a mode other than root, 0 and 0644 on Linux and macOS, or an ACL that fails
// the check on Windows. A write of the same bytes changes the time of the
// file, and on macOS that starts each launchd job that watches the path. The
// write goes to a temporary file in the same folder, which gets the owner and
// the mode or the DACL before a rename replaces path. A reader sees the old
// or the new file and never a part.
//
// It reports whether it created the folder or wrote the file. It then checks
// path with RequireManagedFile and returns that error.
func WriteSystemFile(path string, data []byte) (bool, error) {
	path = filepath.Clean(path)
	dir := filepath.Dir(path)
	changed := false
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		res, err := PrepareSystemDir(dir)
		if err != nil {
			return res.Changed, err
		}
		changed = res.Changed
	} else if err := requireSystemDir(dir); err != nil {
		return false, fmt.Errorf("systemtrust: the folder of %s does not pass the check, and WriteSystemFile does not change an existing folder: %w", path, err)
	}
	if !sameSystemFile(path, data) {
		if err := writeSystemFile(path, data); err != nil {
			return changed, fmt.Errorf("systemtrust: failed to write %s: %w", path, err)
		}
		changed = true
	}
	return changed, RequireManagedFile(path)
}

// requireSystemDir checks a folder that holds managed files, as
// RequireManagedFile checks the folder of the file.
func requireSystemDir(dir string) error {
	if err := requireNoReplace(filepath.Dir(dir)); err != nil {
		return err
	}
	if err := requireSystemControlled(dir); err != nil {
		return err
	}
	return requireExclusiveSystemDir(dir)
}

// asidePath is the new name of a folder that another account owned.
func asidePath(path string) string {
	return path + ".untrusted-" + now().UTC().Format("20060102T150405Z")
}

// moveAsideError is the error of a folder of another account that cannot
// move. The person must stop the programs that use it, or delete it.
func moveAsideError(path string, err error) error {
	return fmt.Errorf("%w: %s is owned by another account and cannot move aside: %w. "+
		"Close the programs that use the folder, or delete it, then run the setup again",
		ErrNotSystemControlled, path, err)
}

// sameSystemFile reports whether path is a regular file with data and the
// owner and the access of a system file.
func sameSystemFile(path string, data []byte) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(data)) {
		return false
	}
	if !systemFileAccess(path, info) {
		return false
	}
	old, err := os.ReadFile(path)
	return err == nil && bytes.Equal(old, data)
}
