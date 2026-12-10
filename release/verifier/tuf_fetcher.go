package verifier

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/sigstore/sigstore-go/pkg/util"
	"github.com/sigstore/sigstore/pkg/httpretry"
	"github.com/theupdateframework/go-tuf/v2/metadata"
)

// tufRetry bounds the retry of each TUF download. It is a variable so that
// a test can make the waits short.
var tufRetry = struct {
	maxRetries       int
	waitMin, waitMax time.Duration
}{maxRetries: 3, waitMin: time.Second, waitMax: 8 * time.Second}

// newContextFetcher returns a contextFetcher that tries a download again
// after a transient failure: a network error, a 429 or a 5xx other than 501.
// A TUF mirror can fail for a moment, and one failed file stops the fetch of
// the trusted root. The fetcher of sigstore-go retries with the same policy.
//
// It tries at most tufRetry.maxRetries more times, with an exponential
// backoff, and stops the wait at once when ctx ends. The retry is in the
// transport, so it covers only a failure before the response headers. It
// does not try again after a failure while the body is read, after another
// 4xx, after an error of ctx or of TLS, or after a body that TUF then
// refuses. It does not change client.
func newContextFetcher(ctx context.Context, client *http.Client) contextFetcher {
	retrying := *client
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	retrying.Transport = &httpretry.Transport{
		Base:       skipRetriedBody{base: base},
		MaxRetries: tufRetry.maxRetries,
		WaitMin:    tufRetry.waitMin,
		WaitMax:    tufRetry.waitMax,
		CheckRetry: httpretry.DefaultRetryPolicy,
		Backoff:    httpretry.DefaultBackoff,
	}
	return contextFetcher{ctx: ctx, client: &retrying}
}

// skipRetriedBody gives an empty body to each response that the retry
// policy tries again. httpretry reads up to 2 MiB of such a body before the
// next try, with no time limit. A server that sends the headers of a 503 and
// then stops the body would hold the fetch until ctx ends, and no retry
// would happen. DownloadFile never reads the body of a status other than
// 200, so only the reuse of the connection is lost.
type skipRetriedBody struct {
	base http.RoundTripper
}

func (s skipRetriedBody) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := s.base.RoundTrip(req)
	if err == nil && httpretry.DefaultRetryPolicy(req, res, nil) {
		res.Body = emptyBody{Closer: res.Body}
	}
	return res, err
}

// emptyBody reads nothing and closes the body that it replaces.
type emptyBody struct {
	io.Closer
}

func (emptyBody) Read([]byte) (int, error) {
	return 0, io.EOF
}

// contextFetcher downloads the TUF metadata and targets with the context of
// the caller. The default fetcher of go-tuf builds each request with no
// context and sends it through a client with no timeout, so a TUF server
// that stops in the middle of a reply blocks the caller forever.
type contextFetcher struct {
	ctx    context.Context
	client *http.Client
}

// DownloadFile implements the fetcher.Fetcher interface of go-tuf. It
// returns the error types of go-tuf, because the TUF client reads them: a
// 404 for the next root.json ends the root update.
func (f contextFetcher) DownloadFile(url string, maxLength int64, _ time.Duration) ([]byte, error) {
	req, err := http.NewRequestWithContext(f.ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", util.ConstructUserAgent())

	res, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()

	if res.StatusCode != http.StatusOK {
		return nil, &metadata.ErrDownloadHTTP{StatusCode: res.StatusCode, URL: url}
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxLength+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxLength {
		return nil, &metadata.ErrDownloadLengthMismatch{
			Msg: fmt.Sprintf("download failed for %s, the body is larger than %d bytes", url, maxLength),
		}
	}
	return data, nil
}
