package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestS3StorageDriverPrefix(t *testing.T) {
	cases := []struct {
		name     string
		key      string
		expected string
		err      error
	}{
		{
			name:     "simple key",
			key:      "test",
			expected: "test",
		},
		{
			name:     "key has path",
			key:      "/a/b/c/test",
			expected: "a/b/c/test",
		},
		{
			name: "empty key",
			key:  "",
			err:  fmt.Errorf("key cannot be empty"),
		},
		{
			name: "key has only slashes",
			key:  "/////",
			err:  fmt.Errorf("key cannot be empty"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := &s3StorageDriver{}

			pf, err := d.prefix(tc.key)
			if tc.err != nil {
				assert.Error(t, err)
				assert.ErrorContains(t, err, tc.err.Error())
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tc.expected, pf)
			}
		})
	}
}

func TestNewS3StorageDriverRequiresBucket(t *testing.T) {
	_, err := NewS3StorageDriver(S3StorageDriverConfig{})
	assert.Error(t, err)
	assert.ErrorContains(t, err, "bucket name is required")
}

func newTestS3Driver(t *testing.T, optFns ...func(*s3.Options)) *s3StorageDriver {
	t.Helper()

	client := s3.New(s3.Options{
		Region:      "us-east-1",
		Credentials: credentials.NewStaticCredentialsProvider("AKIAEXAMPLE", "secretEXAMPLE", ""),
	}, optFns...)
	driver, err := NewS3StorageDriver(
		S3StorageDriverConfig{BucketName: "snap-bucket"},
		WithS3Client(client),
	)
	require.NoError(t, err)

	return driver
}

func withTestEndpoint(endpoint string) func(*s3.Options) {
	return func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
		o.RetryMaxAttempts = 1
	}
}

// withContextAwareCredentials makes the credential provider fail on an ended
// context. Signing with static credentials never reads the context, so this
// is the only place where a presign call shows that it uses the caller's ctx.
func withContextAwareCredentials(o *s3.Options) {
	o.Credentials = aws.CredentialsProviderFunc(func(ctx context.Context) (aws.Credentials, error) {
		if err := ctx.Err(); err != nil {
			return aws.Credentials{}, err
		}
		return aws.Credentials{AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "secretEXAMPLE"}, nil
	})
}

func cancelledContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// assertNotAfterURLExpiry checks expiresAt against the expiry that S3
// computes from X-Amz-Date and X-Amz-Expires.
func assertNotAfterURLExpiry(t *testing.T, rawURL string, expiresAt time.Time) {
	t.Helper()

	u, err := url.Parse(rawURL)
	require.NoError(t, err)

	signedAt, err := time.Parse("20060102T150405Z", u.Query().Get("X-Amz-Date"))
	require.NoError(t, err)

	seconds, err := strconv.Atoi(u.Query().Get("X-Amz-Expires"))
	require.NoError(t, err)

	assert.False(t, expiresAt.After(signedAt.Add(time.Duration(seconds)*time.Second)))
}

// TestS3StorageDriverPresignedGetURL exercises pre-signing offline: SigV4
// query-signing is a local computation, so static credentials + a region are
// enough — no S3 endpoint needed.
func TestS3StorageDriverPresignedGetURL(t *testing.T) {
	driver := newTestS3Driver(t)

	t.Run("mints a signed URL carrying the key and ttl", func(t *testing.T) {
		notBefore := time.Now()
		url, expiresAt, err := driver.PresignedGetURL(context.Background(), "/snapshots/2026-07-31/reports.jsonl.gz", 5*time.Minute)
		require.NoError(t, err)

		assert.Contains(t, url, "snap-bucket")
		assert.Contains(t, url, "snapshots/2026-07-31/reports.jsonl.gz")
		assert.Contains(t, url, "X-Amz-Signature=")
		assert.Contains(t, url, "X-Amz-Expires=300")
		assert.WithinDuration(t, notBefore.Add(5*time.Minute), expiresAt, 2*time.Second)
		assertNotAfterURLExpiry(t, url, expiresAt)
	})

	t.Run("rejects a non-positive ttl", func(t *testing.T) {
		_, _, err := driver.PresignedGetURL(context.Background(), "k", 0)
		assert.Error(t, err)
	})

	t.Run("rejects an empty key", func(t *testing.T) {
		_, _, err := driver.PresignedGetURL(context.Background(), "///", time.Minute)
		assert.Error(t, err)
	})

	t.Run("propagates a cancelled context to the credential provider", func(t *testing.T) {
		ctxDriver := newTestS3Driver(t, withContextAwareCredentials)

		_, _, err := ctxDriver.PresignedGetURL(cancelledContext(), "snapshots/reports.jsonl.gz", time.Minute)
		require.Error(t, err)
		assert.ErrorIs(t, err, context.Canceled)
	})
}

