package malysisbundle

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/safedep/dry/cloud/internal/cachefile"
)

const stateName = "state.json"

type diskState struct {
	Version     int       `json:"version"`
	Revision    uint64    `json:"revision"`
	GeneratedAt time.Time `json:"generated_at"`
	Digest      string    `json:"sha256"`
}

func validDigest(digest string) bool {
	if len(digest) != sha256.Size*2 || digest != strings.ToLower(digest) {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func readState(dir string) (diskState, error) {
	var st diskState
	f, _, err := cachefile.OpenRegular(filepath.Join(dir, stateName))
	if err != nil {
		return diskState{}, err
	}
	const maxStateBytes = 1 << 16
	buf, err := io.ReadAll(io.LimitReader(f, maxStateBytes+1))
	if err = errors.Join(err, f.Close()); err != nil {
		return diskState{}, err
	}
	if len(buf) > maxStateBytes {
		return diskState{}, errors.New("bundle state too large")
	}
	if err := json.Unmarshal(buf, &st); err != nil {
		return diskState{}, err
	}
	if st.Version != 1 || st.Revision == 0 || st.GeneratedAt.IsZero() || !validDigest(st.Digest) {
		return diskState{}, errors.New("invalid or unsupported Malysis bundle state")
	}
	return st, nil
}

func openPublished(dir, digest string) (*Reader, error) {
	if !validDigest(digest) {
		return nil, errors.New("invalid Malysis bundle digest")
	}
	return NewReader(filepath.Join(dir, digest))
}

// Hash the descriptor owned by this reader, so rename cannot swap the header
// we checked for other bytes between open and verification.
func openVerified(dir, digest string) (*Reader, error) {
	r, err := openPublished(dir, digest)
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	if _, err = io.Copy(hash, r.file); err == nil && hex.EncodeToString(hash.Sum(nil)) != digest {
		err = errors.New("mismatched Malysis bundle SHA-256")
	}
	if err != nil {
		return nil, errors.Join(err, r.Close())
	}
	return r, nil
}

func writeState(dir string, st diskState) (err error) {
	tmp, err := os.CreateTemp(dir, ".state-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err = json.NewEncoder(tmp).Encode(st); err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return replaceDurably(tmp.Name(), filepath.Join(dir, stateName))
}

// Reclaim old content and interrupted temporary files. Other Stores may
// still hold their open descriptors. Cleanup can be retried on the next sync.
func removeOld(dir, digest string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var cleanup error
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		name := entry.Name()
		path := filepath.Join(dir, name)
		switch {
		case name != digest && validDigest(name):
			err = removeOldDigest(path)
		case strings.HasPrefix(name, ".bundle-"), strings.HasPrefix(name, ".state-"), strings.HasPrefix(name, ".retired-"):
			err = os.Remove(path)
		default:
			continue
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			cleanup = errors.Join(cleanup, err)
		}
	}
	return cleanup
}

func removeOldDigest(path string) error {
	if runtime.GOOS == "windows" {
		// Free the digest name before unlinking: it may be published again
		// while another Store still holds a delete-pending descriptor.
		retired, err := os.CreateTemp(filepath.Dir(path), ".retired-*")
		if err != nil {
			return err
		}
		if err := retired.Close(); err != nil {
			return err
		}
		if err := os.Rename(path, retired.Name()); err != nil {
			return errors.Join(err, os.Remove(retired.Name()))
		}
		path = retired.Name()
	}
	return os.Remove(path)
}

func (st diskState) checkRevision(revision uint64) error {
	if revision < st.Revision {
		return fmt.Errorf("refusing Malysis bundle revision %d below held revision %d", revision, st.Revision)
	}
	return nil
}

// sameObject compares file identities, not names; an external repair can
// replace the file under the same digest while an old reader is still open.
func sameObject(reader *Reader, other os.FileInfo) bool {
	if reader == nil || other == nil {
		return false
	}
	info, err := reader.file.Stat()
	return err == nil && os.SameFile(info, other)
}

func replaceDurably(temp, dest string) error {
	// Both names belong to the same cache directory. Root.Rename uses
	// POSIX replacement semantics on Windows, where ordinary os.Rename can
	// refuse a digest path pinned by another Store even with delete sharing.
	dir := filepath.Dir(dest)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	err = errors.Join(root.Rename(filepath.Base(temp), filepath.Base(dest)), root.Close())
	if err != nil {
		return err
	}
	return cachefile.SyncDir(dir)
}

// ensureCacheDir flushes the name of each new directory in its parent before
// a publication can rely on it. Existing ancestor directories need no writes.
func ensureCacheDir(dir string, flush func(string) error) error {
	info, err := os.Stat(dir)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("cache path %q is not a directory", dir)
		}
		return nil
	}
	parent := filepath.Dir(dir)
	if !errors.Is(err, os.ErrNotExist) || parent == dir {
		return err
	}
	if err := ensureCacheDir(parent, flush); err != nil {
		return err
	}
	created := true
	if err := os.Mkdir(dir, 0700); err != nil {
		// A concurrent publisher may have created this directory. Flush its
		// name, too, before proceeding to the next child.
		if info, statErr := os.Stat(dir); statErr != nil || !info.IsDir() {
			return err
		}
		created = false
	}
	if err := flush(parent); err != nil {
		if created {
			_ = os.Remove(dir)
		} // Only an empty, unused directory can be removed.
		return err
	}
	return nil
}
