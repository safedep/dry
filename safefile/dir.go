package safefile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/safedep/dry/log"
)

// MkdirPrivate creates the folder path and its parents with the mode 0700. An
// existing folder keeps its mode. It reports whether it created the folder.
// A symbolic link or a file at path gives an *UnsafeFileError, so a caller
// never writes through a link that someone planted. An empty path is an
// error, because filepath.Clean makes it ".", the working folder.
func MkdirPrivate(path string) (bool, error) {
	if path == "" {
		return false, errors.New("safefile: the folder path is empty")
	}
	// Lstat follows a link when the path ends in a separator, so "link/"
	// would read as the folder that the link points to.
	path = filepath.Clean(path)
	info, err := os.Lstat(path)
	if err == nil {
		if !info.IsDir() {
			return false, &UnsafeFileError{path, "is not a folder"}
		}
		return false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return false, err
	}
	return true, nil
}

// Within reports whether path is root or a path below root. It compares the
// clean paths and does not resolve links.
func Within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// RemoveIn removes the file or the symbolic link at path, which must be in
// dir. It never removes the target of a link. A missing dir or path is not
// an error. It reports whether it removed an entry.
//
// The removal goes through an os.Root on dir. A folder between dir and path
// can turn into a link to another folder after the caller checked it. The
// root then refuses the removal, so RemoveIn never deletes a file outside dir.
func RemoveIn(dir, path string) (bool, error) {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false, err
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() {
		if err := root.Close(); err != nil {
			log.Debugf("safefile: close %s: %v", dir, err)
		}
	}()
	err = root.Remove(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