func TestS3StorageDriverPresignedPutURL(t *testing.T) {
	driver := newTestS3Driver(t)
	sum := sha256.Sum256([]byte("report"))

	t.Run("signs the length and the checksum", func(t *testing.T) {
		notBefore := time.Now()
		rawURL, headers, expiresAt, err := driver.PresignedPutURL(context.Background(),
			"/cloud-reports/org/team/upload/1.pb.gz", 1234, sum[:], 15*time.Minute)
		require.NoError(t, err)

		u, err := url.Parse(rawURL)
		require.NoError(t, err)
		query := u.Query()

		assert.Equal(t, "snap-bucket.s3.us-east-1.amazonaws.com", u.Host)
		assert.Equal(t, "/cloud-reports/org/team/upload/1.pb.gz", u.Path)
		assert.Equal(t, "900", query.Get("X-Amz-Expires"))
		assert.NotEmpty(t, query.Get("X-Amz-Signature"))
		assert.ElementsMatch(t,
			[]string{"content-length", "host", "x-amz-checksum-sha256"},
			strings.Split(query.Get("X-Amz-SignedHeaders"), ";"))
		assert.Equal(t, http.Header{
			"Content-Length":        {"1234"},
			"X-Amz-Checksum-Sha256": {base64.StdEncoding.EncodeToString(sum[:])},
		}, headers)
		assert.WithinDuration(t, notBefore.Add(15*time.Minute), expiresAt, 2*time.Second)
		assertNotAfterURLExpiry(t, rawURL, expiresAt)
	})

	invalid := []struct {
		name string
		key  string
		size int64
		sum  []byte
		ttl  time.Duration
	}{
		{name: "empty key", key: "///", size: 1, sum: sum[:], ttl: time.Minute},
		{name: "zero size", key: "k", size: 0, sum: sum[:], ttl: time.Minute},
		{name: "negative size", key: "k", size: -1, sum: sum[:], ttl: time.Minute},
		{name: "short checksum", key: "k", size: 1, sum: sum[:31], ttl: time.Minute},
		{name: "no checksum", key: "k", size: 1, sum: nil, ttl: time.Minute},
		{name: "zero ttl", key: "k", size: 1, sum: sum[:], ttl: 0},
	}
	for _, tc := range invalid {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			_, _, _, err := driver.PresignedPutURL(context.Background(), tc.key, tc.size, tc.sum, tc.ttl)
			assert.Error(t, err)
		})
	}

	t.Run("propagates a cancelled context to the credential provider", func(t *testing.T) {
		ctxDriver := newTestS3Driver(t, withContextAwareCredentials)

		_, _, _, err := ctxDriver.PresignedPutURL(cancelledContext(), "k", 1, sum[:], time.Minute)
		require.Error(t, err)
		assert.ErrorIs(t, err, context.Canceled)
	})
}

