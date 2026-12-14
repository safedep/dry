//go:build unix

package systemtrust

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// renameIfAbsent renames from to to on a system with no rename that refuses
// to replace an entry. It first creates to as an empty entry of root, which
// fails when to exists. No other account can remove that entry, also in a
// sticky parent, so the rename replaces only the entry that it created.
// os.Rename refuses to replace a folder, so the call goes to the kernel.
func renameIfAbsent(from, to string) error {
	if err := reserveName(from, to); err != nil {
		return err
	}
	if err := unix.Rename(from, to); err != nil {
		return errors.Join(fmt.Errorf("rename %s %s: %w", from, to, err), os.Remove(to))
	}
	return nil
}

// reserveName creates an empty entry at to with the kind of from. A rename
// replaces a folder only with a folder, and a file only with an entry that
// is not a folder. When from changes its kind before the rename, the rename
// fails and replaces nothing.
func reserveName(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return os.Mkdir(to, 0o700)
	}
	f, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}
