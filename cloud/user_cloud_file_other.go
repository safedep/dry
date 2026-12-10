//go:build !unix

package cloud

import "os"

// openUserCloudFile opens path for reading and follows a symlink, because
// the file belongs to the user.
func openUserCloudFile(path string) (*os.File, error) {
	return os.Open(path)
}