func TestS3StorageDriverPresignExpiryFollowsCredentials(t *testing.T) {
	sum := sha256.Sum256([]byte("report"))
	ttl := 15 * time.Minute
	now := time.Now().UTC().Truncate(time.Second)

	presigners := []struct {
		name    string
		presign func(d *s3StorageDriver) (string, time.Time, error)
	}{
		{
			name: "get",
			presign: func(d *s3StorageDriver) (string, time.Time, error) {
				return d.PresignedGetURL(context.Background(), "reports/1.pb.gz", ttl)
			},
		},
		{
			name: "put",
			presign: func(d *s3StorageDriver) (string, time.Time, error) {
				u, _, expiresAt, err := d.PresignedPutURL(context.Background(), "reports/1.pb.gz", 1234, sum[:], ttl)
				return u, expiresAt, err
			},
		},
	}

	credentialCases := []struct {
		name         string
		credsExpire  time.Time
		wantCredsExp bool
	}{
		{name: "credentials that expire before the ttl", credsExpire: now.Add(2 * time.Minute), wantCredsExp: true},
		{name: "credentials that expire after the ttl", credsExpire: now.Add(time.Hour)},
	}

	for _, p := range presigners {
		for _, tc := range credentialCases {
			t.Run(p.name+" with "+tc.name, func(t *testing.T) {
				driver := newTestS3Driver(t, func(o *s3.Options) {
					o.Credentials = credentials.StaticCredentialsProvider{Value: aws.Credentials{
						AccessKeyID:     "AKIAEXAMPLE",
						SecretAccessKey: "secretEXAMPLE",
						SessionToken:    "tokenEXAMPLE",
						CanExpire:       true,
						Expires:         tc.credsExpire,
					}}
				})

				notBefore := time.Now()
				rawURL, expiresAt, err := p.presign(driver)
				require.NoError(t, err)

				if tc.wantCredsExp {
					assert.Equal(t, tc.credsExpire, expiresAt)
				} else {
					assert.WithinDuration(t, notBefore.Add(ttl), expiresAt, 2*time.Second)
				}
				assertNotAfterURLExpiry(t, rawURL, expiresAt)
			})
		}
	}
}

type rotatingCredentials struct {
	values []aws.Credentials
	calls  int
}

func (r *rotatingCredentials) Retrieve(context.Context) (aws.Credentials, error) {
	v := r.values[min(r.calls, len(r.values)-1)]
	r.calls++
	return v, nil
}

func TestS3StorageDriverPresignSignsWithTheCappedCredentials(t *testing.T) {
	sum := sha256.Sum256([]byte("report"))
	ttl := 15 * time.Minute
	now := time.Now().UTC()

	presigners := map[string]func(d *s3StorageDriver) (string, time.Time, error){
		"get": func(d *s3StorageDriver) (string, time.Time, error) {
			return d.PresignedGetURL(context.Background(), "reports/1.pb.gz", ttl)
		},
		"put": func(d *s3StorageDriver) (string, time.Time, error) {
			u, _, expiresAt, err := d.PresignedPutURL(context.Background(), "reports/1.pb.gz", 1234, sum[:], ttl)
			return u, expiresAt, err
		},
	}

	for name, presign := range presigners {
		t.Run(name, func(t *testing.T) {
			provider := &rotatingCredentials{values: []aws.Credentials{
				{AccessKeyID: "AKIAFIRST", SecretAccessKey: "secret", SessionToken: "token", CanExpire: true, Expires: now.Add(time.Hour)},
				{AccessKeyID: "AKIASECOND", SecretAccessKey: "secret", SessionToken: "token", CanExpire: true, Expires: now.Add(time.Minute)},
			}}
			driver := newTestS3Driver(t, func(o *s3.Options) { o.Credentials = provider })

			rawURL, expiresAt, err := presign(driver)
			require.NoError(t, err)

			u, err := url.Parse(rawURL)
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(u.Query().Get("X-Amz-Credential"), "AKIAFIRST/"),
				"the signer must use the credentials that set the expiry")
			assert.Equal(t, 1, provider.calls)
			assertNotAfterURLExpiry(t, rawURL, expiresAt)
		})
	}
}

