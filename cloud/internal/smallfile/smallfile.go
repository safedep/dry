// Package smallfile reads a config file of a few keys with a size limit. The
// user cloud file and the managed sources are such files. A user or a
// script can put a FIFO, a folder or a large file at the path, and the read
// must not hang the tool or fill its memory.
package smallfile

import (
	"errors"
	"fmt"
	"io"
)

// MaxSize limits the read. A config file of SafeDep holds a few keys.
const MaxSize = 1 << 20

// Read reads the regular file at path, of at most MaxSize bytes. It opens
// the file once and checks the type on the open handle, so the path cannot
// change to another file between the check and the read. The open does not
// wait on a FIFO. A symlink is followed: the owner check of a managed source
// accepts only a link that root owns, and the user cloud file belongs to the
// user.
//
// A missing file gives an error that wraps fs.ErrNotExist.
func Read(path string) ([]byte, error) {
	f, err := open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxSize {
		return nil, fmt.Errorf("is larger than %d bytes", MaxSize)
	}
	return data, nil
}
