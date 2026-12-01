// Package cachefile opens regular files for the on-disk cloud caches.
package cachefile

import (
	"os"
	"path/filepath"
)

// UnsafeFileError describes a path rejected by the regular-file checks.
type UnsafeFileError struct {
	path   string
	reason string
}

func (e *UnsafeFileError) Error() string {
	return e.path + " " + e.reason
}

// OpenRegular opens a regular file for reading and returns the stat of its
// descriptor. It returns an *UnsafeFileError when it rejects the path.
func OpenRegular(path string) (*os.File, os.FileInfo, error) {
	file, err := openNoFollow(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = &UnsafeFileError{filepath.Base(path), "is not a regular file"}
	}
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	return file, info, nil
}
