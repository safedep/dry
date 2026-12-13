package http

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/labstack/echo/v4"
	drylog "github.com/safedep/dry/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// serveOne sends req through the event middleware to a handler that reads the
// whole body, and returns the one canonical line.
func serveOne(t *testing.T, req *http.Request) map[string]any {
	t.Helper()
	var buf bytes.Buffer
	defer drylog.SwapGlobalForTest(&buf)()

	e := echo.New()
	e.Use(EventLoggingMiddleware())
	e.POST("/rpc", func(c echo.Context) error {
		if _, err := io.ReadAll(c.Request().Body); err != nil {
			// Drain the rest, as a server does after a handler returns.
			_, _ = io.Copy(io.Discard, c.Request().Body)
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		return c.NoContent(http.StatusOK)
	})
	e.ServeHTTP(httptest.NewRecorder(), req)

	lines := bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n"))
	require.Len(t, lines, 1)
	var got map[string]any
	require.NoError(t, json.Unmarshal(lines[0], &got))
	return got
}

// A Connect or gRPC server takes the deadline from the headers and then reads
// the whole body before the handler runs. When the body arrives late, the
// deadline expires with no handler code on the request line to blame. The body
// times and the count of bytes read show the late body, and they work for an
// h2c request, which has no Content-Length.
func TestEventLoggingMiddlewareTimesABodyThatArrivesLate(t *testing.T) {
	const delay = 50 * time.Millisecond
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte("head-"))
		time.Sleep(delay)
		_, _ = pw.Write([]byte("tail"))
		_ = pw.Close()
	}()

	req := httptest.NewRequest(http.MethodPost, "/rpc", pr)
	require.Equal(t, int64(-1), req.ContentLength, "a streamed body declares no length")

	got := serveOne(t, req)

	assert.Equal(t, float64(len("head-tail")), got["http.body_bytes_read"])
	assert.Equal(t, float64(-1), got["http.bytes_in"], "http.bytes_in stays the declared length")
	firstByte, ok := got["http.body_first_byte_ms"].(float64)
	require.True(t, ok, "the line has http.body_first_byte_ms")
	complete, ok := got["http.body_complete_ms"].(float64)
	require.True(t, ok, "the line has http.body_complete_ms")
	duration, ok := got["duration_ms"].(float64)
	require.True(t, ok, "the line has duration_ms")

	assert.Less(t, firstByte, float64(delay.Milliseconds()), "the first byte came at once")
	assert.GreaterOrEqual(t, complete, float64(delay.Milliseconds()), "the body ended after the delay")
	assert.LessOrEqual(t, complete, duration, "the body time is inside the request time")
}

// shortBody reads as the body of net/http does when a client sends fewer bytes
// than its Content-Length: io.ErrUnexpectedEOF, and then io.EOF on every read
// after it.
type shortBody struct {
	data   []byte
	failed bool
}

func (s *shortBody) Read(p []byte) (int, error) {
	if s.failed {
		return 0, io.EOF
	}
	s.failed = true
	return copy(p, s.data), io.ErrUnexpectedEOF
}

func (s *shortBody) Close() error { return nil }

// A client that resets the stream, or sends less than its Content-Length,
// sends part of the body. The line must not say that the body completed, even
// when a later read returns io.EOF, and it shows how much arrived.
func TestEventLoggingMiddlewareLogsNoCompletionForABodyThatFails(t *testing.T) {
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte("part"))
		_ = pw.CloseWithError(io.ErrUnexpectedEOF)
	}()
	cases := map[string]io.ReadCloser{
		"a reset stream":                 pr,
		"a short body that reads io.EOF": &shortBody{data: []byte("part")},
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			got := serveOne(t, httptest.NewRequest(http.MethodPost, "/rpc", body))

			assert.Equal(t, float64(len("part")), got["http.body_bytes_read"])
			assert.Contains(t, got, "http.body_first_byte_ms")
			assert.NotContains(t, got, "http.body_complete_ms")
		})
	}
}

