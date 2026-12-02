package cachefile

import (
	"errors"
	"os"

	"runtime"
	"time"
)

// RenameReplace renames from to to and replaces to. On Windows a reader that
// holds to open makes the rename fail for a short time, so it tries again.
func RenameReplace(from, to string) error {
	err := os.Rename(from, to)
	if err == nil || runtime.GOOS != "windows" {
		return err
	}
	for i := 1; i <= 5 && err != nil; i++ {
		time.Sleep(time.Duration(i) * 20 * time.Millisecond)
		err = os.Rename(from, to)
	}
	return err
}

// SyncDir makes preceding renames durable where supported. A failure cannot
// undo a visible rename. Callers retaining a previous file may choose to log
// the error; callers removing older files must wait for a successful flush.
func SyncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
