//go:build !unix

package cachefile

import "os"

// openNoFollow opens path only when Lstat reports a regular file. On Windows
// Lstat reports a symlink, a junction and each other reparse point as not
// regular. The check of the open file against the Lstat result refuses a file
// that changed between the two calls.
func openNoFollow(path string) (*os.File, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, &UnsafeFileError{path, "is not a regular file"}
	}

	f, err := openShared(path)
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !os.SameFile(before, after) {
		_ = f.Close()
		return nil, &UnsafeFileError{path, "changed while it was opened"}
	}
	return f, nil
}
