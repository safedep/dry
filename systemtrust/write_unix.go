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
)

func prepareSystemDir(path string) (bool, error) {
	// The walk of the parent from / makes sure that no other account can
	// swap a folder above path for a link between this check and the open.
	if err := requireSystemControlled(filepath.Dir(path)); err != nil {
		return false, err
	}
	created := false
	f, err := openDirNoFollow(path)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.Mkdir(path, systemDirMode); err != nil && !errors.Is(err, os.ErrExist) {
			return false, fmt.Errorf("systemtrust: failed to create %s: %w", path, err)
		}
		created = true
		f, err = openDirNoFollow(path)
	}
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR) {
			return created, notControlled("%s is a link or not a directory", path)
		}
		return created, fmt.Errorf("systemtrust: failed to open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	// The owner and the mode change through the open handle, so a link that
	// another account puts at path later does not move the change.
	info, err := f.Stat()
	if err != nil {
		return created, fmt.Errorf("systemtrust: failed to inspect %s: %w", path, err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return created, fmt.Errorf("systemtrust: failed to read the owner of %s", path)
	}
	changed := created
	if stat.Uid != 0 || stat.Gid != 0 {
		if err := f.Chown(0, 0); err != nil {
			return changed, fmt.Errorf("systemtrust: failed to make root the owner of %s: %w", path, err)
		}
		changed = true
	}
	perm := info.Mode().Perm()
	if created {
		perm = systemDirMode
	}
	perm &^= 0o022
	if info.Mode()&(os.ModePerm|os.ModeSticky|os.ModeSetuid|os.ModeSetgid) != perm {
		if err := f.Chmod(perm); err != nil {
			return changed, fmt.Errorf("systemtrust: failed to set the mode of %s: %w", path, err)
		}
		changed = true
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
