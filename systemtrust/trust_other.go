//go:build !unix && !windows

package systemtrust

import (
	"errors"
	"fmt"
)

// The OS has no owner model that this package reads, so no path passes.
func requireSystemControlled(path string) error {
	return fmt.Errorf("cannot check the owner of %s on this OS: %w", path, errors.ErrUnsupported)
}

func requireExclusiveSystemDir(string) error { return nil }

func requireNoReplace(string) error { return nil }

func resolveSystemControlled(path string) (string, error) {
	return path, requireSystemControlled(path)
}

func requireSystemBinary(path string) error { return RequireManagedFile(path) }
