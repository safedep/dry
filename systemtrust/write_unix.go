//go:build unix

package systemtrust

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/safedep/dry/log"
	"github.com/safedep/dry/safefile"
)

const (
	systemDirMode  = 0o755
	systemFileMode = 0o644
	// keptDirBits are the mode bits that a repair keeps.
	keptDirBits = os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky
)

// afterMoveAside runs between the move of a folder and the creation of the
// new folder. Tests set it to act as another account in that gap.
var afterMoveAside = func() {}

func prepareSystemDir(path string) (Prepared, error) {
	// The walk of the parent from / checks that no other account can rename
	// an entry of root in it. A sticky parent passes, so another account
	// can still rename or create its own entry there. So the owner comes
	// from the open handle, and a moved folder never comes back.
	if err := requireSystemControlled(filepath.Dir(path)); err != nil {
		return Prepared{}, err
	}
	f, err := openDirNoFollow(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return createSystemDir(path, Prepared{})
	case errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR):
		if isSystemFolderLink(path) {
			return Prepared{}, fmt.Errorf("systemtrust: %s is a link to a system folder, and PrepareSystemDir does not move "+
				"or change a link. Change the folder with the tool that owns it, or delete the link, then run the setup again", path)
		}
		// A file or a link at path moves aside as a folder of another
		// account does. A refusal would let an account that can create an
		// entry in a sticky parent block each setup.
		return moveAsideAndCreate(path, "was a link or not a folder")
	case err != nil:
		return Prepared{}, fmt.Errorf("systemtrust: failed to open %s: %w", path, err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return Prepared{}, fmt.Errorf("systemtrust: failed to inspect %s: %w", path, err)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Uid == 0 {
		defer func() { _ = f.Close() }()
		changed, err := repairDir(f, path, false)
		return Prepared{Changed: changed}, err
	}
	_ = f.Close()
	return moveAsideAndCreate(path, "was owned by another account")
}

// isSystemFolderLink reports whether path is a link that root owns to a
// folder that passes the check. A configuration tool can link the folder to
// one that it owns. A move of the link would drop the policy of that tool
// without an error, and only root can create such a link.
func isSystemFolderLink(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&fs.ModeSymlink == 0 {
		return false
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Uid != 0 {
		return false
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	target, err := os.Stat(resolved)
	return err == nil && target.IsDir() && requireSystemDir(resolved) == nil
}

// moveAsideAndCreate renames the entry at path and creates a new folder. A
// rename acts on the last component itself, so it moves a link and never its
// target. The rename never replaces an entry at the new name.
func moveAsideAndCreate(path, reason string) (Prepared, error) {
	aside, err := asidePath(path)
	if err != nil {
		return Prepared{}, err
	}
	if err := renameNoReplace(path, aside); err != nil {
		return Prepared{}, moveAsideError(path, err)
	}
	log.Warnf("systemtrust: %s %s, so it moved to %s", path, reason, aside)
	afterMoveAside()
	return createSystemDir(path, Prepared{Changed: true, MovedAside: aside})
}

// createSystemDir creates a new folder at path. A folder that appears at path
// first is a refusal: another account can create an entry in a sticky
// parent, and that folder must not get the owner root.
func createSystemDir(path string, res Prepared) (Prepared, error) {
	if err := os.Mkdir(path, systemDirMode); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return res, notControlled("another account created %s again while the setup ran", path)
		}
		return res, fmt.Errorf("systemtrust: failed to create %s: %w", path, err)
	}
	res.Changed = true
	f, err := openDirNoFollow(path)
	if err != nil {
		return res, fmt.Errorf("systemtrust: failed to open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return res, fmt.Errorf("systemtrust: failed to inspect %s: %w", path, err)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Uid != 0 {
		return res, notControlled("another account replaced %s while the setup ran", path)
	}
	_, err = repairDir(f, path, true)
	return res, err
}

// repairDir sets the owner and the mode through the open handle, so a link
// that appears at path later does not move the change. An existing folder
// keeps its group, because the members of the group can need to read the
// files in it. The group loses its write bit, so it cannot change them.
func repairDir(f *os.File, path string, created bool) (bool, error) {
	info, err := f.Stat()
	if err != nil {
		return false, fmt.Errorf("systemtrust: failed to inspect %s: %w", path, err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false, fmt.Errorf("systemtrust: failed to read the owner of %s", path)
	}
	mode := info.Mode() & keptDirBits
	if created {
		mode = systemDirMode
	}
	mode &^= 0o022
	changed := false
	if stat.Uid != 0 || (created && stat.Gid != 0) {
		if err := f.Chown(0, 0); err != nil {
			return changed, fmt.Errorf("systemtrust: failed to make root the owner of %s: %w", path, err)
		}
		changed = true
		// macOS clears the setgid bit of a folder on a change of its owner
		// or group, so the mode check reads the folder again.
		if info, err = f.Stat(); err != nil {
			return changed, fmt.Errorf("systemtrust: failed to inspect %s: %w", path, err)
		}
	}
	if info.Mode()&keptDirBits != mode {
		if err := f.Chmod(mode); err != nil {
			return changed, fmt.Errorf("systemtrust: failed to set the mode of %s: %w", path, err)
		}
		changed = true
	}
	removed, err := removeACL(f)
	if err != nil {
		return changed, fmt.Errorf("systemtrust: failed to remove the ACL of %s: %w", path, err)
	}
	return changed || removed, nil
}

func openDirNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY, 0)
}

// systemFileAccess also reads the macOS ACL of the file, because the owner
// and the mode do not show an ACL entry that lets another account write. A
// file with an ACL gets a new write, which has none.
func systemFileAccess(path string, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 || stat.Gid != 0 || info.Mode() != systemFileMode {
		return false
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	has, err := hasACL(f)
	return err == nil && !has
}

// requireNoFolderACL refuses a folder with a macOS ACL. A new file takes the
// inheritable entries of its folder when it is created, before a change of
// its owner, its mode or its ACL, so another account could keep a handle
// that writes the file. WriteSystemFile does not change an existing folder,
// so the caller removes the ACL with PrepareSystemDir.
func requireNoFolderACL(dir string) error {
	f, err := openDirNoFollow(dir)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	has, err := hasACL(f)
	if err != nil {
		return err
	}
	if has {
		return fmt.Errorf("the folder %s has an ACL, which a new file can inherit: run PrepareSystemDir on it", dir)
	}
	return nil
}

// writeSystemFile replaces path. The temporary file gets the owner and the
// mode before the rename, so path never holds a file that another account
// controls. On macOS a new file takes the group of its folder, so the group
// is set too.
func writeSystemFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, safefile.TempPrefix+"*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	err = fillSystemFile(tmp, data)
	if err == nil {
		err = safefile.RenameReplace(name, path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(name))
	}
	if err := safefile.SyncDir(dir); err != nil {
		log.Warnf("systemtrust: cannot sync folder %s: %v", dir, err)
	}
	return nil
}

func fillSystemFile(f *os.File, data []byte) error {
	_, err := f.Write(data)
	if err == nil {
		err = f.Chown(0, 0)
	}
	if err == nil {
		err = f.Chmod(systemFileMode)
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}
