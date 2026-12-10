package safefile

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/safedep/dry/log"
)

// TempPrefix starts the name of each temporary file that a write makes next
// to its target. A process that stops during a write leaves such a file. A
// caller that cleans its folder removes old files with this prefix.
const TempPrefix = ".tmp-"

// WriteFile replaces path with data and gives it the mode perm. It writes a
// temporary file in the same folder, syncs it and renames it over path. A
// rename replaces a symbolic link at path and never writes through it.
func WriteFile(path string, data []byte, perm os.FileMode) error {
	return WriteFileFrom(path, bytes.NewReader(data), perm, nil)
}

// WriteFileFrom replaces path with the bytes of r, as WriteFile does. A
// non-nil verify runs after the copy and before the rename. When verify
// fails, path keeps its old content. A caller uses it to check the digest of
// the bytes that it copied, because the source can change while it reads.
//
// On Windows the mode sets only the read-only flag, so WriteFileFrom keeps
// the default mode of the temporary file there.
func WriteFileFrom(path string, r io.Reader, perm os.FileMode, verify func() error) error {
	dir := filepath.Dir(path)
	// The name holds no part of the target name. A target name of the
	// maximum length would make a longer temporary name fail.
	tmp, err := os.CreateTemp(dir, TempPrefix+"*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := fill(tmp, r, perm); err != nil {
		return errors.Join(err, os.Remove(name))
	}
	if verify != nil {
		if err := verify(); err != nil {
			return errors.Join(err, os.Remove(name))
		}
	}
	if err := RenameReplace(name, path); err != nil {
		return errors.Join(err, os.Remove(name))
	}
	// The rename is visible. A failed sync of the folder cannot undo it, so
	// the write succeeds and a crash can still lose the new name.
	if err := SyncDir(dir); err != nil {
		log.Warnf("safefile: cannot sync folder %s: %v", dir, err)
	}
	return nil
}

func fill(f *os.File, r io.Reader, perm os.FileMode) error {
	_, err := io.Copy(f, r)
	if err == nil && runtime.GOOS != "windows" {
		err = f.Chmod(perm)
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}
