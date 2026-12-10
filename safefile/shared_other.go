//go:build !unix && !windows

package safefile

import "os"

func openShared(path string) (*os.File, error) { return os.Open(path) }
