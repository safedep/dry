//go:build unix

package cloud

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A FIFO at the path of the user cloud file has no writer. A read that
// waits for one blocks every tool that resolves a credential.
func TestReadUserCloudFileDoesNotWaitOnAFIFO(t *testing.T) {
	path := isolateUserDirs(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, syscall.Mkfifo(path, 0o600))

	done := make(chan error, 1)
	go func() {
		_, err := ReadUserCloudFile()
		done <- err
	}()

	select {
	case err := <-done:
		require.ErrorIs(t, err, ErrInvalidUserCloudFile)
		assert.ErrorContains(t, err, "is not a regular file")
	case <-time.After(5 * time.Second):
		// Open the FIFO for writing, so that the blocked read ends.
		if w, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = w.Close()
		}
		require.Fail(t, "the read waits on the FIFO")
	}
}
