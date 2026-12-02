package malysisbundle

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	malysisgrpc "buf.build/gen/go/safedep/api/grpc/go/safedep/services/malysis/v1/malysisv1grpc"
	malysisv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/services/malysis/v1"
	"github.com/safedep/dry/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"
)

type manifestServer struct {
	malysisgrpc.UnimplementedMalwareAnalysisServiceServer
	serve manifestFunc
}

func (s *manifestServer) GetMaliciousPackageBundleManifest(ctx context.Context, r *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
	return s.serve(ctx, r)
}

func TestSyncWithAuthenticatedGRPCClient(t *testing.T) {
	data := verdictFile(t, 1)
	lis := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	calls := 0
	malysisgrpc.RegisterMalwareAnalysisServiceServer(server, &manifestServer{serve: func(ctx context.Context, req *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		assert.Equal(t, []string{"Bearer test-api-credential"}, md.Get("authorization"))
		assert.EqualValues(t, FormatVersion, req.GetFormatVersion())
		assert.EqualValues(t, KeyVersion, req.GetKeyVersion())
		if calls == 0 {
			assert.Nil(t, req.HeldRevision)
		} else {
			assert.EqualValues(t, 12, req.GetHeldRevision())
		}
		calls++
		return manifest(data, 12, publishedAt, "signed?token=short-lived"), nil
	}})
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///test",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	client := malysisgrpc.NewMalwareAnalysisServiceClient(conn)
	downloads := 0
	s := newTestStore(t, t.TempDir(), WithDownloadTransport(downloadFunc(func(req *http.Request) (*http.Response, error) {
		downloads++
		assert.Empty(t, req.Header.Get("authorization"))
		assert.Equal(t, "short-lived", req.URL.Query().Get("token"))
		return response(200, data), nil
	})))
	ctx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer test-api-credential")
	for range 2 {
		result, err := s.Sync(ctx, client)
		require.NoError(t, err)
		assert.Equal(t, publishedAt, result.GeneratedAt)
	}
	assert.Equal(t, 1, downloads)
}

func TestChunkedDownloadLengthAndSecrets(t *testing.T) {
	data := verdictFile(t, 1)
	for _, tt := range []struct {
		name          string
		data          []byte
		expectWritten int
	}{
		{"short", data[:100], 100},
		{"overlong", append(bytes.Clone(data), 1, 2, 3), len(data)},
		{"bad header", bytes.Repeat([]byte{255}, 100), 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resp := response(200, tt.data)
			resp.ContentLength = -1
			var sink bytes.Buffer
			require.Error(t, copyBase(&sink, resp.Body, resp.ContentLength, defaultMaxBaseDownloadBytes))
			assert.Equal(t, tt.expectWritten, sink.Len())
		})
	}
	const secret = "test-presigned-query"
	t.Run("transport error", func(t *testing.T) {
		s := newTestStore(t, t.TempDir(), WithDownloadTransport(downloadFunc(func(req *http.Request) (*http.Response, error) { return nil, fmt.Errorf("failed to fetch %s", req.URL) })))
		_, err := s.Sync(t.Context(), manifestFunc(func(context.Context, *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
			return manifest(data, 1, publishedAt, "object?token="+secret), nil
		}))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), secret)
	})
	t.Run("response body error", func(t *testing.T) {
		s := newTestStore(t, t.TempDir(), WithDownloadTransport(downloadFunc(func(req *http.Request) (*http.Response, error) {
			resp := response(http.StatusOK, data)
			resp.Body = io.NopCloser(io.MultiReader(bytes.NewReader(data[:headerSize]), iotest.ErrReader(fmt.Errorf("reading %s: %w", req.URL, syscall.ECONNRESET))))
			return resp, nil
		})))
		_, err := s.Sync(t.Context(), manifestFunc(func(context.Context, *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
			return manifest(data, 1, publishedAt, "object?token="+secret), nil
		}))
		require.ErrorIs(t, err, syscall.ECONNRESET)
		assert.Contains(t, err.Error(), "files.example")
		assert.NotContains(t, err.Error(), secret)
	})
	t.Run("invalid redirect", func(t *testing.T) {
		s := newTestStore(t, t.TempDir(), WithDownloadTransport(downloadFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"http://%/" + secret}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		})))
		_, err := s.Sync(t.Context(), published(data, 1, publishedAt))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), secret)
	})
}

