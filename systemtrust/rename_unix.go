//go:build unix

package systemtrust

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// renameIfAbsent renames from to to after a check that to does not exist.
// It serves a system with no rename that refuses to replace an entry. The
// random part of the name of to makes a race with another account unlikely.
func renameIfAbsent(from, to string) error {
	if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s exists", to)
	}
	return os.Rename(from, to)
}
