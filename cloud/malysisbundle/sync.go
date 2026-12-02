package malysisbundle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	errorv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/error/v1"
	malysisv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/services/malysis/v1"

	"github.com/safedep/dry/cloud/internal/cachefile"
	"github.com/safedep/dry/usefulerror"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ManifestClient is the method used from an authenticated MalwareAnalysisServiceClient.
type ManifestClient interface {
	GetMaliciousPackageBundleManifest(context.Context, *malysisv1.GetMaliciousPackageBundleManifestRequest, ...grpc.CallOption) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error)
}

// ErrNotEntitled means the manifest RPC identified the tenant's missing entitlement.
var ErrNotEntitled = errors.New("missing Malysis bundle entitlement")

// ErrUpgradeRequired means the service no longer provides this reader's version pair.
var ErrUpgradeRequired = errors.New("upgrade required for the Malysis bundle")

func manifestError(err error) error {
	switch status.Code(err) {
	case codes.FailedPrecondition:
		return fmt.Errorf("%w: %w", ErrUpgradeRequired, err)
	case codes.PermissionDenied:
		typed, ok := usefulerror.DetailAs[*errorv1.ErrorDetail](err)
		if ok && typed.GetReason() != errorv1.ErrorReason_ERROR_REASON_UNSPECIFIED {
			if typed.GetReason() != errorv1.ErrorReason_ERROR_REASON_ENTITLEMENT_NOT_AVAILABLE {
				return err
			}
		} else {
			info, ok := usefulerror.DetailAs[*errdetails.ErrorInfo](err)
			if !ok || info.GetDomain() != usefulerror.DefaultErrorDomain || info.GetReason() != "entitlement_not_available" {
				return err
			}
		}
		return fmt.Errorf("%w: %w", ErrNotEntitled, err)
	}
	return err
}