// The timeout shows whose deadline expired and how long it was. The middleware
// reads the header that connect-go reads for the protocol of the request, and
// it logs no value that connect-go rejects.
func TestEventLoggingMiddlewareLogsTheTimeoutThatTheClientAskedFor(t *testing.T) {
	cases := []struct {
		name        string
		contentType string
		header      string
		value       string
		want        any
	}{
		{"connect", "application/proto", "Connect-Timeout-Ms", "250", float64(250)},
		{"connect negative expires at once", "application/proto", "Connect-Timeout-Ms", "-5", float64(-5)},
		{"connect over 10 digits", "application/proto", "Connect-Timeout-Ms", "12345678901", nil},
		{"connect not a number", "application/proto", "Connect-Timeout-Ms", "soon", nil},
		{"connect ignores grpc header", "application/proto", "Grpc-Timeout", "2S", nil},
		{"grpc seconds", "application/grpc", "Grpc-Timeout", "2S", float64(2000)},
		{"grpc hours", "application/grpc+proto", "Grpc-Timeout", "1H", float64(3_600_000)},
		{"grpc minutes", "application/grpc", "Grpc-Timeout", "3M", float64(180_000)},
		{"grpc millis", "application/grpc", "Grpc-Timeout", "40m", float64(40)},
		{"grpc micros", "application/grpc", "Grpc-Timeout", "1500u", float64(1.5)},
		{"grpc nanos", "application/grpc", "Grpc-Timeout", "2000000n", float64(2)},
		{"grpc-web", "application/grpc-web", "Grpc-Timeout", "7S", float64(7000)},
		{"grpc 9 digits", "application/grpc", "Grpc-Timeout", "123456789m", nil},
		{"grpc bad unit", "application/grpc", "Grpc-Timeout", "5s", nil},
		{"grpc no digits", "application/grpc", "Grpc-Timeout", "S", nil},
		{"grpc negative", "application/grpc", "Grpc-Timeout", "-1S", nil},
		{"grpc hours past time.Duration", "application/grpc", "Grpc-Timeout", "99999999H", nil},
		{"grpc ignores connect header", "application/grpc", "Connect-Timeout-Ms", "250", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/rpc", strings.NewReader("x"))
			req.Header.Set("Content-Type", tc.contentType)
			req.Header.Set(tc.header, tc.value)

			got := serveOne(t, req)

			if tc.want == nil {
				assert.NotContains(t, got, "rpc.timeout_ms")
				return
			}
			assert.Equal(t, tc.want, got["rpc.timeout_ms"])
		})
	}
}

// The user agent is client text. The line keeps it short and valid UTF-8 so
// that one client cannot make the line large or unreadable.
func TestEventLoggingMiddlewareBoundsTheUserAgent(t *testing.T) {
	// The cut at maxUserAgentBytes falls inside the two-byte rune "é".
	long := strings.Repeat("a", maxUserAgentBytes-1) + "é" + "tail"
	req := httptest.NewRequest(http.MethodPost, "/rpc", strings.NewReader("x"))
	req.Header.Set("User-Agent", long)

	got := serveOne(t, req)

	assert.Equal(t, strings.Repeat("a", maxUserAgentBytes-1), got["http.user_agent"])
}

// The timeout and user agent headers come from any client. For any value the
// request gets one line, the user agent stays bounded and valid, and a
// timeout is never negative for gRPC, which rejects a negative value.
func FuzzEventLoggingMiddlewareHeaders(f *testing.F) {
	f.Add("application/proto", "250", "", "vet/2.0")
	f.Add("application/proto", "-5", "", "")
	f.Add("application/proto", "12345678901", "", "\xff\xfe")
	f.Add("application/grpc", "", "2S", "grpc-go/1.70")
	f.Add("application/grpc", "", "1500u", "a\x00b")
	f.Add("application/grpc", "", "99999999H", "")
	f.Add("application/grpc-web", "", "S", strings.Repeat("é", 200))
	f.Fuzz(func(t *testing.T, contentType, connectTimeout, grpcTimeout, userAgent string) {
		req := httptest.NewRequest(http.MethodPost, "/rpc", strings.NewReader("x"))
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("Connect-Timeout-Ms", connectTimeout)
		req.Header.Set("Grpc-Timeout", grpcTimeout)
		req.Header.Set("User-Agent", userAgent)

		got := serveOne(t, req)

		ua, ok := got["http.user_agent"].(string)
		require.True(t, ok)
		assert.LessOrEqual(t, len(ua), maxUserAgentBytes)
		assert.True(t, utf8.ValidString(ua))
		if ms, ok := got["rpc.timeout_ms"].(float64); ok && strings.HasPrefix(contentType, "application/grpc") {
			assert.GreaterOrEqual(t, ms, float64(0))
		}
	})
}

// An empty protobuf message is a body of zero bytes. Its line shows that the
// body completed and that no byte arrived, so a late END_STREAM is not read as
// a late first byte.
func TestEventLoggingMiddlewareTimesAnEmptyBody(t *testing.T) {
	pr, pw := io.Pipe()
	go func() { _ = pw.Close() }()

	got := serveOne(t, httptest.NewRequest(http.MethodPost, "/rpc", pr))

	assert.Equal(t, float64(0), got["http.body_bytes_read"])
	assert.NotContains(t, got, "http.body_first_byte_ms")
	assert.Contains(t, got, "http.body_complete_ms")
}