func TestSyncReclaimsOrphansAfterCrash(t *testing.T) {
	dir := t.TempDir()
	a := verdictFile(t, 1)
	for _, name := range []string{".bundle-orphan", ".state-orphan", ".retired-orphan", "unrelated"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("old"), 0600))
	}
	s := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(*http.Request) (*http.Response, error) { return response(200, a), nil })))
	_, err := s.Sync(t.Context(), published(a, 1, publishedAt))
	require.NoError(t, err)
	for _, name := range []string{".bundle-orphan", ".state-orphan", ".retired-orphan"} {
		_, err = os.Lstat(filepath.Join(dir, name))
		assert.ErrorIs(t, err, os.ErrNotExist)
	}
	_, err = os.Stat(filepath.Join(dir, "unrelated"))
	assert.NoError(t, err)
}

func TestCloseCancelsRPCAndLockWaiter(t *testing.T) {
	dir := t.TempDir()
	s := newTestStore(t, dir)
	waiter := newTestStore(t, dir)
	entered := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := s.Sync(t.Context(), manifestFunc(func(ctx context.Context, _ *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
			close(entered)
			<-ctx.Done()
			return nil, ctx.Err()
		}))
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("RPC did not start")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := waiter.Sync(ctx, manifestFunc(func(context.Context, *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
		return nil, errors.New("unexpected second RPC while locked")
	}))
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, s.Close())
	select {
	case err = <-done:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("sync did not exit")
	}
}

// Re-exec the test binary to exercise the advisory lock between real processes.
func TestCompetingExternalSyncRefusesRollback(t *testing.T) {
	const key = "MALYSIS_BUNDLE_LOCK_TEST_DIR"
	if dir := os.Getenv(key); dir != "" {
		s := newTestStore(t, dir)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "started"), nil, 0600))
		_, err := s.Sync(t.Context(), manifestFunc(func(_ context.Context, r *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
			assert.EqualValues(t, 3, r.GetHeldRevision())
			return manifest(verdictFile(t, 2), 2, publishedAt, "stale"), nil
		}))
		require.ErrorContains(t, err, "below held revision")
		return
	}
	dir := t.TempDir()
	data := verdictFile(t, 3)
	s := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(*http.Request) (*http.Response, error) { return response(200, data), nil })))
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := s.Sync(t.Context(), manifestFunc(func(ctx context.Context, _ *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return manifest(data, 3, publishedAt, "new"), nil
		}))
		done <- err
	}()
	<-entered
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCompetingExternalSyncRefusesRollback$")
	cmd.Env = append(os.Environ(), key+"="+dir)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	require.NoError(t, cmd.Start())
	observed := assert.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(dir, "started")); return err == nil }, 10*time.Second, 5*time.Millisecond)
	close(release)
	require.NoError(t, <-done)
	require.NoError(t, cmd.Wait(), output.String())
	require.True(t, observed)
	assertVerdict(t, s, 3, 3)
}

func TestCacheDirectoryCreationIsDurable(t *testing.T) {
	existing := t.TempDir()
	parent := filepath.Join(existing, "data")
	dir := filepath.Join(parent, "verdicts")
	var synced []string
	flush := func(path string) error { synced = append(synced, path); return nil }
	require.NoError(t, ensureCacheDir(dir, flush))
	assert.Equal(t, []string{existing, parent}, synced)
	synced = nil
	require.NoError(t, ensureCacheDir(dir, flush))
	assert.Empty(t, synced)

	failed := errors.New("flush unavailable")
	fresh := filepath.Join(existing, "fresh", "nested")
	require.ErrorIs(t, ensureCacheDir(fresh, func(string) error { return failed }), failed)
	_, err := os.Stat(filepath.Dir(fresh))
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, ensureCacheDir(fresh, flush))
	assert.Equal(t, []string{existing, filepath.Dir(fresh)}, synced)
}

