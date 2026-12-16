package systemtrust

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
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
	// MovedAside is the new path of a folder, a file or a link that was at
	// the path and was not safe, or "" when nothing moved. A caller reports
	// it, so that a person can look at the entry and delete it.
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
//   - A folder that is not safe moves aside to
//     "<name>.untrusted-<UTC time>-<random>" in the same folder, and a new
//     folder is created as above. On Linux and macOS that is a folder that
//     root does not own. On Windows it is each folder that fails the check:
//     an owner other than Administrators or SYSTEM, or an allow entry,
//     inherited or not, that gives another account a right to write, delete
//     or change the folder or the entries in it. CREATOR OWNER is no such
//     account. A new owner or DACL in place does not stop a program of that
//     account that holds the folder open. On Windows a new DACL also applies
//     to the entries in the folder and strips the inherited entries that let
//     a user write them, so a file that the user wrote would look like a
//     file of the system.
//   - When the entry cannot move, PrepareSystemDir changes nothing and
//     returns an error that names it. The move never replaces an entry at
//     the new name. When a folder appears at path again after the move,
//     PrepareSystemDir refuses it. On Windows a folder does not move while a
//     program holds a file in it open, so a user who keeps a file open in a
//     folder that fails the check stops the setup until that program closes
//     the file.
//   - On Linux and macOS a folder that root owns, but that other accounts
//     can change, is repaired in place through an open handle. It keeps its
//     group, and loses the write bits of its group and of other accounts.
//     It keeps its other bits, such as the setgid bit. On macOS its ACL is
//     removed. The repair keeps the entries in the folder as they are. Each
//     file keeps its own owner and mode, and a reader checks each file with
//     RequireManagedFile.
//   - On Windows a folder that passes the check is used as it is. When Users
//     cannot read it, PrepareSystemDir adds the read entry of Users to its
//     DACL and keeps the other entries. A deny entry that still stops Users
//     is an error.
//   - A file, a link or a junction at path moves aside as a folder that is
//     not safe does, and a new folder is created. PrepareSystemDir never
//     follows a link: the move renames the link and not its target. Another
//     account can create such an entry in %ProgramData% or in a sticky
//     folder, so a refusal would block each setup.
//
// On macOS the check of the folder above does not read its ACL. An ACL that
// lets another account delete or add an entry there lets that account
// rename the folder. Only root can set an ACL on a folder that root owns.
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
// PrepareSystemDir first. On macOS the existing folder must also have no
// ACL, because a new file takes the inheritable entries of its folder.
//
// A link at path stays: WriteSystemFile returns nil when the link passes
// RequireManagedFile and its target holds data, and an error otherwise.
//
// It writes only when the file differs: other bytes, or an owner, a group or
// a mode other than root, 0 and 0644 on Linux and macOS, an ACL on macOS, or
// an ACL that fails the check on Windows. A write of the same bytes changes the time of the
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
	// The folder check comes before the check for the same bytes, so a
	// folder that fails it fails every call, also one that writes nothing.
	if err := requireNoFolderACL(dir); err != nil {
		return false, fmt.Errorf("systemtrust: failed to write %s: %w", path, err)
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return changed, keepLink(path, data)
	}
	if !sameSystemFile(path, data) {
		if err := writeSystemFile(path, data); err != nil {
			return changed, fmt.Errorf("systemtrust: failed to write %s: %w", path, err)
		}
		changed = true
	}
	return changed, RequireManagedFile(path)
}

// keepLink accepts a link at path only when it passes the check, every
// account can read its target, and its target holds data. A configuration tool, such as the environment.etc option
// of NixOS, links the file to a target that it owns. A new file in place of
// the link would stop the changes of that tool, so WriteSystemFile never
// replaces a link and never writes its target.
func keepLink(path string, data []byte) error {
	if err := RequireManagedFile(path); err != nil {
		return err
	}
	if !everyoneCanRead(path) {
		return fmt.Errorf("systemtrust: %s is a link to a file that other accounts cannot read, so a tool that runs as a user "+
			"does not read it. Let every account read the target with the tool that owns it, then run the setup again", path)
	}
	old, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("systemtrust: failed to read %s: %w", path, err)
	}
	if !bytes.Equal(old, data) {
		return fmt.Errorf("systemtrust: %s is a link, and WriteSystemFile does not replace a link or write its target. "+
			"Change the target with the tool that owns it, or delete the link, then run the setup again", path)
	}
	return nil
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

// asidePath is the new name of an entry that another account owned. The
// random part keeps a name that another account created first from blocking
// each run.
func asidePath(path string) (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return path + ".untrusted-" + now().UTC().Format("20060102T150405Z") + "-" + asideSuffix(b), nil
}

// asideSuffix is a variable so that a test can fix the name of a moved
// folder.
var asideSuffix = func(b [4]byte) string { return hex.EncodeToString(b[:]) }

// moveAsideError is the error of an entry of another account that cannot
// move. The person must stop the programs that use it, or delete it.
func moveAsideError(path string, err error) error {
	return fmt.Errorf("%w: %s is not safe from other accounts and cannot move aside: %w. "+
		"Close the programs that use the folder, or delete it, then run the setup again. %s",
		ErrNotSystemControlled, path, err, Remedy(path, ErrNotSystemControlled))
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
