package verifier

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sigstore/sigstore-go/pkg/tuf"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/theupdateframework/go-tuf/v2/metadata"
)

// A TUF server that sends the headers and then stops must not block a tool
// forever. The deadline of the caller ends the fetch, and the error says so.
func TestFetchTrustedRootContextStopsAtTheDeadline(t *testing.T) {
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(stop) })

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	opts := tuf.DefaultOptions().WithCachePath(t.TempDir()).WithRepositoryBaseURL(srv.URL)

	start := time.Now()
	tr, err := fetchTrustedRootContext(ctx, opts, nil)
	assert.Nil(t, tr)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 5*time.Second)
}

// TUF names the most bytes that each file may have. A server that sends
// more must not make the tool read an unbounded body. A 404 ends the root
// update of TUF, so the fetcher must report the status as go-tuf does.
func TestContextFetcherDownloadFile(t *testing.T) {
	const maxLength = 10
	cases := []struct {
		name    string
		status  int
		body    string
		want    string
		wantErr error
	}{
		{name: "a body of the most bytes", status: http.StatusOK, body: strings.Repeat("a", maxLength), want: strings.Repeat("a", maxLength)},
		{name: "a body larger than the most bytes", status: http.StatusOK, body: strings.Repeat("a", maxLength+1), wantErr: &metadata.ErrDownloadLengthMismatch{}},
		{name: "a status other than 200", status: http.StatusNotFound, wantErr: &metadata.ErrDownloadHTTP{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			f := contextFetcher{ctx: context.Background(), client: srv.Client()}
			got, err := f.DownloadFile(srv.URL+"/2.root.json", maxLength, 0)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				assert.Nil(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

// shortRetryWaits makes the waits between the tries of a download short, so
// that a test of the retry does not wait for seconds.
func shortRetryWaits(t *testing.T, waitMin, waitMax time.Duration) {
	t.Helper()
	orig := tufRetry
	t.Cleanup(func() { tufRetry = orig })
	tufRetry.waitMin, tufRetry.waitMax = waitMin, waitMax
}

// A TUF mirror can fail for a moment. One failed file stops the fetch of the
// trusted root, and with it the install or the update of a tool. A
// transient failure tries again a few times. A failure that a new try cannot
// fix, such as a 404 that ends the root update of TUF, does not.
func TestContextFetcherRetriesATransientFailure(t *testing.T) {
	cases := []struct {
		name     string
		failures []int // the status of each failed try before the server serves. A 0 closes the connection.
		always   int   // a status that the server sends on every try
		want     string
		wantErr  error
		wantHits int32
	}{
		{name: "two 503 then the file", failures: []int{503, 503}, want: "root", wantHits: 3},
		{name: "a 429 then the file", failures: []int{429}, want: "root", wantHits: 2},
		{name: "a closed connection then the file", failures: []int{0, 0}, want: "root", wantHits: 3},
		{name: "a 500 on every try stops after the last retry", always: 500, wantErr: &metadata.ErrDownloadHTTP{}, wantHits: int32(tufRetry.maxRetries) + 1},
		{name: "a 404 does not try again", always: 404, wantErr: &metadata.ErrDownloadHTTP{}, wantHits: 1},
		{name: "a 403 does not try again", always: 403, wantErr: &metadata.ErrDownloadHTTP{}, wantHits: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			shortRetryWaits(t, time.Millisecond, 5*time.Millisecond)
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				n := int(hits.Add(1))
				switch {
				case tc.always != 0:
					w.WriteHeader(tc.always)
				case n <= len(tc.failures) && tc.failures[n-1] == 0:
					conn, _, err := w.(http.Hijacker).Hijack()
					if !assert.NoError(t, err) {
						return
					}
					assert.NoError(t, conn.Close())
				case n <= len(tc.failures):
					w.WriteHeader(tc.failures[n-1])
				default:
					_, _ = w.Write([]byte("root"))
				}
			}))
			defer srv.Close()

			client := srv.Client()
			transport := client.Transport
			f := newContextFetcher(context.Background(), client)
			got, err := f.DownloadFile(srv.URL+"/2.root.json", 100, 0)

			assert.Same(t, transport, client.Transport, "the fetcher changed the client of the caller")
			assert.Equal(t, tc.wantHits, hits.Load(), "the number of tries")
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				assert.Nil(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

// The wait between two tries must not outlast the deadline of the caller.
// A tool that gives the fetch a few seconds must get an error in that time,
// not after the whole backoff.
func TestContextFetcherStopsTheRetryWaitAtTheDeadline(t *testing.T) {
	shortRetryWaits(t, time.Minute, time.Minute)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	f := newContextFetcher(ctx, srv.Client())

	start := time.Now()
	got, err := f.DownloadFile(srv.URL+"/2.root.json", 100, 0)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Nil(t, got)
	assert.Less(t, time.Since(start), 5*time.Second)
	assert.Equal(t, int32(1), hits.Load(), "the deadline ends the wait before the second try")
}

// A server can send the headers of a 503 and then stop the body. The retry
// must not wait for that body, or it uses up the deadline of the caller and
// the fetch fails with no second try.
func TestContextFetcherRetriesA503WithAStalledBody(t *testing.T) {
	shortRetryWaits(t, time.Millisecond, 5*time.Millisecond)
	stop := make(chan struct{})
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) > 1 {
			_, _ = w.Write([]byte("root"))
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("partial"))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(stop) })

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	f := newContextFetcher(ctx, srv.Client())

	got, err := f.DownloadFile(srv.URL+"/2.root.json", 100, 0)

	require.NoError(t, err)
	assert.Equal(t, "root", string(got))
	assert.Equal(t, int32(2), hits.Load(), "the number of tries")
}

// FetchTrustedRootContext must use the fetcher that tries again. A fetch
// with the plain fetcher would stop at the first 503 of the TUF mirror.
func TestFetchTrustedRootContextTriesAFailedFileAgain(t *testing.T) {
	shortRetryWaits(t, time.Millisecond, 5*time.Millisecond)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	opts := tuf.DefaultOptions().WithCachePath(t.TempDir()).WithRepositoryBaseURL(srv.URL)

	tr, err := fetchTrustedRootContext(context.Background(), opts, srv.Client())

	assert.Nil(t, tr)
	require.ErrorIs(t, err, &metadata.ErrDownloadHTTP{})
	assert.Equal(t, int32(tufRetry.maxRetries)+1, hits.Load(), "the number of tries of the first file")
}
