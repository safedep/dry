// Package safefile reads and writes the files that a tool keeps in its own
// folders: caches, credentials, receipts and installed binaries. Another
// user or program can place a symbolic link or a special file at such a
// path. Each function refuses to follow a link that it did not make, and a
// write replaces a file whole, so a reader sees the old or the new bytes and
// never a part.
package safefile

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
)

// UnsafeFileError describes a path that a check refuses: a symbolic link, a
// special file, or a file where the caller expects a folder.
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

// ReadRegular reads a regular file. It refuses a symbolic link and a special
// file with an *UnsafeFileError.
func ReadRegular(path string) (data []byte, err error) {
	file, _, err := OpenRegular(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
	}()
	return io.ReadAll(file)
}

// SHA256 returns the hex SHA-256 digest of a regular file. It refuses a
// symbolic link and a special file with an *UnsafeFileError.
func SHA256(path string) (digest string, err error) {
	file, _, err := OpenRegular(path)
	if err != nil {
		return "", err
	}
	defer func() {
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
	}()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