func TestS3StorageDriverPresignTTLInWholeSeconds(t *testing.T) {
	driver := newTestS3Driver(t)

	rawURL, expiresAt, err := driver.PresignedGetURL(context.Background(), "reports/1.pb.gz", 1500*time.Millisecond)
	require.NoError(t, err)

	u, err := url.Parse(rawURL)
	require.NoError(t, err)
	assert.Equal(t, "1", u.Query().Get("X-Amz-Expires"))

	date, err := time.Parse("20060102T150405Z", u.Query().Get("X-Amz-Date"))
	require.NoError(t, err)
	assert.Equal(t, date.Add(time.Second), expiresAt)

	_, _, err = driver.PresignedGetURL(context.Background(), "reports/1.pb.gz", 500*time.Millisecond)
	assert.ErrorContains(t, err, "presign ttl must be at least one second")

	sum := sha256.Sum256([]byte("report"))
	_, _, _, err = driver.PresignedPutURL(context.Background(), "reports/1.pb.gz", 1234, sum[:], 999*time.Millisecond)
	assert.ErrorContains(t, err, "presign ttl must be at least one second")
}

func TestS3StorageDriverStat(t *testing.T) {
	sum := sha256.Sum256([]byte("report"))
	sumBase64 := base64.StdEncoding.EncodeToString(sum[:])

	cases := []struct {
		name     string
		status   int
		headers  map[string]string
		want     ObjectInfo
		fails    bool
		notFound bool
	}{
		{
			name:    "returns the raw bytes of a full object checksum",
			status:  http.StatusOK,
			headers: map[string]string{"x-amz-checksum-sha256": sumBase64, "x-amz-checksum-type": "FULL_OBJECT"},
			want:    ObjectInfo{Size: 1234, SHA256: sum[:]},
		},
		{
			name:   "returns no checksum when the object has none",
			status: http.StatusOK,
			want:   ObjectInfo{Size: 1234},
		},
		{
			name:    "returns no checksum for a composite checksum",
			status:  http.StatusOK,
			headers: map[string]string{"x-amz-checksum-sha256": sumBase64 + "-3", "x-amz-checksum-type": "COMPOSITE"},
			want:    ObjectInfo{Size: 1234},
		},
		{
			name:    "fails on a checksum of the wrong length",
			status:  http.StatusOK,
			headers: map[string]string{"x-amz-checksum-sha256": base64.StdEncoding.EncodeToString(sum[:16])},
			fails:   true,
		},
		{
			name:    "fails on a checksum that is not base64",
			status:  http.StatusOK,
			headers: map[string]string{"x-amz-checksum-sha256": "abc-3"},
			fails:   true,
		},
		{
			name:     "wraps ErrNotFound for a missing object",
			status:   http.StatusNotFound,
			fails:    true,
			notFound: true,
		},
		{
			name:   "does not wrap ErrNotFound for a 403",
			status: http.StatusForbidden,
			fails:  true,
		},
		{
			name:   "does not wrap ErrNotFound for a 500",
			status: http.StatusInternalServerError,
			fails:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodHead, r.Method)
				assert.Equal(t, "/snap-bucket/reports/1.pb.gz", r.URL.Path)
				assert.Equal(t, "ENABLED", r.Header.Get("x-amz-checksum-mode"))

				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.Header().Set("Content-Length", "1234")
				w.WriteHeader(tc.status)
			}))
			t.Cleanup(srv.Close)

			info, err := newTestS3Driver(t, withTestEndpoint(srv.URL)).Stat(context.Background(), "/reports/1.pb.gz")

			if tc.fails {
				require.Error(t, err)
				if tc.notFound {
					assert.ErrorIs(t, err, ErrNotFound)
				} else {
					assert.NotErrorIs(t, err, ErrNotFound)
				}
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, info)
		})
	}
}

