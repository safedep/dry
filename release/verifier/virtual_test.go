package verifier

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/safedep/dry/release/schema"
	"github.com/safedep/dry/release/sigtest"
)

const (
	olderCommit = "1111111111111111111111111111111111111111"
	newerCommit = "2222222222222222222222222222222222222222"
)

func newSigstore(t *testing.T) (*sigtest.Sigstore, *Verifier) {
	t.Helper()
	s, err := sigtest.New()
	require.NoError(t, err)
	return s, New(s.TrustedMaterial())
}

var publishCert = sigtest.Cert{
	SAN:          "https://github.com/safedep/packages/.github/workflows/publish.yml@refs/heads/main",
	Issuer:       GitHubActionsIssuer,
	RepositoryID: "1486700082",
	Ref:          "refs/heads/main",
	Commit:       "3333333333333333333333333333333333333333",
}

func freshManifest(t *testing.T, serial uint64, issuedAt time.Time) []byte {
	t.Helper()
	m := sampleManifest(serial)
	m.IssuedAt = issuedAt.UTC().Truncate(time.Second)
	m.ExpiresAt = m.IssuedAt.Add(14 * 24 * time.Hour)
	return marshal(t, m)
}

// The CLI trusts a manifest that publish.yml signed on main, from any commit of main, when its serial
// is above the stored one and it has not expired.
func TestVerifyManifestAcceptsTheSignatureOfPublishOnMain(t *testing.T) {
	s, v := newSigstore(t)
	data := freshManifest(t, 413, time.Now())
	bundleJSON, err := s.Sign(data, publishCert, true)
	require.NoError(t, err)

	m, err := v.VerifyManifest(data, bundleJSON, ManifestPolicy{
		Channel: "stable",
		Now:     time.Now(),
		Stored:  &Stored{Serial: 412, Digest: "x"},
	})
	require.NoError(t, err)
	assert.Equal(t, uint64(413), m.Serial)
}

