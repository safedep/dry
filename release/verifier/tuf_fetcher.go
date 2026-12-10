package verifier

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/sigstore/sigstore-go/pkg/util"
	"github.com/theupdateframework/go-tuf/v2/metadata"
)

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
