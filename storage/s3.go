package storage

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// S3StorageDriverConfig is the config for the S3 storage driver.
//
// BucketName is the only field exposed. Region, endpoint, and credentials
// are resolved from the AWS SDK default configuration chain (env vars,
// shared config/credentials files, IMDS, IAM roles / IRSA). In particular,
// LoadDefaultConfig honors AWS_REGION, AWS_ENDPOINT_URL, and
// AWS_ENDPOINT_URL_S3 — see env_config.go in the SDK:
//
//	https://github.com/aws/aws-sdk-go-v2/blob/main/config/env_config.go
type S3StorageDriverConfig struct {
	BucketName string
}

type s3StorageDriver struct {
	client     *s3.Client
	transferer *transfermanager.Client
	config     S3StorageDriverConfig
	ctx        context.Context
}

type s3StorageDriverOpts func(*s3StorageDriver)

// WithS3Client injects a pre-built *s3.Client. Used for tests and for
// callers that need custom SDK config (path-style addressing for MinIO,
// custom retryer, tracing middleware, etc.).
func WithS3Client(client *s3.Client) s3StorageDriverOpts {
	return func(d *s3StorageDriver) {
		d.client = client
	}
}

var (
	_ StorageWriter       = (*s3StorageDriver)(nil)
	_ PresignedStorage    = (*s3StorageDriver)(nil)
	_ PresignedPutStorage = (*s3StorageDriver)(nil)
	_ StatStorage         = (*s3StorageDriver)(nil)
	_ ContextStorage      = (*s3StorageDriver)(nil)
)

// NewS3StorageDriver constructs an S3-backed StorageWriter.
//
// Uploads go through feature/s3/transfermanager (GA 2026-01-30), the
// successor to the deprecated feature/s3/manager. transfermanager's
// UploadObject takes an io.Reader body; since StorageWriter.Writer must
// expose io.WriteCloser, we bridge the two with io.Pipe in Writer() — see
// that method for details. GetObject still uses *s3.Client directly,
// because transfermanager's GetObject returns an io.Reader (not a
// ReadCloser) and we need the ReadCloser contract for consumers. See:
//
//	https://github.com/aws/aws-sdk-go-v2/discussions/3306
//	https://pkg.go.dev/github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager
func NewS3StorageDriver(config S3StorageDriverConfig,
	opts ...s3StorageDriverOpts) (*s3StorageDriver, error) {
	if config.BucketName == "" {
		return nil, fmt.Errorf("s3 storage adapter: bucket name is required")
	}

	d := &s3StorageDriver{
		config: config,
		ctx:    context.Background(),
	}

	for _, opt := range opts {
		opt(d)
	}

	if d.client == nil {
		// LoadDefaultConfig walks the SDK's default credential provider
		// chain in this order (per the AWS SDK for Go V2 developer guide):
		//
		//   1. Static env vars (AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY /
		//      AWS_SESSION_TOKEN)
		//   2. Web Identity Token file (AWS_WEB_IDENTITY_TOKEN_FILE) —
		//      this is how EKS IRSA / Pod Identity delivers credentials
		//   3. Shared credentials / config files (~/.aws/{credentials,config})
		//   4. ECS task role (AWS_CONTAINER_CREDENTIALS_RELATIVE_URI /
		//      AWS_CONTAINER_CREDENTIALS_FULL_URI)
		//   5. EC2 instance profile via IMDS (IMDSv2 preferred)
		//
		// Result: EC2 instance roles, ECS task roles, and EKS IRSA all
		// work out-of-the-box — just attach the right IAM role to the
		// instance / task / service account. Reference:
		//
		//   https://docs.aws.amazon.com/sdk-for-go/v2/developer-guide/configure-gosdk.html#specifying-credentials
		//
		// Caveats:
		//   - Set AWS_EC2_METADATA_DISABLED=true off-EC2 to skip the
		//     IMDS probe and avoid a startup delay on non-EC2 hosts.
		//   - On EKS, prefer IRSA / Pod Identity over the node's IMDS
		//     role: IRSA scopes credentials to the pod; node IMDS grants
		//     whatever the underlying EC2 role has.
		cfg, err := awsconfig.LoadDefaultConfig(d.ctx)
		if err != nil {
			return nil, fmt.Errorf("s3 storage adapter: failed to load AWS config: %w", err)
		}
		d.client = s3.NewFromConfig(cfg)
	}

	d.transferer = transfermanager.New(d.client)

	return d, nil
}

func (d *s3StorageDriver) Put(key string, reader io.Reader) error {
	keyName, err := d.prefix(key)
	if err != nil {
		return fmt.Errorf("s3 storage adapter: failed to prefix key: %w", err)
	}

	_, err = d.transferer.UploadObject(d.ctx, &transfermanager.UploadObjectInput{
		Bucket: aws.String(d.config.BucketName),
		Key:    aws.String(keyName),
		Body:   reader,
	})
	if err != nil {
		return fmt.Errorf("s3 storage adapter: failed to upload object: %w", err)
	}

	return nil
}

