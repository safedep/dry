//go:build linux || darwin

package malysisbundle

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFIFOIsNoFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bundle")
	require.NoError(t, syscall.Mkfifo(path, 0600))
	done := make(chan error, 1)
	go func() {
		_, _, err := LookupFile(path, version(npm, "demo", "1.0"))
		done <- err
	}()
	select {
	case err := <-done:
		require.ErrorIs(t, err, ErrNoFile)
	case <-time.After(5 * time.Second):
		t.Fatal("lookup blocked on a FIFO")
	}
}