func TestS3StorageDriverGetContext(t *testing.T) {
	t.Run("stops a read when the context ends", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "1024")
			_, err := w.Write([]byte("first"))
			assert.NoError(t, err)
			w.(http.Flusher).Flush()

			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		t.Cleanup(srv.Close)
		t.Cleanup(func() { close(release) })

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		body, err := newTestS3Driver(t, withTestEndpoint(srv.URL)).GetContext(ctx, "reports/1.pb.gz")
		require.NoError(t, err)
		defer func() { assert.NoError(t, body.Close()) }()

		first := make([]byte, len("first"))
		_, err = io.ReadFull(body, first)
		require.NoError(t, err)
		assert.Equal(t, "first", string(first))

		cancel()

		readErr := make(chan error, 1)
		go func() {
			_, err := io.ReadAll(body)
			readErr <- err
		}()

		select {
		case err := <-readErr:
			assert.ErrorIs(t, err, context.Canceled)
		case <-time.After(5 * time.Second):
			require.FailNow(t, "read did not stop when the context ended")
		}
	})

	t.Run("fails on an ended context", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Fail(t, "request reached the server")
		}))
		t.Cleanup(srv.Close)

		_, err := newTestS3Driver(t, withTestEndpoint(srv.URL)).GetContext(cancelledContext(), "reports/1.pb.gz")
		assert.ErrorIs(t, err, context.Canceled)
	})

	errorCases := []struct {
		name     string
		status   int
		code     string
		notFound bool
	}{
		{name: "wraps ErrNotFound for a missing object", status: http.StatusNotFound, code: "NoSuchKey", notFound: true},
		{name: "does not wrap ErrNotFound for a 403", status: http.StatusForbidden, code: "AccessDenied"},
		{name: "does not wrap ErrNotFound for a 500", status: http.StatusInternalServerError, code: "InternalError"},
	}

	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(tc.status)
				_, err := fmt.Fprintf(w, "<Error><Code>%s</Code><Message>refused</Message></Error>", tc.code)
				assert.NoError(t, err)
			}))
			t.Cleanup(srv.Close)

			_, err := newTestS3Driver(t, withTestEndpoint(srv.URL)).GetContext(context.Background(), "reports/1.pb.gz")
			require.Error(t, err)
			if tc.notFound {
				assert.ErrorIs(t, err, ErrNotFound)
			} else {
				assert.NotErrorIs(t, err, ErrNotFound)
			}
		})
	}
}

func TestS3StorageDriverGetKeepsItsErrorOutput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, err := fmt.Fprint(w, "<Error><Code>NoSuchKey</Code><Message>refused</Message></Error>")
		assert.NoError(t, err)
	}))
	t.Cleanup(srv.Close)

	_, err := newTestS3Driver(t, withTestEndpoint(srv.URL)).Get("reports/1.pb.gz")
	require.Error(t, err)

	var noSuchKey *types.NoSuchKey
	assert.ErrorAs(t, err, &noSuchKey)
	assert.NotErrorIs(t, err, ErrNotFound)
	assert.NotContains(t, err.Error(), ErrNotFound.Error())
	assert.True(t, strings.HasPrefix(err.Error(), "s3 storage adapter: failed to get object: "))
}

