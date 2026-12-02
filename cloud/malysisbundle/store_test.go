package malysisbundle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	errorv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/error/v1"
	malysisv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/services/malysis/v1"
	"github.com/oklog/ulid/v2"
	"github.com/safedep/dry/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type manifestFunc func(context.Context, *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error)

func (f manifestFunc) GetMaliciousPackageBundleManifest(ctx context.Context, r *malysisv1.GetMaliciousPackageBundleManifestRequest, _ ...grpc.CallOption) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
	return f(ctx, r)
}

type downloadFunc func(*http.Request) (*http.Response, error)

func (f downloadFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

var publishedAt = time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)

func verdictFile(t *testing.T, n byte) []byte {
	t.Helper()
	var writer Writer
	require.NoError(t, writer.SetPackage(version(npm, "example", "").Package, ulid.ULID{n}))
	return encode(t, &writer)
}

func manifest(data []byte, revision uint64, at time.Time, address string) *malysisv1.GetMaliciousPackageBundleManifestResponse {
	sum := sha256.Sum256(data)
	return &malysisv1.GetMaliciousPackageBundleManifestResponse{Manifest: &malysisv1.MaliciousPackageBundleManifest{
		Revision: revision, GeneratedAt: timestamppb.New(at), Base: &malysisv1.MaliciousPackageBundleManifest_BaseObject{Sha256: sum[:], DownloadUrl: "https://files.example/" + address}}}
}

func published(data []byte, revision uint64, at time.Time) manifestFunc {
	return func(context.Context, *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
		return manifest(data, revision, at, strconv.FormatUint(revision, 10)), nil
	}
}
func response(code int, body []byte) *http.Response {
	return &http.Response{StatusCode: code, ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body))}
}
func newTestStore(t *testing.T, dir string, opts ...StoreOption) *Store {
	t.Helper()
	s, err := NewStore(dir, opts...)
	require.NoError(t, err)
	t.Cleanup(func() {
		if s.ctx.Err() == nil {
			assert.NoError(t, s.Close())
		}
	})
	return s
}
func assertVerdict(t *testing.T, s *Store, wantRev uint64, id byte) LookupResult {
	t.Helper()
	result, err := s.Lookup(version(npm, "example", "1"))
	require.NoError(t, err)
	require.True(t, result.Found)
	assert.Equal(t, wantRev, result.Revision)
	assert.Equal(t, ulid.ULID{id}, result.AnalysisID)
	return result
}