func (d *s3StorageDriver) Get(key string) (io.ReadCloser, error) {
	return d.getObject(d.ctx, key, func(err error) error { return err })
}

// GetContext returns the object body as a stream. The SDK binds the HTTP
// request to ctx, so a read of the body fails when ctx ends.
func (d *s3StorageDriver) GetContext(ctx context.Context, key string) (io.ReadCloser, error) {
	return d.getObject(ctx, key, withNotFound)
}

// getObject is the read of Get and GetContext. Get keeps its error output
// from before ErrNotFound, so only GetContext maps the error.
func (d *s3StorageDriver) getObject(ctx context.Context, key string, mapErr func(error) error) (io.ReadCloser, error) {
	keyName, err := d.prefix(key)
	if err != nil {
		return nil, fmt.Errorf("s3 storage adapter: failed to prefix key: %w", err)
	}

	out, err := d.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(d.config.BucketName),
		Key:    aws.String(keyName),
	})
	if err != nil {
		return nil, fmt.Errorf("s3 storage adapter: failed to get object: %w", mapErr(err))
	}

	return out.Body, nil
}

// Stat calls HeadObject with the checksum mode on, so S3 returns the
// checksum that the writer stored.
func (d *s3StorageDriver) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	keyName, err := d.prefix(key)
	if err != nil {
		return ObjectInfo{}, fmt.Errorf("s3 storage adapter: failed to prefix key: %w", err)
	}

	out, err := d.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket:       aws.String(d.config.BucketName),
		Key:          aws.String(keyName),
		ChecksumMode: types.ChecksumModeEnabled,
	})
	if err != nil {
		return ObjectInfo{}, fmt.Errorf("s3 storage adapter: failed to head object: %w", withNotFound(err))
	}

	sum, err := fullObjectSHA256(out)
	if err != nil {
		return ObjectInfo{}, err
	}

	return ObjectInfo{Size: aws.ToInt64(out.ContentLength), SHA256: sum}, nil
}

// fullObjectSHA256 decodes the base64 SHA-256 that S3 returns. A composite
// checksum of a multipart upload is a hash of the part hashes, not of the
// content, so it gives nil.
func fullObjectSHA256(out *s3.HeadObjectOutput) ([]byte, error) {
	if out.ChecksumSHA256 == nil || out.ChecksumType == types.ChecksumTypeComposite {
		return nil, nil
	}

	sum, err := base64.StdEncoding.DecodeString(*out.ChecksumSHA256)
	if err != nil {
		return nil, fmt.Errorf("s3 storage adapter: failed to decode sha256 checksum: %w", err)
	}

	if len(sum) != sha256.Size {
		return nil, fmt.Errorf("s3 storage adapter: sha256 checksum has %d bytes, want %d", len(sum), sha256.Size)
	}

	return sum, nil
}

func withNotFound(err error) error {
	var noSuchKey *types.NoSuchKey
	var notFound *types.NotFound
	if errors.As(err, &noSuchKey) || errors.As(err, &notFound) {
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}

	return err
}

// Writer bridges io.WriteCloser semantics onto S3. Neither s3.PutObject
// nor transfermanager.UploadObject expose an io.Writer — both take an
// io.Reader body. We pipe writes from the returned WriteCloser into a
// goroutine that feeds UploadObject. Memory is bounded by the
// transfermanager's part size × concurrency, independent of object size.
// Reference for transfermanager config and behavior:
//
//	https://pkg.go.dev/github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager
//
// The io.Pipe + goroutine pattern follows the same shape AWS uses for
// arbitrary-sized streams in aws-sdk-go-v2 examples.
func (d *s3StorageDriver) Writer(key string) (io.WriteCloser, error) {
	keyName, err := d.prefix(key)
	if err != nil {
		return nil, fmt.Errorf("s3 storage adapter: failed to prefix key: %w", err)
	}

	pr, pw := io.Pipe()
	errCh := make(chan error, 1)

	go func() {
		_, err := d.transferer.UploadObject(d.ctx, &transfermanager.UploadObjectInput{
			Bucket: aws.String(d.config.BucketName),
			Key:    aws.String(keyName),
			Body:   pr,
		})
		// Unblock any pending Write on the pipe if the upload errored
		// mid-stream; the caller's next Write will observe err.
		pr.CloseWithError(err)
		errCh <- err
	}()

	return &s3Writer{pw: pw, errCh: errCh}, nil
}

type s3Writer struct {
	pw    *io.PipeWriter
	errCh chan error
}

func (w *s3Writer) Write(p []byte) (int, error) {
	return w.pw.Write(p)
}

// Close signals EOF to the uploader goroutine and blocks until the upload
// finishes. We MUST NOT return before the object is durable — otherwise
// callers would observe a successful Close() with a subsequent Get()
// returning NoSuchKey.
func (w *s3Writer) Close() error {
	if err := w.pw.Close(); err != nil {
		return fmt.Errorf("s3 storage adapter: failed to close writer: %w", err)
	}

	if err := <-w.errCh; err != nil {
		return fmt.Errorf("s3 storage adapter: upload failed: %w", err)
	}

	return nil
}

