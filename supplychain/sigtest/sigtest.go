// Package sigtest signs blobs for tests with a private Sigstore: a Fulcio CA, a Rekor log and a
// timestamp authority that exist only in the test process. It writes real bundles with a GitHub
// Actions certificate and a Rekor inclusion proof, so a test runs the full verifier against an identity
// that no public bundle has.
//
// Only test code may import this package. Its trusted material trusts a CA whose key is in the test
// process, so a program that verifies with it accepts any signature that the test makes.
package sigtest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"net/url"
	"time"

	protobundle "github.com/sigstore/protobuf-specs/gen/pb-go/bundle/v1"
	protocommon "github.com/sigstore/protobuf-specs/gen/pb-go/common/v1"
	protorekor "github.com/sigstore/protobuf-specs/gen/pb-go/rekor/v1"
	"github.com/sigstore/rekor/pkg/types"
	"github.com/sigstore/rekor/pkg/types/hashedrekord"
	_ "github.com/sigstore/rekor/pkg/types/hashedrekord/v0.0.1" // registers the entry version
	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/testing/ca"
	"github.com/sigstore/sigstore-go/pkg/tlog"
	"google.golang.org/protobuf/encoding/protojson"
)

// Cert holds the fields of the GitHub Actions certificate that a bundle carries.
type Cert struct {
	SAN          string
	Issuer       string
	RepositoryID string
	Ref          string
	Commit       string
}

// Sigstore is one private Sigstore.
type Sigstore struct {
	virtual   *ca.VirtualSigstore
	fulcio    *root.FulcioCertificateAuthority
	interKey  *ecdsa.PrivateKey
	interCert *x509.Certificate
}

// New makes a private Sigstore. The Rekor log and the timestamp authority come from sigstore-go's
// VirtualSigstore. The Fulcio CA is this package's own, because the virtual one cannot add the
// GitHub Actions extensions to a certificate.
func New() (*Sigstore, error) {
	v, err := ca.NewVirtualSigstore()
	if err != nil {
		return nil, err
	}
	rootCert, rootKey, err := ca.GenerateRootCa()
	if err != nil {
		return nil, err
	}
	interCert, interKey, err := ca.GenerateFulcioIntermediate(rootCert, rootKey)
	if err != nil {
		return nil, err
	}
	return &Sigstore{
		virtual: v,
		fulcio: &root.FulcioCertificateAuthority{
			Root:                rootCert,
			Intermediates:       []*x509.Certificate{interCert},
			ValidityPeriodStart: time.Now().Add(-5 * time.Hour),
			ValidityPeriodEnd:   time.Now().Add(time.Hour),
			URI:                 "https://fulcio.sigtest.invalid",
		},
		interKey:  interKey,
		interCert: interCert,
	}, nil
}

// TrustedMaterial returns the trusted root of this Sigstore.
func (s *Sigstore) TrustedMaterial() root.TrustedMaterial {
	return material{VirtualSigstore: s.virtual, fulcio: s.fulcio}
}

type material struct {
	*ca.VirtualSigstore
	fulcio *root.FulcioCertificateAuthority
}

func (m material) FulcioCertificateAuthorities() []root.CertificateAuthority {
	return []root.CertificateAuthority{m.fulcio}
}

// Sign returns the JSON bundle of a keyless signature of blob with a certificate of c. With
// inclusionProof false, the Rekor entry carries only a signed entry timestamp.
func (s *Sigstore) Sign(blob []byte, c Cert, inclusionProof bool) ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	leaf, err := s.leafCert(c, &key.PublicKey, now)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(blob)
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		return nil, err
	}
	entry, err := s.rekorEntry(leaf, digest[:], sig, now.Unix(), inclusionProof)
	if err != nil {
		return nil, err
	}
	b := &protobundle.Bundle{
		MediaType: "application/vnd.dev.sigstore.bundle.v0.3+json",
		VerificationMaterial: &protobundle.VerificationMaterial{
			Content:     &protobundle.VerificationMaterial_Certificate{Certificate: &protocommon.X509Certificate{RawBytes: leaf.Raw}},
			TlogEntries: []*protorekor.TransparencyLogEntry{entry},
		},
		Content: &protobundle.Bundle_MessageSignature{MessageSignature: &protocommon.MessageSignature{
			MessageDigest: &protocommon.HashOutput{Algorithm: protocommon.HashAlgorithm_SHA2_256, Digest: digest[:]},
			Signature:     sig,
		}},
	}
	return protojson.Marshal(b)
}