func TestDefaultAndPollingStores(t *testing.T) {
	data := verdictFile(t, 1)
	newData := verdictFile(t, 2)
	dir := t.TempDir()
	downloads := 0
	writer := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(req *http.Request) (*http.Response, error) {
		assert.Empty(t, req.Header.Get("Authorization"))
		downloads++
		return response(200, data), nil
	})))
	defaultReader := newTestStore(t, dir)
	poll := newTestStore(t, dir, WithReaderRefreshInterval(5*time.Millisecond))
	require.Equal(t, State{}, defaultReader.State())
	_, err := poll.Lookup(version(npm, "example", "1"))
	require.ErrorIs(t, err, ErrNoFile)
	first, err := writer.Sync(t.Context(), published(data, 5, publishedAt))
	require.NoError(t, err)
	require.True(t, first.Changed)
	assert.NotEqual(t, CacheToken{}, first.Generation)
	require.Eventually(t, func() bool { return poll.State().Readable }, 3*time.Second, time.Millisecond)
	old := assertVerdict(t, poll, 5, 1)
	assert.False(t, defaultReader.State().Readable)

	later := publishedAt.Add(time.Hour)
	same, err := writer.Sync(t.Context(), published(data, 5, later))
	require.NoError(t, err)
	assert.False(t, same.Changed)
	assert.Equal(t, first.Generation, same.Generation)
	require.Eventually(t, func() bool { return poll.State().GeneratedAt.Equal(later) }, 3*time.Second, time.Millisecond)
	assert.Equal(t, old.Generation, poll.State().Generation)
	assert.Equal(t, 1, downloads)

	data = newData
	replaced, err := writer.Sync(t.Context(), published(data, 5, later))
	require.NoError(t, err)
	require.True(t, replaced.Changed)
	assert.NotEqual(t, same.Generation, replaced.Generation)
	require.Eventually(t, func() bool { return poll.State().Generation != old.Generation }, 3*time.Second, time.Millisecond)
	assertVerdict(t, poll, 5, 2)
	assert.False(t, defaultReader.State().Readable)
	active, err := defaultReader.Sync(t.Context(), published(data, 5, later))
	require.NoError(t, err)
	assert.True(t, active.Changed)
	assertVerdict(t, defaultReader, 5, 2)
	assert.Equal(t, 2, downloads)

	again, err := writer.Sync(t.Context(), published(data, 6, later))
	require.NoError(t, err)
	require.NotEqual(t, replaced.Generation, again.Generation)
	require.Equal(t, 2, downloads)
	require.Eventually(t, func() bool { return poll.State().Revision == 6 }, 3*time.Second, time.Millisecond)
	assert.Equal(t, uint64(5), defaultReader.State().Revision)
	require.NoError(t, poll.Close())
	_, err = poll.Lookup(version(npm, "example", "1"))
	assert.ErrorIs(t, err, os.ErrClosed)
	assert.ErrorIs(t, poll.Close(), os.ErrClosed)
}

func TestRepairWrongKindAndMalformedState(t *testing.T) {
	correct := verdictFile(t, 1)
	wrong := bytes.Clone(correct)
	wrong[13]++
	sum := sha256.Sum256(wrong)
	digest := hex.EncodeToString(sum[:])
	for _, tc := range []struct {
		name    string
		prepare func(*testing.T, string)
	}{
		{"wrong content kind", func(t *testing.T, dir string) {
			require.NoError(t, os.WriteFile(filepath.Join(dir, digest), wrong, 0600))
			require.NoError(t, writeState(dir, diskState{1, 7, publishedAt, digest}))
		}},
		{"unsupported state", func(t *testing.T, dir string) {
			require.NoError(t, writeState(dir, diskState{2, 99, publishedAt, digest}))
		}},
		{"invalid known field after revision and digest", func(t *testing.T, dir string) {
			require.NoError(t, os.WriteFile(filepath.Join(dir, stateName), []byte(`{"revision":99,"sha256":"../untrusted","version":{}}`), 0600))
		}},
		{"missing content", func(t *testing.T, dir string) {
			require.NoError(t, writeState(dir, diskState{1, 7, publishedAt, digest}))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tc.prepare(t, dir)
			s := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(*http.Request) (*http.Response, error) { return response(200, correct), nil })))
			assert.False(t, s.State().Readable)
			_, err := s.Lookup(version(npm, "example", "1"))
			require.ErrorIs(t, err, ErrNoFile)
			got, err := s.Sync(t.Context(), manifestFunc(func(_ context.Context, r *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
				assert.Nil(t, r.HeldRevision)
				assert.EqualValues(t, FormatVersion, r.FormatVersion)
				assert.EqualValues(t, KeyVersion, r.KeyVersion)
				return manifest(correct, 7, publishedAt, "fresh"), nil
			}))
			require.NoError(t, err)
			assert.True(t, got.Readable)
			assertVerdict(t, s, 7, 1)
		})
	}
}

