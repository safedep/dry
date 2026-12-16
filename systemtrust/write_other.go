//go:build !unix && !windows

package systemtrust

import (
	"errors"
	"fmt"
	"os"
)

func prepareSystemDir(path string) (Prepared, error) {
	return Prepared{}, fmt.Errorf("cannot prepare %s on this OS: %w", path, errors.ErrUnsupported)
}

func systemFileAccess(string, os.FileInfo) bool { return false }

func writeSystemFile(path string, _ []byte) error {
	return fmt.Errorf("cannot write %s on this OS: %w", path, errors.ErrUnsupported)
}

func requireNoFolderACL(string) error { return nil }

func everyoneCanRead(string) bool { return false }