func (s *Sigstore) leafCert(c Cert, pub *ecdsa.PublicKey, now time.Time) (*x509.Certificate, error) {
	san, err := url.Parse(c.SAN)
	if err != nil {
		return nil, err
	}
	var exts []pkix.Extension
	for _, e := range []struct {
		oid   asn1.ObjectIdentifier
		value string
	}{
		{certificate.OIDIssuerV2, c.Issuer},
		{certificate.OIDSourceRepositoryIdentifier, c.RepositoryID},
		{certificate.OIDSourceRepositoryRef, c.Ref},
		{certificate.OIDSourceRepositoryDigest, c.Commit},
	} {
		if e.value == "" {
			continue
		}
		der, err := asn1.MarshalWithParams(e.value, "utf8")
		if err != nil {
			return nil, err
		}
		exts = append(exts, pkix.Extension{Id: e.oid, Value: der})
	}
	tmpl := &x509.Certificate{
		SerialNumber:    big.NewInt(now.UnixNano()),
		URIs:            []*url.URL{san},
		NotBefore:       now.Add(-time.Minute),
		NotAfter:        now.Add(10 * time.Minute),
		KeyUsage:        x509.KeyUsageDigitalSignature,
		ExtKeyUsage:     []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
		ExtraExtensions: exts,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, s.interCert, pub, s.interKey)
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(der)
}

func (s *Sigstore) rekorEntry(leaf *x509.Certificate, digest, sig []byte, integratedTime int64, inclusionProof bool) (*protorekor.TransparencyLogEntry, error) {
	ctx := context.Background()
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw})
	proposed, err := types.NewProposedEntry(ctx, hashedrekord.KIND, "0.0.1", types.ArtifactProperties{
		ArtifactHash:   hex.EncodeToString(digest),
		SignatureBytes: sig,
		PublicKeyBytes: [][]byte{certPEM},
		PKIFormat:      "x509",
	})
	if err != nil {
		return nil, err
	}
	impl, err := types.CreateVersionedEntry(proposed)
	if err != nil {
		return nil, err
	}
	body, err := types.CanonicalizeEntry(ctx, impl)
	if err != nil {
		return nil, err
	}
	logID, err := s.virtual.RekorLogID()
	if err != nil {
		return nil, err
	}
	logIDRaw, err := hex.DecodeString(logID)
	if err != nil {
		return nil, err
	}
	// GetInclusionProof builds a tree of one leaf, so the entry is at index 0.
	set, err := s.virtual.RekorSignPayload(tlog.RekorPayload{
		LogID:          logID,
		IntegratedTime: integratedTime,
		LogIndex:       0,
		Body:           base64.StdEncoding.EncodeToString(body),
	})
	if err != nil {
		return nil, err
	}
	tle := &protorekor.TransparencyLogEntry{
		LogIndex:          0,
		LogId:             &protocommon.LogId{KeyId: logIDRaw},
		KindVersion:       &protorekor.KindVersion{Kind: hashedrekord.KIND, Version: "0.0.1"},
		IntegratedTime:    integratedTime,
		InclusionPromise:  &protorekor.InclusionPromise{SignedEntryTimestamp: set},
		CanonicalizedBody: body,
	}
	if !inclusionProof {
		return tle, nil
	}
	proof, err := s.virtual.GetInclusionProof(body)
	if err != nil {
		return nil, err
	}
	rootHash, err := hex.DecodeString(*proof.RootHash)
	if err != nil {
		return nil, err
	}
	hashes := make([][]byte, len(proof.Hashes))
	for i, h := range proof.Hashes {
		if hashes[i], err = hex.DecodeString(h); err != nil {
			return nil, err
		}
	}
	tle.InclusionProof = &protorekor.InclusionProof{
		LogIndex:   0,
		RootHash:   rootHash,
		TreeSize:   *proof.TreeSize,
		Hashes:     hashes,
		Checkpoint: &protorekor.Checkpoint{Envelope: *proof.Checkpoint},
	}
	return tle, nil
}