func TestSyncFailureRetainsReaderAndState(t *testing.T) {
	good := verdictFile(t, 1)
	other := verdictFile(t, 2)
	wrong := bytes.Clone(other)
	wrong[13]++
	dir := t.TempDir()
	var body []byte
	code := 200
	writer := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(*http.Request) (*http.Response, error) { return response(code, body), nil })))
	body = good
	old, err := writer.Sync(t.Context(), published(good, 4, publishedAt))
	require.NoError(t, err)
	original, err := os.ReadFile(filepath.Join(dir, stateName))
	require.NoError(t, err)
	for _, tt := range []struct {
		name     string
		code     int
		data     []byte
		manifest manifestFunc
	}{
		{"rpc outage", 200, nil, func(context.Context, *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
			return nil, status.Error(codes.Unavailable, "outage")
		}},
		{"rollback", 200, other, published(other, 3, publishedAt)},
		{"truncated download", 200, other[:100], published(other, 5, publishedAt)},
		{"digest mismatch", 200, good, published(other, 5, publishedAt)},
		{"wrong kind", 200, wrong, published(wrong, 5, publishedAt)},
		{"server unavailable", 500, nil, published(other, 5, publishedAt)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body = tt.data
			code = tt.code
			res, err := writer.Sync(t.Context(), tt.manifest)
			require.Error(t, err)
			assert.Equal(t, old.State, res.State)
			actual, err := os.ReadFile(filepath.Join(dir, stateName))
			require.NoError(t, err)
			assert.Equal(t, original, actual)
			assertVerdict(t, writer, 4, 1)
		})
	}
}

func TestRefreshRetainsReaderAndRepairsSameDigest(t *testing.T) {
	dir := t.TempDir()
	data := verdictFile(t, 1)
	s := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(*http.Request) (*http.Response, error) { return response(200, data), nil })))
	_, err := s.Sync(t.Context(), published(data, 1, publishedAt))
	require.NoError(t, err)
	poll := newTestStore(t, dir, WithReaderRefreshInterval(5*time.Millisecond))
	first := assertVerdict(t, poll, 1, 1)
	good, err := readState(dir)
	require.NoError(t, err)
	bad := good
	bad.Revision = 2
	bad.Digest = strings.Repeat("0", 64)
	require.NoError(t, writeState(dir, bad))
	poll.refresh(openVerified)
	assert.Equal(t, first.State, assertVerdict(t, poll, 1, 1).State)
	require.NoError(t, writeState(dir, good))
	// A bad in-place write spoils all handles on this object. Repair by
	// replacing the digest-named file, even though state names the same digest.
	require.NoError(t, os.WriteFile(filepath.Join(dir, good.Digest), []byte("bad"), 0600))
	fixed, err := s.Sync(t.Context(), published(data, 1, publishedAt))
	require.NoError(t, err)
	require.True(t, fixed.Changed)
	require.Eventually(t, func() bool { return poll.State().Generation != first.Generation }, 3*time.Second, time.Millisecond)
	assertVerdict(t, poll, 1, 1)
}

func TestRepublishWhileAnotherReaderPinsFirstFile(t *testing.T) {
	dir := t.TempDir()
	a, b := verdictFile(t, 1), verdictFile(t, 2)
	payload := a
	s := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(*http.Request) (*http.Response, error) { return response(200, payload), nil })))
	_, err := s.Sync(t.Context(), published(a, 1, publishedAt))
	require.NoError(t, err)
	pinned := newTestStore(t, dir)
	payload = b
	_, err = s.Sync(t.Context(), published(b, 2, publishedAt))
	require.NoError(t, err)
	assertVerdict(t, pinned, 1, 1)
	payload = a
	_, err = s.Sync(t.Context(), published(a, 3, publishedAt))
	require.NoError(t, err)
	assertVerdict(t, s, 3, 1)
	assertVerdict(t, pinned, 1, 1)
}

