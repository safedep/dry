package malysisbundle

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
)

// A transport (including its response body) can put a signed URL in any
// error field. Keep the destination hostname and recognized diagnostics,
// and never return arbitrary text or addresses supplied by the transport.
func downloadFailure(ctx context.Context, host string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	cause := networkCause(err)
	var op *net.OpError
	if errors.As(err, &op) {
		switch op.Op {
		case "dial", "read", "write", "proxyconnect":
			cause = &net.OpError{Op: op.Op, Err: cause}
		}
	}
	return fmt.Errorf("downloading Malysis bundle from %q: %w", host, cause)
}

func networkCause(err error) error {
	for _, known := range []error{context.Canceled, context.DeadlineExceeded, io.ErrUnexpectedEOF} {
		if errors.Is(err, known) {
			return known
		}
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		reason := "DNS resolution failed"
		if dns.IsNotFound {
			reason = "DNS name not found"
		} else if dns.IsTimeout {
			reason = "DNS resolution timed out"
		}
		return &net.DNSError{Err: reason, IsNotFound: dns.IsNotFound, IsTimeout: dns.IsTimeout, IsTemporary: dns.IsTemporary}
	}
	var authority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var cert x509.CertificateInvalidError
	var verification *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	var errno syscall.Errno
	var timeout net.Error
	switch {
	case errors.As(err, &authority):
		// x509 callers can inspect Cert on this error. Keep the standard
		// shape without exposing transport-supplied certificate fields.
		return x509.UnknownAuthorityError{Cert: &x509.Certificate{}}
	case errors.As(err, &hostname):
		return &tls.CertificateVerificationError{Err: errors.New("certificate hostname mismatch")}
	case errors.As(err, &cert):
		if cert.Reason == x509.Expired {
			return &tls.CertificateVerificationError{Err: errors.New("certificate expired or not yet valid")}
		}
		return &tls.CertificateVerificationError{Err: errors.New("invalid certificate")}
	case errors.As(err, &verification):
		return &tls.CertificateVerificationError{Err: errors.New("untrusted certificate")}
	case errors.As(err, &record):
		return tls.RecordHeaderError{Msg: "invalid TLS record"}
	case errors.As(err, &alert):
		return alert
	case errors.As(err, &errno):
		return errno
	case errors.As(err, &timeout) && timeout.Timeout():
		return os.ErrDeadlineExceeded
	default:
		return errors.New("transport failure")
	}
}

type downloadBody struct {
	ctx  context.Context
	host string
	body io.Reader
}

func (b downloadBody) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := b.body.Read(p)
	if err == nil || err == io.EOF {
		return n, err
	}
	return n, downloadFailure(b.ctx, b.host, err)
}
