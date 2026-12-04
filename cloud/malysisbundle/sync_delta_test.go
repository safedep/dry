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
	"strings"
	"testing"

	malysisv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/services/malysis/v1"
	"github.com/safedep/dry/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"
)

// Seed an installed immutable base without making a network request.
func installBase(t *testing.T, dir string, revision uint64, data []byte) diskState {
	t.Helper()
	sum := sha256.Sum256(data)
	st := diskState{Version: 1, Revision: revision, GeneratedAt: publishedAt, Digest: hex.EncodeToString(sum[:])}
	require.NoError(t, os.WriteFile(filepath.Join(dir, st.Digest), data, 0600))
	require.NoError(t, writeState(dir, st))
	return st
}

func rollingPack(t *testing.T, from uint64, files ...[]byte) []byte {
	t.Helper()
	pack, err := NewDeltaPack(from, sha256.Sum256(files[0]))
	require.NoError(t, err)
	for i := 1; i < len(files); i++ {
		require.NoError(t, pack.Append(from+uint64(i), publishedAt, bytes.NewReader(files[i-1]), bytes.NewReader(files[i])))
	}
	return packBytes(t, pack)
}

func withDelta(base, pack []byte, from, revision uint64) *malysisv1.GetMaliciousPackageBundleManifestResponse {
	m := manifest(base, revision, publishedAt, "base?token=base-secret")
	sum := sha256.Sum256(pack)
	m.Manifest.DeltaPack = &malysisv1.MaliciousPackageBundleManifest_DeltaPack{
		FromRevision: from, Sha256: sum[:], DownloadUrl: "https://files.example/pack?token=pack-secret",
	}
	return m
}

func TestSyncReconstructsVerifiedDelta(t *testing.T) {
	one, two, three := verdictFile(t, 1), verdictFile(t, 2), verdictFile(t, 3)
	pack := rollingPack(t, 1, one, two, three)
	for i, held := range [][]byte{one, two} {
		t.Run([]string{"starting revision", "interior revision"}[i], func(t *testing.T) {
			rev := uint64(i + 1)
			dir := t.TempDir()
			installBase(t, dir, rev, held)
			peer := newTestStore(t, dir)
			var paths []string
			s := newTestStore(t, dir, WithMaxBaseDownloadBytes(1), WithDownloadTransport(downloadFunc(func(req *http.Request) (*http.Response, error) {
				paths = append(paths, req.URL.Path)
				require.Equal(t, "/pack", req.URL.Path)
				assert.Empty(t, req.Header.Get("Authorization"))
				resp := response(http.StatusOK, pack)
				resp.ContentLength = -1 // chunked
				return resp, nil
			})))
			old := s.State()
			ctx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer rpc-only")
			result, err := s.Sync(ctx, manifestFunc(func(ctx context.Context, req *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
				md, _ := metadata.FromOutgoingContext(ctx)
				assert.Equal(t, []string{"Bearer rpc-only"}, md.Get("authorization"))
				assert.Equal(t, rev, req.GetHeldRevision())
				return withDelta(three, pack, 1, 3), nil
			}))
			require.NoError(t, err)
			assert.Equal(t, []string{"/pack"}, paths)
			assert.True(t, result.Changed)
			assert.NotEqual(t, old.Generation, result.Generation)
			assert.Equal(t, result.State, assertVerdict(t, s, 3, 3).State)
			st, err := readState(dir)
			require.NoError(t, err)
			installed, err := os.ReadFile(filepath.Join(dir, st.Digest))
			require.NoError(t, err)
			assert.Equal(t, three, installed)
			assertVerdict(t, peer, rev, byte(rev))
			peer.refresh(openVerified)
			assertVerdict(t, peer, 3, 3)
			stateJSON, err := os.ReadFile(filepath.Join(dir, stateName))
			require.NoError(t, err)
			assert.NotContains(t, string(stateJSON), "secret")
			temps, err := filepath.Glob(filepath.Join(dir, ".bundle-*"))
			require.NoError(t, err)
			assert.Empty(t, temps)
		})
	}
}

