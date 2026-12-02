//go:build windows

package cachefile

import (
	"errors"
	"os"
	"path/filepath"
)

// Root.Open uses FILE_SHARE_DELETE on Windows. A bundle publisher can then
// use Root.Rename to replace the name while this descriptor stays readable.
// openNoFollow still checks that the opened identity matches the original.
func openShared(path string) (*os.File, error) {
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	file, err := dir.Open(filepath.Base(path))
	closeErr := dir.Close()
	if err != nil {
		return nil, errors.Join(err, closeErr)
	}
	if closeErr != nil {
		return nil, errors.Join(closeErr, file.Close())
	}
	return file, nil
}