// PresignedGetURL returns a pre-signed S3 GET URL for the object at key, valid
// for ttl, and the time at which the URL expires. That time is ttl from now,
// or the expiry of the signing credentials when it comes first. ctx bounds the
// signing call so a caller can cancel or deadline it. Pre-signing is normally a
// local operation — no network round-trip — but the SDK may consult the
// credential-provider chain / KMS; it does NOT verify that the object exists: an
// absent key yields a URL that 404s on use, so callers that need existence
// guarantees must check separately.
func (d *s3StorageDriver) PresignedGetURL(ctx context.Context, key string, ttl time.Duration) (string, time.Time, error) {
	target, err := d.presignTarget(ctx, key, ttl)
	if err != nil {
		return "", time.Time{}, err
	}

	req, err := s3.NewPresignClient(d.client).PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(d.config.BucketName),
		Key:    aws.String(target.key),
	}, target.options...)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("s3 storage adapter: failed to presign get object: %w", err)
	}

	return req.URL, target.expiresAt, nil
}

// PresignedPutURL signs Content-Length and x-amz-checksum-sha256 as headers.
// S3 refuses a PUT whose headers do not match the signature, and it refuses a
// body whose SHA-256 does not match the header. The client must send a fixed
// Content-Length, not a chunked body. The SDK does not sign a Content-Length
// of zero, so size must be positive. headers omits Host, because the HTTP
// client sets it from the URL.
func (d *s3StorageDriver) PresignedPutURL(ctx context.Context, key string, size int64, sum []byte,
	ttl time.Duration) (string, http.Header, time.Time, error) {
	if size <= 0 {
		return "", nil, time.Time{}, fmt.Errorf("s3 storage adapter: presign size must be positive")
	}

	if len(sum) != sha256.Size {
		return "", nil, time.Time{}, fmt.Errorf("s3 storage adapter: presign sha256 has %d bytes, want %d", len(sum), sha256.Size)
	}

	target, err := d.presignTarget(ctx, key, ttl)
	if err != nil {
		return "", nil, time.Time{}, err
	}

	req, err := s3.NewPresignClient(d.client).PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket:         aws.String(d.config.BucketName),
		Key:            aws.String(target.key),
		ContentLength:  aws.Int64(size),
		ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(sum)),
	}, target.options...)
	if err != nil {
		return "", nil, time.Time{}, fmt.Errorf("s3 storage adapter: failed to presign put object: %w", err)
	}

	headers := req.SignedHeader.Clone()
	headers.Del("Host")

	return req.URL, headers, target.expiresAt, nil
}

// presignPlan is the key, the expiry time and the presign options of one
// presign call.
type presignPlan struct {
	key       string
	expiresAt time.Time
	options   []func(*s3.PresignOptions)
}

// presignTarget checks the key and the ttl of a presign call, and returns the
// expiry time and the presign options.
//
// The SDK signs X-Amz-Expires in whole seconds, and it signs 900 seconds for a
// ttl that rounds to zero. So the ttl is truncated to whole seconds, and a ttl
// of less than one second is refused.
//
// The clock is read before the SDK signs, and truncated to whole seconds as
// X-Amz-Date is. S3 refuses a presigned URL after the signing credentials
// expire, so temporary credentials that expire first set the expiry time. The
// call retrieves the credentials once and gives the same credentials to the
// signer, so the cap and the signature use one set. The URL does not expire
// before expiresAt.
func (d *s3StorageDriver) presignTarget(ctx context.Context, key string, ttl time.Duration) (presignPlan, error) {
	ttl = ttl.Truncate(time.Second)
	if ttl < time.Second {
		return presignPlan{}, fmt.Errorf("s3 storage adapter: presign ttl must be at least one second")
	}

	keyName, err := d.prefix(key)
	if err != nil {
		return presignPlan{}, fmt.Errorf("s3 storage adapter: failed to prefix key: %w", err)
	}

	target := presignPlan{
		key:       keyName,
		expiresAt: time.Now().UTC().Truncate(time.Second).Add(ttl),
		options:   []func(*s3.PresignOptions){s3.WithPresignExpires(ttl)},
	}

	provider := d.client.Options().Credentials
	if provider == nil {
		return target, nil
	}

	creds, err := provider.Retrieve(ctx)
	if err != nil {
		return presignPlan{}, fmt.Errorf("s3 storage adapter: failed to retrieve credentials: %w", err)
	}

	if creds.CanExpire && creds.Expires.Before(target.expiresAt) {
		target.expiresAt = creds.Expires.UTC()
	}

	target.options = append(target.options, s3.WithPresignClientFromClientOptions(func(o *s3.Options) {
		o.Credentials = aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return creds, nil
		})
	}))

	return target, nil
}

func (d *s3StorageDriver) prefix(key string) (string, error) {
	key = strings.TrimLeft(key, "/")
	key = strings.TrimRight(key, "/")
	if len(key) == 0 {
		return "", fmt.Errorf("S3 Driver: key cannot be empty")
	}

	return key, nil
}
