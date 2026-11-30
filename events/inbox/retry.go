package inbox

import (
	"context"

	"github.com/safedep/dry/log"
)

// DefaultMaxAttempts is the delivery budget NewRetryPolicy uses when the caller
// does not set one: the total number of failed deliveries a record gets — the
// last of which dead-letters it — so it is retried DefaultMaxAttempts-1 times.
const DefaultMaxAttempts = 4

type retryConfig struct {
	maxAttempts int
	permanent   func(error) bool
}

// RetryOption configures NewRetryPolicy.
type RetryOption func(*retryConfig)

// WithMaxAttempts sets the total number of failed deliveries a record gets before
// it is dead-lettered (so retries = n-1). Values below 1 are ignored (the default
// stands), so a record is always tried at least once.
func WithMaxAttempts(n int) RetryOption {
	return func(c *retryConfig) {
		if n >= 1 {
			c.maxAttempts = n
		}
	}
}

// WithPermanentClassifier supplies a consumer-owned predicate that reports
// whether an error is permanent (a poison record that will never succeed). When
// it returns true the record is dead-lettered immediately, skipping the retry
// budget. This is the seam for transport- or storage-specific knowledge (e.g. a
// Postgres data-exception SQLSTATE) so the generic policy stays free of it. The
// policy calls the predicate on each error in the chain, from the error that it
// got to the root cause, and treats the record as permanent when one call
// returns true. So a check on a marker that wraps the cause and a check on the
// message of the root cause both work.
func WithPermanentClassifier(f func(error) bool) RetryOption {
	return func(c *retryConfig) { c.permanent = f }
}

// NewRetryPolicy returns an ErrorHandler that retries a failing record a bounded
// number of times and then dead-letters it, so one poison record can never
// head-of-line-block the feed forever (the default Retry policy's failure mode).
//
// A record's identity is a fingerprint of its raw bytes. Consume is single-
// threaded and a Nack redelivers the same record as the very next Receive, so a
// consecutive-failure counter over the last-seen fingerprint is sufficient — no
// per-record persistence. The counter resets when a different record arrives or
// the process restarts; a restart therefore re-grants the budget, which still
// bounds retries per run and eventually dead-letters a durable poison record.
//
// A record is dead-lettered when the classifier marks it permanent, or the retry
// budget is exhausted. If dlq is nil, or the dead-letter Store fails, the record
// is retried instead of skipped — the feed never drops data it could not first
// persist.
//
// The returned ErrorHandler is stateful (it closes over the last record's
// fingerprint and attempt count) and is NOT safe for concurrent use: create one
// per Consume call. Consume invokes its handler single-threaded, so a per-feed
// policy needs no locking; sharing one across feeds would race and mix budgets.
func NewRetryPolicy(dlq DeadLetterQueue, opts ...RetryOption) ErrorHandler {
	cfg := retryConfig{maxAttempts: DefaultMaxAttempts}
	for _, o := range opts {
		o(&cfg)
	}

	var (
		lastKey  string
		attempts int
	)

	return func(ctx context.Context, d *Delivery, cause error) Disposition {
		key := d.fingerprint()
		if key == lastKey {
			attempts++
		} else {
			lastKey = key
			attempts = 1
		}

		permanent := cause != nil && anyInChain(cause, cfg.permanent)
		if !permanent && attempts < cfg.maxAttempts {
			return Retry
		}

		if dlq == nil {
			// No sink wired: preserve the record by retrying rather than dropping
			// it. This keeps the zero-DLQ configuration as safe as the legacy
			// infinite-Retry default.
			return Retry
		}

		if err := dlq.Store(ctx, DeadLetterRecord{
			Payload:  d.Payload,
			Error:    errString(cause),
			Attempts: attempts,
		}); err != nil {
			log.Warnf("inbox: dead-letter store failed (record will be retried): %v", err)
			return Retry
		}

		// Debug, not Warn: dispose already logs a Warn when it acts on Skip, so a
		// Warn here would double-log every dead-lettered record.
		log.Debugf("inbox: dead-lettered record after %d attempt(s): %v", attempts, cause)
		return Skip
	}
}

// errString is cause.Error() guarded against a nil error. Consume always passes a
// non-nil cause today; this keeps the exported policy panic-safe against misuse.
func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// anyInChain reports whether f returns true for err or for an error that err
// wraps, through Unwrap() error and Unwrap() []error. Consume wraps a handler
// error ("handler: %w"), and a handler can wrap its cause in a marker type. A
// check on only the root cause misses the marker, and a check on only the top
// error misses a message test on the cause.
func anyInChain(err error, f func(error) bool) bool {
	if err == nil || f == nil {
		return false
	}
	if f(err) {
		return true
	}
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		return anyInChain(u.Unwrap(), f)
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			if anyInChain(e, f) {
				return true
			}
		}
	}
	return false
}
