package verifier

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

// Verifier checks keyless Sigstore bundles against one trusted root.
type Verifier struct {
	trusted root.TrustedMaterial
}

// New returns a verifier for the trusted material, usually the public-good trusted root.
func New(trusted root.TrustedMaterial) *Verifier {
	return &Verifier{trusted: trusted}
}

// FetchTrustedRoot fetches the Sigstore public-good trusted root through TUF, with the default TUF
// cache folder. sigstore-go embeds the TUF root.json, which only starts the chain of trust. The trusted
// root itself comes from the TUF repository, so a new Fulcio key or Rekor shard needs no new release of
// a program that uses this package.
func FetchTrustedRoot() (*root.TrustedRoot, error) {
	return fetchTrustedRoot(tuf.DefaultOptions())
}

// FetchTrustedRootWithCacheDir is FetchTrustedRoot with the TUF cache in cacheDir, for a program that
// keeps its state in a folder of its own. An empty cacheDir is an error. It has no deadline. A program
// that must not wait forever on a TUF server that stops uses FetchTrustedRootContext.
func FetchTrustedRootWithCacheDir(cacheDir string) (*root.TrustedRoot, error) {
	if cacheDir == "" {
		return nil, errEmptyTUFCache
	}
	return fetchTrustedRoot(tuf.DefaultOptions().WithCachePath(cacheDir))
}

// FetchTrustedRootContext is FetchTrustedRootWithCacheDir with a context and an HTTP client. Each TUF
// download uses ctx, so a deadline or a cancel of ctx stops a fetch from a TUF server that does not
// reply. The error then wraps the error of ctx. A nil client is http.DefaultClient. A download that
// fails before the response headers, with a network error, a 429 or a 5xx, tries again a few times,
// with a backoff that ends when ctx ends. A failure while the body is read, another 4xx and a file
// that TUF refuses do not try again.
func FetchTrustedRootContext(ctx context.Context, cacheDir string, client *http.Client) (*root.TrustedRoot, error) {
	if cacheDir == "" {
		return nil, errEmptyTUFCache
	}
	return fetchTrustedRootContext(ctx, tuf.DefaultOptions().WithCachePath(cacheDir), client)
}

var errEmptyTUFCache = errors.New("fetch the Sigstore trusted root: the TUF cache folder is empty")

// fetchTrustedRootContext takes the TUF options, so that a test can name a TUF server of its own.
func fetchTrustedRootContext(ctx context.Context, opts *tuf.Options, client *http.Client) (*root.TrustedRoot, error) {
	if client == nil {
		client = http.DefaultClient
	}
	return fetchTrustedRoot(opts.WithFetcher(newContextFetcher(ctx, client)))
}

func fetchTrustedRoot(opts *tuf.Options) (*root.TrustedRoot, error) {
	tr, err := root.FetchTrustedRootWithOptions(opts)
	if err != nil {
		return nil, fmt.Errorf("fetch the Sigstore trusted root through TUF: %w", err)
	}
	return tr, nil
}

// LoadTrustedRoot reads a trusted_root.json file.
func LoadTrustedRoot(path string) (*root.TrustedRoot, error) {
	tr, err := root.NewTrustedRootFromPath(path)
	if err != nil {
		return nil, fmt.Errorf("load trusted root %s: %w", path, err)
	}
	return tr, nil
}

// VerifyBlob checks, in this order, that the bundle signs blob with a certificate that matches id
// exactly, and that each transparency log entry of the bundle carries a Rekor inclusion proof that
// verifies against the trusted root. It returns the certificate summary.
func (v *Verifier) VerifyBlob(blob, bundleJSON []byte, id Identity) (*certificate.Summary, error) {
	ci, err := id.certificateIdentity()
	if err != nil {
		return nil, err
	}
	var b bundle.Bundle
	if err := b.UnmarshalJSON(bundleJSON); err != nil {
		return nil, fmt.Errorf("parse bundle: %w", err)
	}
	entries, err := b.TlogEntries()
	if err != nil {
		return nil, fmt.Errorf("read transparency log entries: %w", err)
	}
	if len(entries) == 0 {
		return nil, errors.New("bundle has no transparency log entry")
	}
	for i, e := range entries {
		if !e.HasInclusionProof() {
			return nil, fmt.Errorf("transparency log entry %d has no inclusion proof", i)
		}
	}
	sev, err := verify.NewVerifier(v.trusted, verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1))
	if err != nil {
		return nil, fmt.Errorf("make verifier: %w", err)
	}
	res, err := sev.Verify(&b, verify.NewPolicy(
		verify.WithArtifact(bytes.NewReader(blob)),
		verify.WithCertificateIdentity(ci),
	))
	if err != nil {
		return nil, fmt.Errorf("verify bundle: %w", err)
	}
	if res.Signature == nil || res.Signature.Certificate == nil {
		return nil, errors.New("verify bundle: the signature has no certificate")
	}
	// sigstore-go checked the identity already. The second check keeps the exact match in one place
	// that the tests cover without a bundle.
	if err := id.Match(*res.Signature.Certificate); err != nil {
		return nil, err
	}
	return res.Signature.Certificate, nil
}

// VerifyChecksums verifies the bundle of a release's checksums.txt against id and returns the digest
// of each file that checksums.txt names.
func (v *Verifier) VerifyChecksums(checksums, bundleJSON []byte, id Identity) (map[string]string, error) {
	if _, err := v.VerifyBlob(checksums, bundleJSON, id); err != nil {
		return nil, fmt.Errorf("checksums.txt: %w", err)
	}
	return ParseChecksums(checksums)
}
