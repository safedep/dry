//go:build unix

package smallfile

import (
	"os"
	"syscall"
)

// open opens path for reading and follows a symlink. O_NONBLOCK keeps the
// open of a FIFO from a wait for a writer. Read then refuses the FIFO,
// because it is not a regular file.
func open(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
