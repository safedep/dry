package http

import (
	"errors"
	"maps"
	"net/http"
	"time"

	echo "github.com/labstack/echo/v4"
	drylog "github.com/safedep/dry/log"
)

// EventLoggingMiddlewareConfig configures EventLoggingMiddlewareWithConfig.
type EventLoggingMiddlewareConfig struct {
	// Skipper returns true for requests that should NOT produce a
	// canonical event (no BeginEvent, no JSON line). Useful for high-
	// frequency, low-value paths like health probes and metrics scrapes.
	// If nil, all requests are logged.
	Skipper func(c echo.Context) bool
}

// DefaultEventLoggingSkipper drops events for /health and /metrics. The
// Echo prometheus middleware uses the same predicate; we match it so the
// two stay aligned.
func DefaultEventLoggingSkipper(c echo.Context) bool {
	switch c.Path() {
	case HealthPath, MetricsPath:
		return true
	}
	return false
}

// EventLoggingMiddleware starts a canonical logging event for each
// request and emits one JSON line at the end. Must run AFTER
// middleware.Recover() (so panics are converted to 500 after our event
// is flushed) and AFTER middleware.RequestID() (so the ID is set).
//
// /health and /metrics are skipped by default. Use
// EventLoggingMiddlewareWithConfig to override.
func EventLoggingMiddleware() echo.MiddlewareFunc {
	return EventLoggingMiddlewareWithConfig(EventLoggingMiddlewareConfig{
		Skipper: DefaultEventLoggingSkipper,
	})
}

// EventLoggingMiddlewareWithConfig is the configurable form of
// EventLoggingMiddleware. Pass a custom Skipper to control which paths
// produce canonical events.
func EventLoggingMiddlewareWithConfig(cfg EventLoggingMiddlewareConfig) echo.MiddlewareFunc {
	skipper := cfg.Skipper
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) (err error) {
			if skipper != nil && skipper(c) {
				return next(c)
			}

			req := c.Request()
			requestID := req.Header.Get(echo.HeaderXRequestID)
			if requestID == "" {
				requestID = c.Response().Header().Get(echo.HeaderXRequestID)
			}

			attrs := map[string]any{
				"request_id":      requestID,
				"http.method":     req.Method,
				"http.path":       req.URL.Path,
				"http.user_agent": truncateUTF8(req.UserAgent(), maxUserAgentBytes),
				"peer.ip":         c.RealIP(),
			}
			if ms, ok := rpcTimeoutMs(req.Header); ok {
				attrs["rpc.timeout_ms"] = ms
			}
			ctx, end := drylog.BeginEvent(req.Context(), "http.request",
				drylog.WithEventAttrs(attrs))
			defer end()

			var body *requestBody
			defer func() {
				resp := c.Response()
				// Echo's default error handler runs AFTER middleware, so
				// resp.Status is still the default (200) when our defer
				// reads it on an error or panic path. Derive the status
				// from the error / panic to reflect what the client sees.
				status := resp.Status
				r := recover()
				switch {
				case r != nil:
					status = http.StatusInternalServerError
				case err != nil:
					status = httpStatusFromError(err)
				}
				endAttrs := map[string]any{
					"http.status":    status,
					"http.bytes_out": resp.Size,
					"http.bytes_in":  req.ContentLength,
					"http.route":     c.Path(),
					// A request with no body reads no bytes.
					"http.body_bytes_read": int64(0),
				}
				if body != nil {
					maps.Copy(endAttrs, body.attrs())
				}
				drylog.SetAttrs(ctx, endAttrs)
				if r != nil {
					panic(r)
				}
			}()

			eventReq := req.WithContext(ctx)
			// The body clock starts after BeginEvent, so a body time is never
			// larger than duration_ms. net/http gives a request with no body
			// http.NoBody, and callers compare against it, so that body stays.
			if req.Body != nil && req.Body != http.NoBody {
				body = newRequestBody(req.Body, time.Now())
				eventReq.Body = body
			}
			c.SetRequest(eventReq)

			// Backwards-compat shim: callers that still do
			// c.Get("dry_logger").(drylog.Logger).Infof(...) keep working
			// for one release. Remove in the follow-up that drops the
			// pre-event-API access pattern.
			c.Set("dry_logger", drylog.With(map[string]any{"request_id": requestID}))

			err = next(c)
			if err != nil {
				drylog.Err(ctx, err)
			}
			return err
		}
	}
}

// httpStatusFromError maps a handler's returned error to the status
// Echo's default error handler will write.
func httpStatusFromError(err error) int {
	var he *echo.HTTPError
	if errors.As(err, &he) {
		return he.Code
	}
	return http.StatusInternalServerError
}
