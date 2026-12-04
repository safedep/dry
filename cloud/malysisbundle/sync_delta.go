package malysisbundle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"

	malysisv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/services/malysis/v1"
)

func (s *Store) reconstruct(ctx context.Context, m *malysisv1.MaliciousPackageBundleManifest, heldRevision uint64, held *Reader) (*Reader, error) {
	delta := m.GetDeltaPack()
	pack, err := s.downloadPack(ctx, delta)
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
func (s *Store) downloadPack(ctx context.Context, delta *malysisv1.MaliciousPackageBundleManifest_DeltaPack) (_ *DeltaPack, err error) {
	tmp, err := os.CreateTemp(s.dir, ".bundle-*")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, tmp.Close(), os.Remove(tmp.Name())) }()
	err = s.fetchObject(ctx, delta.GetDownloadUrl(), func(body io.Reader, length int64) error {
		hash := sha256.New()
		dst := io.MultiWriter(tmp, hash)
		if length < 0 {
			if _, err := io.Copy(dst, body); err != nil {
				return err
			}
		} else {
			if _, err := io.CopyN(dst, body, length); err != nil {
				return err
			}
			var extra [1]byte
			if _, err := io.ReadFull(body, extra[:]); err != io.EOF {
				if err != nil {
					return err
				}
				return errors.New("download length differs from Malysis delta pack content length")
			}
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
