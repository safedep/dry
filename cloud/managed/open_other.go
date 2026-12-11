//go:build !unix

package managed

import "os"

func openSource(path string) (*os.File, error) {
	return os.Open(path)
}
