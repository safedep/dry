// Package storage contains the contract for implementing a
// general purpose storage system.
package storage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"
)

// ErrNotFound is in the error chain when the object at a key does not exist.
// Only Stat and GetContext of the S3 driver return it today. Get does not.
// S3 returns 404 for a missing key only when the caller has s3:ListBucket on
// the bucket. Without that permission S3 returns 403, and the error does not
// wrap ErrNotFound.
var ErrNotFound = errors.New("storage: object not found")

// ObjectInfo is the metadata of a stored object.
type ObjectInfo struct {
	Size int64

	// SHA256 holds the 32 raw bytes of the SHA-256 of the object content. It
	// is nil when the store has no SHA-256 of the full object, for example
	// for an object that a writer stored with no checksum. A caller that
	// verifies the content must treat nil as a mismatch. It compares with
	// bytes.Equal against the 32-byte value that it expects.
	SHA256 []byte
}

// Storage is a simple storage interface with read and write operations.
// This interface should be extended to support more capable contracts
type Storage interface {
	Put(key string, reader io.Reader) error
	Get(key string) (io.ReadCloser, error)
}

// StorageReader is a storage interface that supports a special writer
// method that returns a writer for a given key.
type StorageWriter interface {
	Storage

	Writer(key string) (io.WriteCloser, error)
}

// PresignedStorage is a Storage that can mint short-TTL pre-signed download
// URLs for its objects, letting callers hand out time-limited read access
// without proxying bytes or exposing storage keys. Not every backend supports
// this (the local filesystem driver does not); S3 is the first implementation.
type PresignedStorage interface {
	Storage

	// PresignedGetURL returns a pre-signed URL that grants read access to the
	// object at key for ttl, together with the (UTC) time the URL expires. When
	// the signing credentials expire before ttl ends, the URL stops working at
	// that earlier time, and expiresAt is that time. The URL does not expire
	// before expiresAt. Credentials that carry no expiry, such as a session
	// token from environment variables, do not cap expiresAt. key must be
	// non-empty. ttl is truncated to whole seconds and must be at least one
	// second. ctx
	// bounds the signing call (credential-provider / KMS round-trips can
	// block), so callers can cancel or apply a deadline. Pre-signing does NOT
	// verify that the object exists —
	// a missing key still yields a URL, which then 404s on use — so callers that
	// need an existence guarantee must check separately.
	PresignedGetURL(ctx context.Context, key string, ttl time.Duration) (url string, expiresAt time.Time, err error)
}

// PresignedPutStorage is a Storage that can sign an upload URL for one object
// of a known size and SHA-256. Only the S3 driver supports it.
type PresignedPutStorage interface {
	Storage

	// PresignedPutURL returns a URL that lets a client PUT one body to key
	// for ttl. The signature covers the size and the SHA-256, so the store
	// refuses a body of a different length or content. The content check is
	// verified on AWS S3 only, not on R2. The signature does not cover
	// Content-Type, Content-Encoding, Cache-Control or Content-Disposition, so
	// the uploader chooses them. The client must send each header in headers
	// with its value. size must be positive and sha256 must hold 32 raw bytes.
	// The URL does not expire before expiresAt. When the signing credentials
	// expire before ttl ends, expiresAt is their expiry time. Credentials that
	// carry no expiry do not cap expiresAt. ttl is truncated to whole seconds
	// and must be at least one second.
	PresignedPutURL(ctx context.Context, key string, size int64, sha256 []byte, ttl time.Duration) (url string, headers http.Header, expiresAt time.Time, err error)
}

// StatStorage is a Storage that reads the metadata of an object.
type StatStorage interface {
	Storage

	// Stat returns the size and the SHA-256 of the object at key. The error
	// wraps ErrNotFound when the store reports a missing object. S3 returns
	// 403, not 404, for a missing key when the caller has no s3:ListBucket.
	// That error does not wrap ErrNotFound.
	Stat(ctx context.Context, key string) (ObjectInfo, error)
}

// ContextStorage is a Storage that reads an object under the context of the
// caller.
type ContextStorage interface {
	Storage

	// GetContext returns the object at key. A read of the body fails when
	// ctx ends. The error wraps ErrNotFound when the store reports a missing
	// object. S3 returns 403, not 404, for a missing key when the caller has
	// no s3:ListBucket. That error does not wrap ErrNotFound.
	GetContext(ctx context.Context, key string) (io.ReadCloser, error)
}