func TestConcurrentSnapshotResultsAndClose(t *testing.T) {
	dir := t.TempDir()
	a, b := verdictFile(t, 1), verdictFile(t, 2)
	s := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/1" {
			return response(200, a), nil
		}
		return response(200, b), nil
	})))
	_, err := s.Sync(t.Context(), published(a, 1, publishedAt))
	require.NoError(t, err)
	poll := newTestStore(t, dir, WithReaderRefreshInterval(time.Millisecond))
	var wg sync.WaitGroup
	var sawNew atomic.Bool
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				r, err := poll.Lookup(version(npm, "example", "new"))
				if errors.Is(err, os.ErrClosed) {
					return
				}
				if err != nil || !r.Found || r.Revision != uint64(r.AnalysisID[0]) || r.Generation == (CacheToken{}) {
					t.Errorf("inconsistent snapshot: %+v, %v", r, err)
					return
				}
				if r.Revision == 2 {
					sawNew.Store(true)
				}
			}
		}()
	}
	_, err = s.Sync(t.Context(), published(b, 2, publishedAt))
	require.NoError(t, err)
	require.Eventually(t, sawNew.Load, 3*time.Second, time.Millisecond)
	require.NoError(t, poll.Close())
	wg.Wait()
}

func TestShortLivedSignedURL(t *testing.T) {
	dir := t.TempDir()
	payload := verdictFile(t, 1)
	n := 0
	requests := 0
	s := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.Query().Get("secret") == "old" {
			return response(403, nil), nil
		}
		return response(200, payload), nil
	})))
	res, err := s.Sync(t.Context(), manifestFunc(func(context.Context, *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
		n++
		token := "fresh"
		if n == 1 {
			token = "old"
		}
		return manifest(payload, 3, publishedAt, "base?secret="+token), nil
	}))
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.Equal(t, 2, requests)
	assert.Equal(t, publishedAt, res.GeneratedAt)
	body, err := os.ReadFile(filepath.Join(dir, stateName))
	require.NoError(t, err)
	assert.NotContains(t, string(body), "secret")
	assert.NotContains(t, string(body), "http")
}

func TestManifestErrors(t *testing.T) {
	ent := errorv1.ErrorReason_ERROR_REASON_ENTITLEMENT_NOT_AVAILABLE
	typed, err := status.New(codes.PermissionDenied, "typed").WithDetails(&errorv1.ErrorDetail{Reason: ent})
	require.NoError(t, err)
	legacy, err := status.New(codes.PermissionDenied, "legacy").WithDetails(&errdetails.ErrorInfo{Domain: "safedep.io", Reason: "entitlement_not_available"})
	require.NoError(t, err)
	unrelated, err := status.New(codes.PermissionDenied, "foreign").WithDetails(&errdetails.ErrorInfo{Domain: "another.example", Reason: "entitlement_not_available"})
	require.NoError(t, err)
	for _, st := range []*status.Status{typed, legacy} {
		err = manifestError(st.Err())
		assert.ErrorIs(t, err, ErrNotEntitled)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	}
	for _, st := range []*status.Status{unrelated, status.New(codes.PermissionDenied, "generic")} {
		err = manifestError(st.Err())
		assert.NotErrorIs(t, err, ErrNotEntitled)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	}
	assert.ErrorIs(t, manifestError(status.Error(codes.FailedPrecondition, "bad format")), ErrUpgradeRequired)
}

func TestFirstOpenAndSameRevisionRepair(t *testing.T) {
	dir := t.TempDir()
	good := verdictFile(t, 1)
	changed := verdictFile(t, 2) // valid header, changed analysis ID
	hash := sha256.Sum256(good)
	st := diskState{1, 7, publishedAt, hex.EncodeToString(hash[:])}
	empty := newTestStore(t, dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, st.Digest), changed, 0600))
	require.NoError(t, writeState(dir, st))
	empty.refresh(openVerified) // a watcher's first refresh after an empty startup
	assert.False(t, empty.State().Readable)

	s := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(*http.Request) (*http.Response, error) {
		return response(200, good), nil
	})))
	initial := assertVerdict(t, s, 7, 2) // first open only checks structure
	peer := newTestStore(t, dir)
	peerInitial := assertVerdict(t, peer, 7, 2)

	fixed, err := s.Sync(t.Context(), manifestFunc(func(_ context.Context, req *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
		assert.Nil(t, req.HeldRevision, "changed bytes cannot establish a held revision")
		return manifest(good, 7, publishedAt, "repair"), nil
	}))
	require.NoError(t, err)
	require.True(t, fixed.Changed)
	assert.NotEqual(t, initial.Generation, assertVerdict(t, s, 7, 1).Generation)
	peer.refresh(openVerified)
	assert.NotEqual(t, peerInitial.Generation, assertVerdict(t, peer, 7, 1).Generation)
	empty.refresh(openVerified)
	assertVerdict(t, empty, 7, 1)
}

