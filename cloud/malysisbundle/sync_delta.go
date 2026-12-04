package malysisbundle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"

	malysisv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/services/malysis/v1"
)

func (s *Store) reconstruct(ctx context.Context, m *malysisv1.MaliciousPackageBundleManifest, heldRevision uint64, held *Reader) (*Reader, error) {
	delta := m.GetDeltaPack()
	info, err := held.file.Stat()
	if err != nil {
		return nil, err
	}
	pack, err := s.downloadPack(ctx, delta, info.Size())
	if err != nil {
		return nil, err
	}
	if pack.FromRevision() != delta.GetFromRevision() || pack.Revision() != m.GetRevision() {
		return nil, errors.New("delta pack revisions differ from the manifest")
	}
	return s.stageBase(func(dst io.Writer) error {
		return pack.apply(ctx, syncWriter{ctx, dst}, heldRevision, held.file, [sha256.Size]byte(m.GetBase().GetSha256()))
	})
}

// Stage and authenticate bytes before decoding any changes. The pack never
// becomes a persistent object. Its temporary name is reclaimed on restart.
// A pack above maxBytes, the size of the held base, costs more than the full
// base. The limit also bounds the temporary file and the decoded changes.
func (s *Store) downloadPack(ctx context.Context, delta *malysisv1.MaliciousPackageBundleManifest_DeltaPack, maxBytes int64) (_ *DeltaPack, err error) {
	tmp, err := os.CreateTemp(s.dir, ".bundle-*")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, tmp.Close(), os.Remove(tmp.Name())) }()
	err = s.fetchObject(ctx, delta.GetDownloadUrl(), func(body io.Reader, length int64) error {
		hash := sha256.New()
		if err := copyPack(io.MultiWriter(tmp, hash), body, length, maxBytes); err != nil {
			return err
		}
		if !bytes.Equal(hash.Sum(nil), delta.GetSha256()) {
			return errors.New("downloaded Malysis delta pack SHA-256 mismatch")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if _, err = tmp.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return ReadDeltaPack(syncReader{ctx, tmp})
}

// copyPack rejects a declared length above maxBytes before it writes any
// bytes, and stops a chunked HTTP stream one byte past maxBytes.
func copyPack(dst io.Writer, body io.Reader, contentLength, maxBytes int64) error {
	tooLarge := func() error {
		return fmt.Errorf("delta pack download exceeds the held Malysis base size of %d bytes", maxBytes)
	}
	if contentLength > maxBytes {
		return tooLarge()
	}
	want := contentLength
	if contentLength < 0 {
		want = maxBytes
	}
	_, err := io.CopyN(dst, body, want)
	if contentLength < 0 && errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return err
	}
	var extra [1]byte
	_, err = io.ReadFull(body, extra[:])
	switch {
	case errors.Is(err, io.EOF):
		return nil
	case err != nil:
		return err
	case contentLength < 0:
		return tooLarge()
	default:
		return errors.New("download length differs from Malysis delta pack content length")
	}
}

type syncReader struct {
	ctx context.Context
	src io.Reader
}

func (r syncReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

type syncWriter struct {
	ctx context.Context
	dst io.Writer
}

func (w syncWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.dst.Write(p)
}