func TestSyncUsesCallerDeadline(t *testing.T) {
	data := verdictFile(t, 1)
	for _, timeout := range []time.Duration{10 * time.Minute, 3 * time.Hour} {
		t.Run(timeout.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			want, _ := ctx.Deadline()
			s := newTestStore(t, t.TempDir(), WithDownloadTransport(downloadFunc(func(r *http.Request) (*http.Response, error) {
				got, deadlineSet := r.Context().Deadline()
				assert.True(t, deadlineSet)
				assert.Equal(t, want, got)
				return response(200, data), nil
			})))
			_, err := s.Sync(ctx, published(data, 1, publishedAt))
			require.NoError(t, err)
		})
	}
}

func TestStalledDownloadReleasesSyncLockAfterDefaultTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		data := verdictFile(t, 1)
		stalled := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(r *http.Request) (*http.Response, error) {
			reader, writer := io.Pipe()
			go func() {
				_, _ = writer.Write(data[:100])
				<-r.Context().Done()
				_ = writer.CloseWithError(r.Context().Err())
			}()
			return &http.Response{StatusCode: http.StatusOK, Body: reader, ContentLength: -1}, nil
		})))
		start := time.Now()
		_, err := stalled.Sync(t.Context(), published(data, 1, publishedAt))
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 30*time.Minute, time.Since(start))
		next := newTestStore(t, dir, WithDownloadTransport(downloadFunc(func(*http.Request) (*http.Response, error) {
			return response(http.StatusOK, data), nil
		})))
		_, err = next.Sync(t.Context(), published(data, 1, publishedAt))
		require.NoError(t, err)
	})
}

func TestSyncPreservesCallerDeadlineCause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cause := errors.New("caller budget expired")
		ctx, cancel := context.WithTimeoutCause(t.Context(), time.Minute, cause)
		defer cancel()
		s := newTestStore(t, t.TempDir())
		_, err := s.Sync(ctx, manifestFunc(func(ctx context.Context, _ *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
			<-ctx.Done()
			return nil, context.Cause(ctx)
		}))
		require.ErrorIs(t, err, cause)
	})
}

func TestBaseDownloadSizeLimit(t *testing.T) {
	data := verdictFile(t, 1)
	size := int64(len(data))
	for _, limit := range []int64{0, -1} {
		_, err := NewStore(t.TempDir(), WithMaxBaseDownloadBytes(limit))
		require.ErrorContains(t, err, "must be positive")
	}
	for _, length := range []int64{-1, size} {
		var sink bytes.Buffer
		err := copyBase(&sink, bytes.NewReader(data), length, size-1)
		require.ErrorContains(t, err, "exceeds limit")
		assert.Zero(t, sink.Len())
	}
	header := bytes.Clone(data[:headerSize])
	// One extended entry takes the base a byte over the default size limit.
	order.PutUint32(header[16:20], (1<<30)+1-headerSize-fanoutSize)
	s := newTestStore(t, t.TempDir(), WithDownloadTransport(downloadFunc(func(*http.Request) (*http.Response, error) {
		r := response(http.StatusOK, header)
		r.ContentLength = -1
		return r, nil
	})))
	_, err := s.Sync(t.Context(), published(data, 1, publishedAt))
	require.ErrorContains(t, err, "1073741825 exceeds limit of 1073741824 bytes")
	// A caller that raises the limit accepts the same dimensions and proceeds
	// to the body. Supplying only the header avoids a gigabyte allocation.
	larger := newTestStore(t, t.TempDir(), WithMaxBaseDownloadBytes(2<<30), WithDownloadTransport(s.transport))
	_, err = larger.Sync(t.Context(), published(data, 1, publishedAt))
	require.ErrorIs(t, err, io.EOF)

	for _, limit := range []int64{size - 1, size} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			store := newTestStore(t, t.TempDir(), WithMaxBaseDownloadBytes(limit), WithDownloadTransport(downloadFunc(func(*http.Request) (*http.Response, error) {
				return response(http.StatusOK, data), nil
			})))
			result, err := store.Sync(t.Context(), published(data, 1, publishedAt))
			if limit < size {
				require.ErrorContains(t, err, "exceeds limit")
				assert.False(t, result.Readable)
				return
			}
			require.NoError(t, err)
			assert.True(t, result.Readable)
		})
	}
}

