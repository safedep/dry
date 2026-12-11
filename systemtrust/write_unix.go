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

func prepareSystemDir(path string) (Prepared, error) {
	// The walk of the parent from / makes sure that no other account can
	// rename an entry in it, so the folder at path stays the folder that
	// this function inspects.
	if err := requireSystemControlled(filepath.Dir(path)); err != nil {
		return Prepared{}, err
	}
	var res Prepared
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return res, fmt.Errorf("systemtrust: failed to inspect %s: %w", path, err)
	case !info.IsDir():
		return res, notControlled("%s is a link or not a directory", path)
	default:
		if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Uid != 0 {
			aside := asidePath(path)
			if _, err := os.Lstat(aside); !errors.Is(err, fs.ErrNotExist) {
				return res, moveAsideError(path, fmt.Errorf("%s exists", aside))
			}
			if err := os.Rename(path, aside); err != nil {
				return res, moveAsideError(path, err)
			}
			log.Warnf("systemtrust: %s was owned by another account, so it moved to %s", path, aside)
			res = Prepared{Changed: true, MovedAside: aside}
		}
	}

	f, err := openDirNoFollow(path)
	created := false
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.Mkdir(path, systemDirMode); err != nil {
			return res, fmt.Errorf("systemtrust: failed to create %s: %w", path, err)
		}
		created, res.Changed = true, true
		f, err = openDirNoFollow(path)
	}
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR) {
			return res, notControlled("%s is a link or not a directory", path)
		}
		return res, fmt.Errorf("systemtrust: failed to open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	changed, err := repairDir(f, path, created)
	res.Changed = res.Changed || changed
	return res, err
}

// repairDir sets the owner and the mode through the open handle, so a link
// that appears at path later does not move the change.
func repairDir(f *os.File, path string, created bool) (bool, error) {
	info, err := f.Stat()
	if err != nil {
		return false, fmt.Errorf("systemtrust: failed to inspect %s: %w", path, err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false, fmt.Errorf("systemtrust: failed to read the owner of %s", path)
	}
	changed := false
	if stat.Uid != 0 || stat.Gid != 0 {
		if err := f.Chown(0, 0); err != nil {
			return changed, fmt.Errorf("systemtrust: failed to make root the owner of %s: %w", path, err)
		}
		changed = true
	}
	mode := info.Mode() & keptDirBits
	if created {
		mode = systemDirMode
	}
	mode &^= 0o022
	if info.Mode()&keptDirBits != mode {
		if err := f.Chmod(mode); err != nil {
			return changed, fmt.Errorf("systemtrust: failed to set the mode of %s: %w", path, err)
		}
		changed = true
	}
	if err := removeACL(f); err != nil {
		return changed, fmt.Errorf("systemtrust: failed to remove the ACL of %s: %w", path, err)
	}
	return changed, nil
}

func openDirNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY, 0)
}

func systemFileAccess(_ string, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == 0 && stat.Gid == 0 && info.Mode() == systemFileMode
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
