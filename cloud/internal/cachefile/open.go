// Package cachefile opens regular files for the on-disk cloud caches.
package cachefile

import (
	"fmt"
	"os"
	"path/filepath"
)

// OpenRegular opens a regular file for reading and returns the stat of its
// descriptor. It refuses final-component symlinks and special files. Errors
// for unsafe file types wrap the caller's sentinel to preserve cache semantics.
func OpenRegular(path string, unsafeFile error) (*os.File, os.FileInfo, error) {
	file, err := openNoFollow(path, unsafeFile)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%w: %s is not a regular file", unsafeFile, filepath.Base(path))
	}
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	return file, info, nil
}
