package verifier

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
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
