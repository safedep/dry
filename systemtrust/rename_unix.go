//go:build unix

package systemtrust

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// renameIfAbsent renames from to to on a system with no rename that refuses
// to replace an entry. It first creates to as an empty folder of root, which
// fails when to exists. No other account can remove that folder, also in a
// sticky parent, so the rename replaces only the folder that it created.
// os.Rename refuses to replace a folder, so the call goes to the kernel.
func renameIfAbsent(from, to string) error {
	if err := os.Mkdir(to, 0o700); err != nil {
		return err
	}
	if err := unix.Rename(from, to); err != nil {
		return errors.Join(fmt.Errorf("rename %s %s: %w", from, to, err), os.Remove(to))
	}
	return nil
}