func TestSyncSkipsIneligibleDelta(t *testing.T) {
	one, two := verdictFile(t, 1), verdictFile(t, 2)
	pack := rollingPack(t, 1, one, two)
	for _, tc := range []struct {
		name                         string
		held, from, target           uint64
		data                         []byte
		missing, invalidSHA, corrupt bool
		want                         []string
	}{
		{name: "cold", from: 1, target: 2, data: two, want: []string{"/base"}},
		{name: "absent", held: 1, from: 1, target: 2, data: two, missing: true, want: []string{"/base"}},
		{name: "out of window", held: 1, from: 2, target: 3, data: two, want: []string{"/base"}},
		{name: "empty pack window", held: 1, from: 2, target: 2, data: two, want: []string{"/base"}},
		{name: "same revision repair", held: 1, from: 1, target: 1, data: two, want: []string{"/base"}},
		{name: "matching digest", held: 1, from: 1, target: 1, data: one},
		{name: "new revision matching digest", held: 1, from: 1, target: 2, data: one},
		{name: "invalid starting revision", held: 1, target: 2, data: two, want: []string{"/base"}},
		{name: "invalid pack digest", held: 1, from: 1, target: 2, data: two, invalidSHA: true, want: []string{"/base"}},
		{name: "unverified held bytes", held: 1, from: 1, target: 2, data: two, corrupt: true, want: []string{"/base"}},
		{name: "rollback", held: 2, from: 1, target: 1, data: two},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.held > 0 {
				st := installBase(t, dir, tc.held, one)
				if tc.corrupt {
					require.NoError(t, os.WriteFile(filepath.Join(dir, st.Digest), two, 0600))
				}
			}
			var got []string
			s := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(r *http.Request) (*http.Response, error) {
				got = append(got, r.URL.Path)
				return response(200, tc.data), nil
			})))
			result, err := s.Sync(t.Context(), manifestFunc(func(_ context.Context, r *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
				if tc.held == 0 || tc.corrupt {
					assert.Nil(t, r.HeldRevision)
				} else {
					assert.Equal(t, tc.held, r.GetHeldRevision())
				}
				m := withDelta(tc.data, pack, tc.from, tc.target)
				if tc.missing {
					m.Manifest.DeltaPack = nil
				}
				if tc.invalidSHA {
					m.Manifest.DeltaPack.Sha256 = []byte("invalid")
				}
				return m, nil
			}))
			assert.Equal(t, tc.want, got)
			if tc.target < tc.held {
				require.Error(t, err)
				assert.Equal(t, tc.held, result.Revision)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.target, result.Revision)
		})
	}
}

func TestSyncFallsBackFromUnusableDelta(t *testing.T) {
	one, two, three := verdictFile(t, 1), verdictFile(t, 2), verdictFile(t, 3)
	valid := rollingPack(t, 1, one, two)
	future := bytes.Clone(valid)
	future[9]++
	invalid := bytes.Clone(valid)
	invalid[len(invalid)-1]++ // operations now reconstruct bytes different from the advertised target
	cases := []struct {
		name                                     string
		blob                                     []byte
		badSHA, badURL, badHTTP, short, trailing bool
		held, from, target                       uint64
	}{
		{name: "unsupported wire version", blob: future, held: 1, from: 1, target: 2},
		{name: "malformed", blob: []byte("bad"), held: 1, from: 1, target: 2},
		{name: "incorrect pack SHA", blob: valid, badSHA: true, held: 1, from: 1, target: 2},
		{name: "malformed URL", blob: valid, badURL: true, held: 1, from: 1, target: 2},
		{name: "unavailable", blob: valid, badHTTP: true, held: 1, from: 1, target: 2},
		{name: "short", blob: valid, short: true, held: 1, from: 1, target: 2},
		{name: "overlong", blob: valid, trailing: true, held: 1, from: 1, target: 2},
		{name: "wrong start", blob: rollingPack(t, 2, one, two), held: 2, from: 1, target: 3},
		{name: "wrong end", blob: valid, held: 1, from: 1, target: 3},
		{name: "different held history", blob: rollingPack(t, 1, three, two), held: 1, from: 1, target: 2},
		{name: "different target history", blob: rollingPack(t, 1, one, three), held: 1, from: 1, target: 2},
		{name: "reconstructed SHA mismatch", blob: invalid, held: 1, from: 1, target: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			defer log.SwapGlobalForTest(&logs)()
			dir := t.TempDir()
			installBase(t, dir, tc.held, one)
			var paths []string
			s := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(r *http.Request) (*http.Response, error) {
				paths = append(paths, r.URL.Path)
				if r.URL.Path == "/base" {
					return response(200, two), nil
				}
				if tc.badHTTP {
					return nil, errors.New(r.URL.String())
				}
				resp := response(200, tc.blob)
				if tc.short {
					resp.ContentLength++
				}
				if tc.trailing {
					resp.ContentLength--
				}
				return resp, nil
			})))
			_, err := s.Sync(t.Context(), manifestFunc(func(context.Context, *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
				m := withDelta(two, tc.blob, tc.from, tc.target)
				if tc.badSHA {
					m.Manifest.DeltaPack.Sha256[0]++
				}
				if tc.badURL {
					m.Manifest.DeltaPack.DownloadUrl = "http://files.example/pack?token=pack-secret"
				}
				return m, nil
			}))
			require.NoError(t, err)
			want := []string{"/pack", "/base"}
			if tc.badURL {
				want = []string{"/base"}
			}
			assert.Equal(t, want, paths)
			assertVerdict(t, s, tc.target, 2)
			assert.NotContains(t, logs.String(), "pack-secret")
			assert.NotContains(t, logs.String(), "base-secret")
		})
	}
}

