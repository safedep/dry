package configsync

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/safedep/dry/cloud/internal/cachefile"
)

const (
	// maxPolicySize is the gRPC receive limit of the fetch. A resolved
	// policy is at most 2 MiB, so a larger file is not a policy.
	maxPolicySize = 4 << 20

	// maxStateSize bounds state.json, which holds only metadata.
	maxStateSize = 1 << 20
)

// readCacheFile reads one file of the cache folder. Each read of a cache file
// goes through it. The user owns the folder, and a tool that runs as root
// can read it. Without these checks, a symlink as the cache file makes root
// read a file that the user cannot read, a FIFO or a device blocks the tool,
// and a large file uses all its memory. The checks cover the file only, not
// the folders above it.
func readCacheFile(dir, name string, limit int64) ([]byte, error) {
	path := filepath.Join(dir, name)
	f, info, err := cachefile.OpenRegular(path)
	if err != nil {
		var unsafe *cachefile.UnsafeFileError
		if errors.As(err, &unsafe) {
			return nil, fmt.Errorf("%w: %w", ErrUnsafeFile, err)
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()

	if info.Size() > limit {
		return nil, fmt.Errorf("%w: %s has more than %d bytes", ErrTooLarge, name, limit)
	}

	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: %s has more than %d bytes", ErrTooLarge, name, limit)
	}
	return data, nil
}
