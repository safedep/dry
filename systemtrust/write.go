package systemtrust

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

// PrepareSystemDir creates the folder path, or repairs it, so that only a
// system account controls it. The folder above path must exist, and only a
// system account may replace it, as RequireManagedFile checks. PrepareSystemDir
// does not create or change that folder.
//
//   - On Linux and macOS the folder gets the owner root and the group 0
//     (wheel on macOS). A new folder gets the mode 0755. An existing folder
//     loses the write bits of its group and of other accounts, and keeps its
//     other bits.
//   - On Windows a new folder gets the protected DACL
//     O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU):
//     Administrators own it, SYSTEM and Administrators have full control,
//     Users can read, and the folder does not inherit the entry of
//     %ProgramData% that lets every user create a file. An existing folder
//     that fails the check gets the same owner and DACL.
//
// A link or a junction at path is an error. An entry that another account
// created in a repaired folder stays, and it fails RequireManagedFile when a
// tool reads it.
//
// The folder lets every account read the files in it. Do not use it for the
// folder of the API key, which no account other than the system account and
// the daemon may read.
//
// PrepareSystemDir runs as root or as an elevated administrator. It reports
// whether it created or changed the folder, and checks the result: the error
// of a folder that still fails is the error of RequireManagedFile.
func PrepareSystemDir(path string) (bool, error) {
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) {
		return false, fmt.Errorf("systemtrust: %s is not an absolute path", path)
	}
	changed, err := prepareSystemDir(path)
	if err != nil {
		return changed, err
	}
	return changed, requireSystemDir(path)
}

// WriteSystemFile writes data to path, a file that every account reads and
// only a system account changes, such as the shared managed file. It first
// prepares the folder of path with PrepareSystemDir.
//
// It writes only when the file differs: other bytes, or an owner, a group or
// a mode other than root, 0 and 0644 on Linux and macOS, or an ACL that fails
// the check on Windows. A write of the same bytes changes the time of the
// file, and on macOS that starts each launchd job that watches the path. The
// write goes to a temporary file in the same folder, which gets the owner and
// the mode or the DACL before a rename replaces path. A reader sees the old
// or the new file and never a part.
//
// It reports whether it created or changed the folder or the file. It then
// checks path with RequireManagedFile and returns that error.
func WriteSystemFile(path string, data []byte) (bool, error) {
	path = filepath.Clean(path)
	changed, err := PrepareSystemDir(filepath.Dir(path))
	if err != nil {
		return changed, err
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