type countingBody struct {
	size int64
	read *int64
}

func (b countingBody) Read(p []byte) (int, error) {
	if b.size <= *b.read {
		return 0, io.EOF
	}
	n := min(int64(len(p)), b.size-*b.read)
	clear(p[:n])
	*b.read += n
	return int(n), nil
}

func TestSyncLimitsDeltaPackToHeldBaseSize(t *testing.T) {
	one, two := verdictFile(t, 1), verdictFile(t, 2)
	held := int64(len(one))
	cases := []struct {
		name          string
		size, maxRead int64
		chunked       bool
	}{
		{name: "declared length above the held base", size: 4 * held, maxRead: 0},
		{name: "chunked body above the held base", size: 4 * held, maxRead: held + 1, chunked: true},
		{name: "chunked body of the held base size", size: held, maxRead: held, chunked: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			defer log.SwapGlobalForTest(&logs)()
			dir := t.TempDir()
			installBase(t, dir, 1, one)
			var packRead int64
			var paths []string
			s := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(r *http.Request) (*http.Response, error) {
				paths = append(paths, r.URL.Path)
				if r.URL.Path == "/base" {
					return response(200, two), nil
				}
				resp := &http.Response{StatusCode: 200, ContentLength: tc.size, Body: io.NopCloser(countingBody{tc.size, &packRead})}
				if tc.chunked {
					resp.ContentLength = -1
				}
				return resp, nil
			})))
			_, err := s.Sync(t.Context(), manifestFunc(func(context.Context, *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
				return withDelta(two, []byte("pack"), 1, 2), nil
			}))
			require.NoError(t, err)
			assert.Equal(t, []string{"/pack", "/base"}, paths)
			assert.Equal(t, tc.maxRead, packRead)
			assert.Equal(t, tc.size > held, strings.Contains(logs.String(), "exceeds the held Malysis base size"))
			assertVerdict(t, s, 2, 2)
		})
	}
}

