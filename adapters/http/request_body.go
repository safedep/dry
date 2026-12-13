package http

import (
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// notSeen marks an arrival time that has not happened yet. A time of 0 is a
// real value: a body can arrive in the same instant that the event starts.
const notSeen = -1

// readFailed marks a body whose read failed. net/http returns io.EOF on the
// read after io.ErrUnexpectedEOF, and that io.EOF must not mark the body
// complete.
const readFailed = -2

// maxUserAgentBytes bounds the client text that goes on a log line.
const maxUserAgentBytes = 256

// requestBody counts the bytes that the handler reads and records when the
// first byte and the end of the body arrive. A server takes the deadline of a
// unary RPC from its headers and then reads the whole body before it runs the
// handler, so a body that arrives late spends the deadline before any handler
// code runs. These times show that on the request line.
//
// A streaming handler can read from another goroutine, so every field is
// atomic.
type requestBody struct {
	io.ReadCloser
	start     time.Time
	bytesRead atomic.Int64
	firstByte atomic.Int64
	complete  atomic.Int64
}

func newRequestBody(body io.ReadCloser, start time.Time) *requestBody {
	b := &requestBody{ReadCloser: body, start: start}
	b.firstByte.Store(notSeen)
	b.complete.Store(notSeen)
	return b
}

func (b *requestBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.bytesRead.Add(int64(n))
		b.firstByte.CompareAndSwap(notSeen, int64(time.Since(b.start)))
	}
	switch {
	case err == nil:
	case errors.Is(err, io.EOF):
		b.complete.CompareAndSwap(notSeen, int64(time.Since(b.start)))
	default:
		b.complete.CompareAndSwap(notSeen, readFailed)
	}
	return n, err
}

// attrs returns the byte count and the arrival times that happened. A body
// that the handler did not read to the end, or whose read failed, gets no
// http.body_complete_ms.
func (b *requestBody) attrs() map[string]any {
	attrs := map[string]any{"http.body_bytes_read": b.bytesRead.Load()}
	if d := b.firstByte.Load(); d != notSeen {
		attrs["http.body_first_byte_ms"] = durationMs(time.Duration(d))
	}
	if d := b.complete.Load(); d >= 0 {
		attrs["http.body_complete_ms"] = durationMs(time.Duration(d))
	}
	return attrs
}

func durationMs(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}

// rpcTimeoutMs returns the deadline that a Connect, gRPC or gRPC-Web client
// asked for, in milliseconds. It reads the header that connect-go reads for
// the protocol of the request and accepts the values that connect-go accepts.
// It returns false when the request asks for no deadline or the header does
// not parse.
func rpcTimeoutMs(h http.Header) (float64, bool) {
	if strings.HasPrefix(h.Get("Content-Type"), "application/grpc") {
		return grpcTimeoutMs(h.Get("Grpc-Timeout"))
	}
	return connectTimeoutMs(h.Get("Connect-Timeout-Ms"))
}

// connectTimeoutMs keeps a negative value: connect-go accepts it, and the
// deadline has then expired before the handler starts.
func connectTimeoutMs(v string) (float64, bool) {
	if v == "" || len(v) > 10 {
		return 0, false
	}
	ms, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, false
	}
	return float64(ms), true
}

var grpcTimeoutUnitMs = map[byte]float64{
	'H': float64(time.Hour / time.Millisecond),
	'M': float64(time.Minute / time.Millisecond),
	'S': float64(time.Second / time.Millisecond),
	'm': 1,
	'u': 1e-3,
	'n': 1e-6,
}

// grpcMaxTimeoutHours is the largest number of hours that fits in a
// time.Duration. connect-go sets no deadline for a larger value.
const grpcMaxTimeoutHours = math.MaxInt64 / int64(time.Hour)

func grpcTimeoutMs(v string) (float64, bool) {
	if v == "" {
		return 0, false
	}
	unitByte := v[len(v)-1]
	unit, ok := grpcTimeoutUnitMs[unitByte]
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(v[:len(v)-1], 10, 64)
	if err != nil || n < 0 || n > 99999999 {
		return 0, false
	}
	if unitByte == 'H' && n > grpcMaxTimeoutHours {
		return 0, false
	}
	return float64(n) * unit, true
}

// truncateUTF8 cuts s to at most max bytes. A cut can split a rune, so it
// drops the invalid bytes that are left.
func truncateUTF8(s string, max int) string {
	if len(s) > max {
		s = s[:max]
	}
	return strings.ToValidUTF8(s, "")
}