// Sync fetches the manifest through the caller's authenticated client, verifies
// the full base when needed, and atomically activates the result. Its State on
// failure describes the reader still available for lookups.
func (s *Store) Sync(ctx context.Context, client ManifestClient) (result SyncResult, err error) {
	s.lifetime.RLock()
	defer s.lifetime.RUnlock()
	defer func() {
		if err != nil && !result.Changed {
			result.State = s.State()
		}
	}()
	if s.ctx.Err() != nil {
		return result, os.ErrClosed
	}
	if client == nil {
		return result, errors.New("missing Malysis manifest client")
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	defer func() { stop(); cancel() }()
	if err := ensureCacheDir(filepath.Clean(s.dir), cachefile.SyncDir); err != nil {
		return result, err
	}

	// An OS lock coordinates distinct Stores and processes. A slower sync
	// cannot commit its old manifest after a newer writer has published.
	lockPath := filepath.Join(s.dir, "sync.lock")
	if info, statErr := os.Lstat(lockPath); statErr == nil && !info.Mode().IsRegular() {
		return result, errors.New("invalid Malysis sync lock: not a regular file")
	} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return result, statErr
	}
	lock := newSyncLock(lockPath)
	ok, err := lock.TryLockContext(ctx, 25*time.Millisecond)
	if err != nil {
		return result, err
	}
	if !ok {
		return result, ctx.Err()
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	disk, stateErr := readState(s.dir)
	if stateErr != nil {
		disk = diskState{}
	}
	req := &malysisv1.GetMaliciousPackageBundleManifestRequest{FormatVersion: FormatVersion, KeyVersion: KeyVersion}
	var held *Reader
	if disk.Revision != 0 {
		held, _ = openVerified(s.dir, disk.Digest)
		if held != nil {
			req.HeldRevision = &disk.Revision
			defer func() {
				if held != nil {
					err = errors.Join(err, held.Close())
				}
			}()
		}
	}

	for attempt := 0; ; attempt++ {
		response, err := client.GetMaliciousPackageBundleManifest(ctx, req)
		if err != nil {
			return result, manifestError(err)
		}
		manifest := response.GetManifest()
		next, err := publishedState(manifest)
		if err != nil {
			return result, err
		}
		if held != nil && next.Revision < disk.Revision {
			return result, disk.checkRevision(next.Revision)
		}
		if s.State().Revision > next.Revision {
			return result, errors.New("refusing older manifest than the active reader")
		}

		var replacement *Reader
		downloaded := held == nil || disk.Digest != next.Digest
		if downloaded {
			replacement, err = s.download(ctx, manifest.GetBase().GetDownloadUrl(), next.Digest)
			if attempt == 0 && errors.Is(err, errExpiredURL) {
				continue
			}
			if err != nil {
				return result, err
			}
		} else {
			replacement, held = held, nil
		}
		return s.publish(ctx, next, replacement, downloaded)
	}
}

func publishedState(m *malysisv1.MaliciousPackageBundleManifest) (diskState, error) {
	if m.GetRevision() == 0 || m.GetGeneratedAt().CheckValid() != nil || m.GetGeneratedAt().AsTime().IsZero() ||
		len(m.GetBase().GetSha256()) != sha256.Size {
		return diskState{}, errors.New("invalid Malysis bundle manifest")
	}
	return diskState{Version: 1, Revision: m.GetRevision(), GeneratedAt: m.GetGeneratedAt().AsTime(), Digest: hex.EncodeToString(m.GetBase().GetSha256())}, nil
}

func (s *Store) publish(ctx context.Context, next diskState, reader *Reader, downloaded bool) (SyncResult, error) {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	if downloaded {
		tempName := reader.file.Name()
		defer func() { _ = os.Remove(tempName) }()
	}
	if err := ctx.Err(); err != nil {
		return SyncResult{}, errors.Join(err, reader.Close())
	}
	if err := s.disk.checkRevision(next.Revision); err != nil {
		return SyncResult{}, errors.Join(err, reader.Close())
	}
	info, err := reader.file.Stat()
	if err != nil {
		return SyncResult{}, errors.Join(err, reader.Close())
	}
	if !downloaded && s.disk.Digest == next.Digest && sameObject(s.reader, info) {
		if err := reader.Close(); err != nil {
			return SyncResult{}, err
		}
		reader = nil
	}
	if downloaded {
		if err := replaceDurably(reader.file.Name(), filepath.Join(s.dir, next.Digest)); err != nil {
			return SyncResult{}, errors.Join(err, reader.Close())
		}
	}
	if err := writeState(s.dir, next); err != nil {
		if reader != nil {
			err = errors.Join(err, reader.Close())
		}
		return SyncResult{}, err
	}
	result := s.activate(next, reader)
	removeOld(s.dir, next.Digest)
	return result, nil
}

var errExpiredURL = errors.New("signed Malysis bundle URL rejected")

func (s *Store) download(ctx context.Context, address, digest string) (*Reader, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("invalid signed HTTPS download URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errors.New("invalid signed HTTPS download request")
	}
	// Never send the RPC credentials, follow redirects, or put the signed URL
	// into a returned error. The manifest service can issue a fresh URL.
	downloadCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	response, err := s.transport.RoundTrip(req.WithContext(downloadCtx))
	if err != nil {
		if downloadCtx.Err() != nil {
			return nil, downloadCtx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, context.DeadlineExceeded
		}
		if errors.Is(err, context.Canceled) {
			return nil, context.Canceled
		}
		return nil, errors.New("failed to download Malysis bundle")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusGone {
		return nil, errExpiredURL
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected HTTP %d from Malysis bundle download", response.StatusCode)
	}
	tmp, err := os.CreateTemp(s.dir, ".bundle-*")
	if err != nil {
		return nil, err
	}
	keepTemp := false
	defer func() {
		if !keepTemp {
			_ = os.Remove(tmp.Name())
		}
	}()
	h := sha256.New()
	if err = copyBase(io.MultiWriter(tmp, h), response); err == nil && hex.EncodeToString(h.Sum(nil)) != digest {
		err = errors.New("downloaded Malysis bundle SHA-256 mismatch")
	}
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return nil, err
	}
	reader, err := NewReader(tmp.Name())
	if err != nil {
		return nil, err
	}
	keepTemp = true
	return reader, nil
}

// copyBase validates the header before writing any bytes and caps even a
// chunked HTTP stream at the file size declared by its checked dimensions.
func copyBase(dst io.Writer, resp *http.Response) error {
	var header [headerSize]byte
	if _, err := io.ReadFull(resp.Body, header[:]); err != nil {
		return err
	}
	_, size, err := decodeHeader(header)
	if err != nil {
		return err
	}
	if resp.ContentLength >= 0 && resp.ContentLength != size {
		return errors.New("download length differs from Malysis bundle header")
	}
	if _, err = dst.Write(header[:]); err != nil {
		return err
	}
	if _, err = io.CopyN(dst, resp.Body, size-headerSize); err != nil {
		return err
	}
	var extra [1]byte
	if _, err = io.ReadFull(resp.Body, extra[:]); err == nil {
		return errors.New("unexpected bytes after Malysis bundle")
	}
	if !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}
