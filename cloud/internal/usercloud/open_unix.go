//go:build unix

package usercloud

import (
	"os"
	"syscall"
)

// openFile opens path for reading and follows a symlink, because
// the file belongs to the user. O_NONBLOCK keeps the open of a FIFO from a
// wait for a writer. The caller then refuses the FIFO, because it is not a
// regular file.
func openFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