func TestRejectedSignedURLReportsStatusAndHost(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusGone} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			attempts := 0
			data := verdictFile(t, 1)
			s := newTestStore(t, t.TempDir(), WithDownloadTransport(downloadFunc(func(*http.Request) (*http.Response, error) {
				return response(code, nil), nil
			})))
			_, err := s.Sync(t.Context(), manifestFunc(func(context.Context, *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
				attempts++
				return manifest(data, 1, publishedAt, "private-path?signature=secret"), nil
			}))
			require.ErrorIs(t, err, errExpiredURL)
			assert.Contains(t, err.Error(), fmt.Sprintf("HTTP %d", code))
			assert.Contains(t, err.Error(), "files.example")
			assert.NotContains(t, err.Error(), "private-path")
			assert.NotContains(t, err.Error(), "secret")
			assert.Equal(t, 2, attempts)
		})
	}
}

func TestDownloadReportsSafeNetworkCause(t *testing.T) {
	const secret = "custom-signed-url-or-credential"
	cases := []struct {
		name  string
		cause error
		want  string
	}{
		{"DNS", &net.DNSError{Err: secret, Name: secret, Server: secret, IsNotFound: true}, "DNS name not found"},
		{"proxy", &net.OpError{Op: "proxyconnect", Net: secret, Err: fmt.Errorf("%s: %w", secret, syscall.ECONNREFUSED)}, "proxyconnect"},
		{"TLS authority", &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{Cert: &x509.Certificate{}}}, "unknown authority"},
		{"TLS hostname", x509.HostnameError{Host: secret, Certificate: &x509.Certificate{}}, "hostname mismatch"},
		{"TLS record", tls.RecordHeaderError{Msg: secret}, "invalid TLS record"},
		{"timeout", context.DeadlineExceeded, "deadline exceeded"},
		{"unknown", errors.New(secret), "transport failure"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := verdictFile(t, 1)
			s := newTestStore(t, t.TempDir(), WithDownloadTransport(downloadFunc(func(r *http.Request) (*http.Response, error) {
				return nil, &url.Error{Op: secret, URL: r.URL.String(), Err: tc.cause}
			})))
			_, err := s.Sync(t.Context(), manifestFunc(func(context.Context, *malysisv1.GetMaliciousPackageBundleManifestRequest) (*malysisv1.GetMaliciousPackageBundleManifestResponse, error) {
				return manifest(data, 1, publishedAt, "base?signature="+secret), nil
			}))
			require.ErrorContains(t, err, "files.example")
			assert.Contains(t, err.Error(), tc.want)
			assert.NotContains(t, err.Error(), secret)
			switch tc.name {
			case "DNS":
				var dns *net.DNSError
				require.ErrorAs(t, err, &dns)
				assert.True(t, dns.IsNotFound)
			case "proxy":
				assert.ErrorIs(t, err, syscall.ECONNREFUSED)
			case "TLS authority":
				var unknown x509.UnknownAuthorityError
				require.ErrorAs(t, err, &unknown)
				require.NotNil(t, unknown.Cert)
				assert.Empty(t, unknown.Cert.Subject.CommonName)
			case "timeout":
				assert.ErrorIs(t, err, context.DeadlineExceeded)
			}
		})
	}
}

func TestSyncCleanupAfterPublication(t *testing.T) {
	var warnings bytes.Buffer
	defer log.SwapGlobalForTest(&warnings)()
	cleanup := errors.New("close failure")
	var success error
	finishSync(&success, "closing held bundle", cleanup)
	require.NoError(t, success)
	assert.Contains(t, warnings.String(), "closing held bundle")
	assert.Contains(t, warnings.String(), "close failure")
	warnings.Reset()
	primary := errors.New("publish failure")
	err := primary
	finishSync(&err, "closing held bundle", cleanup)
	assert.ErrorIs(t, err, primary)
	assert.ErrorIs(t, err, cleanup)
	assert.Empty(t, warnings.String())
}
