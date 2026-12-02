//go:build linux || darwin

package malysisbundle

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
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

// Replacing a pathname on Unix leaves an open descriptor on the original file.
func TestReaderPinsOpenedFile(t *testing.T) {
	query := version(npm, "demo", "1")
	id := ulid.ULID{1}
	var original, replacement Writer
	require.NoError(t, original.SetVersion(query, id))
	path := storeFile(t, encode(t, &original))
	r, err := NewReader(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, r.Close()) })

	next := filepath.Join(filepath.Dir(path), "next")
	require.NoError(t, os.WriteFile(next, encode(t, &replacement), 0600))
	require.NoError(t, os.Rename(next, path))

	got, hit, err := r.Lookup(query)
	require.NoError(t, err)
	require.True(t, hit)
	require.Equal(t, id, got)
	_, hit, err = LookupFile(path, query)
	require.NoError(t, err)
	require.False(t, hit)
}

func TestSyncRejectsFIFOLock(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "sync.lock"), 0600))
	store := newTestStore(t, dir)
	done := make(chan error, 1)
	go func() { _, err := store.Sync(t.Context(), published(nil, 1, publishedAt)); done <- err }()
	select {
	case err := <-done:
		require.ErrorContains(t, err, "not a regular file")
	case <-time.After(3 * time.Second):
		t.Fatal("sync blocked on FIFO lock")
	}
}
