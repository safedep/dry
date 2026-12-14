//go:build !unix

package usercloud

import "os"

// openFile opens path for reading and follows a symlink, because
// the file belongs to the user.
func openFile(path string) (*os.File, error) {
	return os.Open(path)
}