func TestRefreshFollowsConcurrentPublicationOnce(t *testing.T) {
	dir := t.TempDir()
	data := verdictFile(t, 1)
	writer := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(*http.Request) (*http.Response, error) {
		return response(200, data), nil
	})))
	// Leave the short-lived Store cold, then publish A. Force the read of
	// state A and the open of its file to straddle a publication of B.
	s := newTestStore(t, dir)
	_, err := writer.Sync(t.Context(), published(data, 1, publishedAt))
	require.NoError(t, err)
	opens := 0
	s.refresh(func(dir, digest string) (*Reader, error) {
		opens++
		if opens == 1 {
			data = verdictFile(t, 2)
			_, err := writer.Sync(t.Context(), published(data, 2, publishedAt))
			require.NoError(t, err)
		}
		return openPublished(dir, digest)
	})
	require.Equal(t, 2, opens)
	assertVerdict(t, s, 2, 2)

	// If each attempt is overtaken, the call still finishes after two opens.
	data = verdictFile(t, 3)
	_, err = writer.Sync(t.Context(), published(data, 3, publishedAt))
	require.NoError(t, err)
	opens = 0
	s.refresh(func(dir, digest string) (*Reader, error) {
		opens++
		require.LessOrEqual(t, opens, 2)
		next := 3 + opens
		data = verdictFile(t, byte(next))
		_, err := writer.Sync(t.Context(), published(data, uint64(next), publishedAt))
		require.NoError(t, err)
		return openVerified(dir, digest)
	})
	assert.Equal(t, 2, opens)
	assertVerdict(t, s, 2, 2)
}

func TestRefreshWarnings(t *testing.T) {
	var warnings bytes.Buffer
	defer log.SwapGlobalForTest(&warnings)()
	dir := t.TempDir()
	data := verdictFile(t, 1)
	s := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(*http.Request) (*http.Response, error) {
		return response(200, data), nil
	})))
	s.refresh(openVerified)
	assert.Empty(t, warnings.String(), "a cold cache is expected")

	_, err := s.Sync(t.Context(), published(data, 5, publishedAt))
	require.NoError(t, err)
	good, err := readState(dir)
	require.NoError(t, err)
	bad := good
	bad.Revision = 6
	bad.Digest = strings.Repeat("0", 64)
	require.NoError(t, os.WriteFile(filepath.Join(dir, bad.Digest), data, 0600))
	require.NoError(t, writeState(dir, bad))
	for range 3 {
		s.refresh(openVerified)
	}
	assert.Equal(t, 1, strings.Count(warnings.String(), "mismatched Malysis bundle SHA-256"))
	assert.Contains(t, warnings.String(), "active revision 5")
	assertVerdict(t, s, 5, 1)

	require.NoError(t, os.WriteFile(filepath.Join(dir, stateName), []byte("{"), 0600))
	for range 2 {
		s.refresh(openVerified)
	}
	assert.Equal(t, 1, strings.Count(warnings.String(), "unexpected end of JSON input"))
	require.NoError(t, writeState(dir, good))
	s.refresh(openVerified)
	require.NoError(t, writeState(dir, bad))
	s.refresh(openVerified)
	assert.Equal(t, 2, strings.Count(warnings.String(), "mismatched Malysis bundle SHA-256"))
	assertVerdict(t, s, 5, 1)
}