// TestS3StorageDriver_Integration exercises Put/Get/Writer against a real
// S3-compatible endpoint (MinIO, LocalStack, real S3). Skipped unless
// SAFEDEP_S3_INTEGRATION_TEST=1.
//
// Env used:
//   - SAFEDEP_S3_INTEGRATION_BUCKET: bucket name (required; must exist)
//   - AWS_REGION, AWS_ENDPOINT_URL, AWS credentials: resolved by the SDK
//     default chain. For MinIO, set AWS_ENDPOINT_URL to the MinIO URL.
//
// Test shape:
//   - Generates a ULID-scoped run prefix so repeated / parallel runs
//     against a shared bucket don't collide.
//   - Each case cleans up its own object in t.Cleanup.
//   - Subtests run with t.Parallel() to get reasonable wall time.
//
// Checkout docs/s3_test_minio.md for running integration tests with MinIO
func TestS3StorageDriver_Integration(t *testing.T) {
	if os.Getenv("SAFEDEP_S3_INTEGRATION_TEST") != "1" {
		t.Skip("integration test skipped; set SAFEDEP_S3_INTEGRATION_TEST=1 to run")
	}

	bucket := os.Getenv("SAFEDEP_S3_INTEGRATION_BUCKET")
	require.NotEmpty(t, bucket, "SAFEDEP_S3_INTEGRATION_BUCKET must be set")

	// Force path-style addressing for the integration test. The SDK
	// defaults to virtual-hosted-style (bucket.host), which requires the
	// S3-compatible server to recognize bucket subdomains — MinIO does
	// this only when MINIO_DOMAIN is set. Path-style (host/bucket) works
	// against MinIO, LocalStack, and real S3 uniformly, so we pin it
	// here via WithS3Client to keep the test portable across targets.
	cfg, err := awsconfig.LoadDefaultConfig(context.Background())
	require.NoError(t, err)
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.UsePathStyle = true
	})

	driver, err := NewS3StorageDriver(
		S3StorageDriverConfig{BucketName: bucket},
		WithS3Client(client),
	)
	require.NoError(t, err)

	runPrefix := fmt.Sprintf("safedep-dry-integration/%s", ulid.Make().String())
	t.Logf("integration run prefix: %s", runPrefix)

	roundTripCases := []struct {
		name   string
		keySuf string
		body   []byte
		upload func(t *testing.T, key string, body []byte)
	}{
		{
			name:   "Put: small ascii",
			keySuf: "put-small.txt",
			body:   []byte("Hello, S3!"),
			upload: putViaPut(driver),
		},
		{
			name:   "Put: utf-8 body",
			keySuf: "put-utf8.txt",
			body:   []byte("héllo 世界 🚀"),
			upload: putViaPut(driver),
		},
		{
			name:   "Put: empty body",
			keySuf: "put-empty.bin",
			body:   []byte{},
			upload: putViaPut(driver),
		},
		{
			name:   "Put: nested key path",
			keySuf: "put-nested/a/b/c.txt",
			body:   []byte("nested"),
			upload: putViaPut(driver),
		},
		{
			name:   "Writer: small body",
			keySuf: "writer-small.txt",
			body:   []byte("Hello from writer!"),
			upload: putViaWriter(driver),
		},
		{
			name:   "Writer: empty body",
			keySuf: "writer-empty.bin",
			body:   []byte{},
			upload: putViaWriter(driver),
		},
		{
			// 6 MiB exceeds the SDK's default 5 MiB part size, forcing
			// the transfermanager to exercise its multipart path.
			name:   "Writer: 6 MiB body exercises multipart",
			keySuf: "writer-large.bin",
			body:   randomBytes(t, 6<<20),
			upload: putViaWriter(driver),
		},
	}

	for _, tc := range roundTripCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			key := runPrefix + "/" + tc.keySuf
			t.Cleanup(func() { deleteKey(t, driver, key) })

			tc.upload(t, key, tc.body)

			reader, err := driver.Get(key)
			require.NoError(t, err)
			defer func() { _ = reader.Close() }()

			got, err := io.ReadAll(reader)
			require.NoError(t, err)
			assert.Equal(t, tc.body, got, "round-trip content mismatch")
		})
	}

	t.Run("Get returns error for missing key", func(t *testing.T) {
		t.Parallel()
		_, err := driver.Get(runPrefix + "/does-not-exist.txt")
		assert.Error(t, err)
	})

	t.Run("Put overwrites existing object", func(t *testing.T) {
		t.Parallel()

		key := runPrefix + "/overwrite.txt"
		t.Cleanup(func() { deleteKey(t, driver, key) })

		require.NoError(t, driver.Put(key, strings.NewReader("first")))
		require.NoError(t, driver.Put(key, strings.NewReader("second")))

		reader, err := driver.Get(key)
		require.NoError(t, err)
		defer func() { _ = reader.Close() }()

		got, err := io.ReadAll(reader)
		require.NoError(t, err)
		assert.Equal(t, "second", string(got))
	})

	t.Run("presigned PUT stores only the signed body", func(t *testing.T) {
		t.Parallel()

		key := runPrefix + "/presigned-put.bin"
		t.Cleanup(func() { deleteKey(t, driver, key) })

		body := []byte("signed body")
		sum := sha256.Sum256(body)
		rawURL, headers, _, err := driver.PresignedPutURL(context.Background(), key, int64(len(body)), sum[:], time.Minute)
		require.NoError(t, err)

		refused := []int{http.StatusBadRequest, http.StatusForbidden}
		assert.Contains(t, refused, putPresigned(t, rawURL, headers, []byte("other body!")))
		assert.Contains(t, refused, putPresigned(t, rawURL, headers, []byte("signed body, longer")))
		assert.Equal(t, http.StatusOK, putPresigned(t, rawURL, headers, body))

		info, err := driver.Stat(context.Background(), key)
		require.NoError(t, err)
		assert.Equal(t, ObjectInfo{Size: int64(len(body)), SHA256: sum[:]}, info)

		reader, err := driver.GetContext(context.Background(), key)
		require.NoError(t, err)
		defer func() { assert.NoError(t, reader.Close()) }()

		got, err := io.ReadAll(reader)
		require.NoError(t, err)
		assert.Equal(t, body, got)
	})

	t.Run("Stat wraps ErrNotFound for a missing key", func(t *testing.T) {
		t.Parallel()
		_, err := driver.Stat(context.Background(), runPrefix+"/does-not-exist.txt")
		assert.ErrorIs(t, err, ErrNotFound)
	})

	t.Run("prefix-only keys are rejected", func(t *testing.T) {
		t.Parallel()
		assert.Error(t, driver.Put("///", strings.NewReader("x")))
		_, err := driver.Get("///")
		assert.Error(t, err)
		_, err = driver.Writer("///")
		assert.Error(t, err)
	})
}