func TestDeltaURLRenewalAndFailureRetention(t *testing.T) {
	one, two, three := verdictFile(t, 1), verdictFile(t, 2), verdictFile(t, 3)
	pack := rollingPack(t, 1, one, two)
	newPack := rollingPack(t, 1, one, two, three)
	for _, tc := range []struct {
		name                   string
		packStatus, baseStatus []int
		want                   []string
		fail, corrupt          bool
	}{
		{"fresh pack can advance the revision", []int{403, 200}, nil, []string{"/pack", "/pack"}, false, false},
		{"expired twice uses fresh full base", []int{401, 410}, []int{200}, []string{"/pack", "/pack", "/base"}, false, false},
		{"expired pack and base stop after one renewal", []int{403, 403}, []int{403}, []string{"/pack", "/pack", "/base"}, true, false},
		{"expired fallback uses only fresh base", []int{200}, []int{403, 200}, []string{"/pack", "/base", "/base"}, false, true},
		{"corrupt pack and base retain held state", []int{200}, []int{200}, []string{"/pack", "/base"}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			installed := installBase(t, dir, 1, one)
			stateBytes, err := os.ReadFile(filepath.Join(dir, stateName))
			require.NoError(t, err)
			var paths []string
			rpcs, packs, bases := 0, 0, 0
			s := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(req *http.Request) (*http.Response, error) {
				paths = append(paths, req.URL.Path)
				if req.URL.Path == "/pack" {
					require.Less(t, packs, len(tc.packStatus))
					status := tc.packStatus[packs]
					packs++
					data := pack
					if rpcs == 2 {
						data = newPack
					}
					if tc.corrupt {
						data = []byte("bad pack")
					}
					return response(status, data), nil
				}
				require.Equal(t, "/base", req.URL.Path)
				require.Less(t, bases, len(tc.baseStatus))
				status := tc.baseStatus[bases]
				bases++
				data := two
				if rpcs == 2 {
					data = three
				}
				if tc.fail {
					data = []byte("bad base")
				}
				return response(status, data), nil
			})))
			old := s.State()
			result, err := s.Sync(t.Context(), manifestFunc(func(_ context.Context, r *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
				rpcs++
				require.LessOrEqual(t, rpcs, 2)
				assert.EqualValues(t, 1, r.GetHeldRevision())
				if rpcs == 1 {
					return withDelta(two, pack, 1, 2), nil
				}
				return withDelta(three, newPack, 1, 3), nil
			}))
			assert.Equal(t, tc.want, paths)
			temps, globErr := filepath.Glob(filepath.Join(dir, ".bundle-*"))
			require.NoError(t, globErr)
			assert.Empty(t, temps)
			if tc.fail {
				require.Error(t, err)
				assert.Equal(t, old, result.State)
				assert.False(t, result.Changed)
				content, err := os.ReadFile(filepath.Join(dir, stateName))
				require.NoError(t, err)
				assert.Equal(t, stateBytes, content)
				content, err = os.ReadFile(filepath.Join(dir, installed.Digest))
				require.NoError(t, err)
				assert.Equal(t, one, content)
				assertVerdict(t, s, 1, 1)
				return
			}
			require.NoError(t, err)
			assertVerdict(t, s, 3, 3)
		})
	}
}

type cancelAtEOF struct {
	io.ReaderAt
	cancel context.CancelFunc
}

func (r cancelAtEOF) ReadAt(p []byte, off int64) (int, error) {
	n, err := r.ReaderAt.ReadAt(p, off)
	if errors.Is(err, io.EOF) {
		r.cancel()
	}
	return n, err
}

func TestCancelAdditionOnlyDelta(t *testing.T) {
	empty := encode(t, &Writer{})
	next := verdictFile(t, 1)
	pack, err := ReadDeltaPack(bytes.NewReader(rollingPack(t, 1, empty, next)))
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var dst bytes.Buffer
	// Once the empty held file reaches EOF, all remaining records are supplied
	// by the pack. The count pass must see cancellation before producing bytes.
	err = pack.apply(ctx, &dst, 1, cancelAtEOF{bytes.NewReader(empty), cancel}, sha256.Sum256(next))
	require.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, dst.Len())
	_, err = (syncWriter{ctx, &dst}).Write(next)
	require.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, dst.Len())
}

func TestCanceledPackRequestSkipsFallback(t *testing.T) {
	dir := t.TempDir()
	one, two := verdictFile(t, 1), verdictFile(t, 2)
	installBase(t, dir, 1, one)
	pack := rollingPack(t, 1, one, two)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var paths []string
	s := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.Path)
		cancel()
		return response(200, pack), nil
	})))
	old := s.State()
	res, err := s.Sync(ctx, manifestFunc(func(context.Context, *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
		return withDelta(two, pack, 1, 2), nil
	}))
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, []string{"/pack"}, paths)
	assert.Equal(t, old, res.State)
	assertVerdict(t, s, 1, 1)
	temps, err := filepath.Glob(filepath.Join(dir, ".bundle-*"))
	require.NoError(t, err)
	assert.Empty(t, temps)
}