// A client that sets no time checks the expiry against the current time. The zero time is before
// every expiry, so a zero time that reached the check would accept an expired manifest.
func TestVerifyManifestChecksTheExpiryAtTheCurrentTimeWhenTheTimeIsZero(t *testing.T) {
	s, v := newSigstore(t)
	sign := func(issuedAt time.Time) ([]byte, []byte) {
		data := freshManifest(t, 413, issuedAt)
		bundleJSON, err := s.Sign(data, publishCert, true)
		require.NoError(t, err)
		return data, bundleJSON
	}
	expired, expiredBundle := sign(time.Now().Add(-30 * 24 * time.Hour))
	fresh, freshBundle := sign(time.Now())

	_, err := v.VerifyManifest(expired, expiredBundle, ManifestPolicy{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "manifest expired at")

	m, err := v.VerifyManifest(fresh, freshBundle, ManifestPolicy{})
	require.NoError(t, err)
	assert.Equal(t, uint64(413), m.Serial)

	m, err = v.VerifyManifest(expired, expiredBundle, ManifestPolicy{AllowExpired: true})
	require.NoError(t, err, "the resign job reads an expired manifest")
	assert.Equal(t, uint64(413), m.Serial)
}

// A client that sets no channel reads stable. It must still refuse the manifest of edge: an empty
// channel that matched every manifest would let an edge manifest replace the stable one.
func TestVerifyManifestReadsStableWhenTheChannelIsEmpty(t *testing.T) {
	s, v := newSigstore(t)
	sign := func(channel string) ([]byte, []byte) {
		m := sampleManifest(413)
		m.Channel = channel
		m.IssuedAt = time.Now().UTC().Truncate(time.Second)
		m.ExpiresAt = m.IssuedAt.Add(14 * 24 * time.Hour)
		data := marshal(t, m)
		bundleJSON, err := s.Sign(data, publishCert, true)
		require.NoError(t, err)
		return data, bundleJSON
	}

	stable, stableBundle := sign(schema.ChannelStable)
	m, err := v.VerifyManifest(stable, stableBundle, ManifestPolicy{Now: time.Now()})
	require.NoError(t, err)
	assert.Equal(t, schema.ChannelStable, m.Channel)

	edge, edgeBundle := sign(schema.ChannelEdge)
	_, err = v.VerifyManifest(edge, edgeBundle, ManifestPolicy{Now: time.Now()})
	assert.EqualError(t, err, "manifest channel is edge, want stable")

	m, err = v.VerifyManifest(edge, edgeBundle, ManifestPolicy{Channel: schema.ChannelEdge, Now: time.Now()})
	require.NoError(t, err)
	assert.Equal(t, schema.ChannelEdge, m.Channel)
}

// VerifyManifest fixes the order of the checks: the signature and its Rekor inclusion proof come
// before any field of the manifest is trusted, then the serial, then the expiry. A reader that checked
// the serial first would act on bytes that nobody signed.
func TestVerifyManifestRunsTheChecksInOrder(t *testing.T) {
	s, v := newSigstore(t)
	now := time.Now()
	expiredAndOld := freshManifest(t, 400, now.Add(-30*24*time.Hour))
	stored := &Stored{Serial: 412, Digest: "x"}

	otherBranch := publishCert
	otherBranch.SAN = "https://github.com/safedep/packages/.github/workflows/publish.yml@refs/heads/dev"
	otherBranch.Ref = "refs/heads/dev"

	sign := func(c sigtest.Cert, proof bool) []byte {
		b, err := s.Sign(expiredAndOld, c, proof)
		require.NoError(t, err)
		return b
	}
	tests := []struct {
		name    string
		bundle  []byte
		policy  ManifestPolicy
		wantErr string
	}{
		{
			name:    "a signature from another branch fails before the serial and the expiry",
			bundle:  sign(otherBranch, true),
			policy:  ManifestPolicy{Channel: "stable", Now: now, Stored: stored},
			wantErr: "manifest signature",
		},
		{
			name:    "a signature with no inclusion proof fails before the serial and the expiry",
			bundle:  sign(publishCert, false),
			policy:  ManifestPolicy{Channel: "stable", Now: now, Stored: stored},
			wantErr: "inclusion proof",
		},
		{
			name:    "a signed manifest below the stored serial fails before the expiry",
			bundle:  sign(publishCert, true),
			policy:  ManifestPolicy{Channel: "stable", Now: now, Stored: stored},
			wantErr: "below the stored serial",
		},
		{
			name:    "a signed manifest above the stored serial fails on the expiry",
			bundle:  sign(publishCert, true),
			policy:  ManifestPolicy{Channel: "stable", Now: now, Stored: &Stored{Serial: 1, Digest: "x"}},
			wantErr: "expired",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := v.VerifyManifest(expiredAndOld, tt.bundle, tt.policy)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

// vet signs from the branch v2, so every vet release has the same certificate ref. Without the commit
// check, the checksums.txt and the bundle of an older vet release, copied under a newer tag, would pass
// as the newer version. The commit of the tag is the only field that tells them apart.
func TestVerifyArtifactRefusesTheOlderBundleOfABranchUnderANewerTag(t *testing.T) {
	s, v := newSigstore(t)
	pin := Pin{
		Repository: "safedep/vet", RepositoryID: "583528771",
		Workflow: ".github/workflows/release-edge.yml", RefKind: RefBranch, Branch: "v2",
	}
	const base = "https://pkg.safedep.io/vet/2.0.0-alpha.2/"
	archive := []byte("vet of the older release")
	checksums := fmt.Appendf(nil, "%s  vet_Linux_x86_64.tar.gz\n", SHA256Hex(archive))
	bundleJSON, err := s.Sign(checksums, sigtest.Cert{
		SAN:          "https://github.com/safedep/vet/.github/workflows/release-edge.yml@refs/heads/v2",
		Issuer:       GitHubActionsIssuer,
		RepositoryID: "583528771",
		Ref:          "refs/heads/v2",
		Commit:       olderCommit,
	}, true)
	require.NoError(t, err)
	files := mapFetcher{
		base + "checksums.txt":               checksums,
		base + "checksums.txt.sigstore.json": bundleJSON,
		base + "vet_Linux_x86_64.tar.gz":     archive,
	}
	manifestAt := func(commit string) schema.Manifest {
		m := sampleManifest(1)
		m.Tools = map[string]schema.ManifestTool{"vet": withCurrentEntry("vet", schema.ManifestTool{
			Version: "2.0.0-alpha.2", MinVersion: "2.0.0-alpha.1",
			Artifacts: map[string]schema.ManifestArtifact{"linux/amd64": {
				URL: base + "vet_Linux_x86_64.tar.gz", SHA256: SHA256Hex(archive),
				Files:     map[string]string{"vet": SHA256Hex(archive)},
				Checksums: base + "checksums.txt", Bundle: base + "checksums.txt.sigstore.json",
				SourceRepositoryID: "583528771", SourceWorkflow: ".github/workflows/release-edge.yml",
				SourceRef: "refs/heads/v2", SourceCommit: commit,
			}},
		})}
		return m
	}

	_, err = v.VerifyArtifact(context.Background(), manifestAt(newerCommit), "vet", "2.0.0-alpha.2", "linux/amd64", pin, files)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "SourceRepositoryDigest")

	got, err := v.VerifyArtifact(context.Background(), manifestAt(olderCommit), "vet", "2.0.0-alpha.2", "linux/amd64", pin, files)
	require.NoError(t, err)
	assert.Equal(t, archive, got)
}