func putViaPut(driver *s3StorageDriver) func(t *testing.T, key string, body []byte) {
	return func(t *testing.T, key string, body []byte) {
		t.Helper()
		require.NoError(t, driver.Put(key, bytes.NewReader(body)))
	}
}

func putViaWriter(driver *s3StorageDriver) func(t *testing.T, key string, body []byte) {
	return func(t *testing.T, key string, body []byte) {
		t.Helper()
		w, err := driver.Writer(key)
		require.NoError(t, err)
		_, err = io.Copy(w, bytes.NewReader(body))
		require.NoError(t, err)
		require.NoError(t, w.Close())
	}
}

func putPresigned(t *testing.T, rawURL string, headers http.Header, body []byte) int {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, rawURL, bytes.NewReader(body))
	require.NoError(t, err)
	req.Header = headers.Clone()

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { assert.NoError(t, resp.Body.Close()) }()

	return resp.StatusCode
}

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	buf := make([]byte, n)
	_, err := rand.Read(buf)
	require.NoError(t, err)
	return buf
}

// deleteKey removes a test object. Uses driver internals because our
// Storage interface deliberately has no Delete — integration tests clean
// up their own objects to keep the bucket tidy across runs.
func deleteKey(t *testing.T, driver *s3StorageDriver, key string) {
	t.Helper()
	keyName, err := driver.prefix(key)
	if err != nil {
		t.Logf("cleanup: failed to prefix key %q: %v", key, err)
		return
	}
	_, err = driver.client.DeleteObject(context.Background(), &s3.DeleteObjectInput{
		Bucket: aws.String(driver.config.BucketName),
		Key:    aws.String(keyName),
	})
	if err != nil {
		t.Logf("cleanup: failed to delete %q: %v", keyName, err)
	}
}
