package verifier

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fixture is the keyless bundle that goreleaser's own release workflow made for checksums.txt of
// goreleaser v2.20.5, with cosign sign-blob --bundle on GitHub Actions. It has the shape that the
// release workflows of the CLI, pmg and vet make. trusted_root.json is the public-good trusted root
// that TUF served when the fixture was added.
const fixtureDir = "testdata/goreleaser-v2.20.5"

// goreleaserCommit is the commit of the tag v2.20.5, which the fixture certificate names.
const goreleaserCommit = "1ec3e871b52d9b0783d55e07d05f456a6b461755"

var goreleaserPin = Pin{
	Repository:   "goreleaser/goreleaser",
	RepositoryID: "77071454",
	Workflow:     ".github/workflows/release.yml",
	RefKind:      RefTag,
	TagPrefix:    "v",
}

func testVerifier(t *testing.T) *Verifier {
	t.Helper()
	tr, err := LoadTrustedRoot("testdata/trusted_root.json")
	require.NoError(t, err)
	return New(tr)
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixtureDir, name))
	require.NoError(t, err)
	return data
}

// The bundle of a real release passes against its pin, and checksums.txt then gives each digest.
func TestVerifyChecksumsAcceptsTheBundleOfARealRelease(t *testing.T) {
	v := testVerifier(t)
	id, err := goreleaserPin.Identity("refs/tags/v2.20.5", goreleaserCommit)
	require.NoError(t, err)

	digests, err := v.VerifyChecksums(readFixture(t, "checksums.txt"), readFixture(t, "checksums.txt.sigstore.json"), id)
	require.NoError(t, err)
	assert.Equal(t, "05aadcd6ed708af7afd450db10ac21da5e7fbbd74d597adb685fd79077945691", digests["goreleaser_Linux_x86_64.tar.gz.sbom.json"])
	assert.Len(t, digests, 53)
}

// Each wrong pin field, a changed checksums.txt, and a bundle with no Rekor inclusion proof fail. A
// release that passes only some fields must not install.
func TestVerifyChecksumsRefusesEachMismatch(t *testing.T) {
	v := testVerifier(t)
	checksums := readFixture(t, "checksums.txt")
	bundleJSON := readFixture(t, "checksums.txt.sigstore.json")

	withPin := func(mutate func(*Pin)) Pin {
		p := goreleaserPin
		mutate(&p)
		return p
	}
	tests := []struct {
		name      string
		pin       Pin
		ref       string
		commit    string
		checksums []byte
		bundle    []byte
		wantErr   string
	}{
		{
			name:    "wrong repository id",
			pin:     withPin(func(p *Pin) { p.RepositoryID = "1" }),
			ref:     "refs/tags/v2.20.5",
			wantErr: "SourceRepositoryIdentifier",
		},
		{
			name:    "wrong workflow",
			pin:     withPin(func(p *Pin) { p.Workflow = ".github/workflows/nightly.yml" }),
			ref:     "refs/tags/v2.20.5",
			wantErr: "SAN",
		},
		{
			name:    "wrong repository name",
			pin:     withPin(func(p *Pin) { p.Repository = "safedep/goreleaser" }),
			ref:     "refs/tags/v2.20.5",
			wantErr: "SAN",
		},
		{
			name:    "wrong ref kind",
			pin:     withPin(func(p *Pin) { p.RefKind = RefBranch; p.Branch = "main" }),
			ref:     "refs/heads/main",
			wantErr: "SAN",
		},
		{
			name:    "another commit",
			pin:     goreleaserPin,
			ref:     "refs/tags/v2.20.5",
			commit:  "2bbc9d622193ca5eb0481534346dd22ddc72bb0e",
			wantErr: "SourceRepositoryDigest",
		},
		{
			name:    "another tag",
			pin:     goreleaserPin,
			ref:     "refs/tags/v2.20.4",
			wantErr: "SAN",
		},
		{
			name:      "changed checksums.txt",
			pin:       goreleaserPin,
			ref:       "refs/tags/v2.20.5",
			checksums: append(append([]byte(nil), checksums...), []byte("0000000000000000000000000000000000000000000000000000000000000000  evil.tar.gz\n")...),
			wantErr:   "verify bundle",
		},
		{
			name:    "no inclusion proof",
			pin:     goreleaserPin,
			ref:     "refs/tags/v2.20.5",
			bundle:  withoutInclusionProof(t, bundleJSON),
			wantErr: "inclusion proof",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			commit := goreleaserCommit
			if tt.commit != "" {
				commit = tt.commit
			}
			id, err := tt.pin.Identity(tt.ref, commit)
			require.NoError(t, err)
			c, b := checksums, bundleJSON
			if tt.checksums != nil {
				c = tt.checksums
			}
			if tt.bundle != nil {
				b = tt.bundle
			}
			_, err = v.VerifyChecksums(c, b, id)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func withoutInclusionProof(t *testing.T, bundleJSON []byte) []byte {
	t.Helper()
	var b map[string]any
	require.NoError(t, json.Unmarshal(bundleJSON, &b))
	vm, ok := b["verificationMaterial"].(map[string]any)
	require.True(t, ok)
	entries, ok := vm["tlogEntries"].([]any)
	require.True(t, ok)
	for _, e := range entries {
		entry, ok := e.(map[string]any)
		require.True(t, ok)
		delete(entry, "inclusionProof")
	}
	b["mediaType"] = "application/vnd.dev.sigstore.bundle+json;version=0.1"
	out, err := json.Marshal(b)
	require.NoError(t, err)
	return out
}

func TestParseChecksums(t *testing.T) {
	const d = "05aadcd6ed708af7afd450db10ac21da5e7fbbd74d597adb685fd79077945691"
	tests := []struct {
		name  string
		input string
		want  map[string]string
		err   bool
	}{
		{name: "goreleaser format", input: d + "  pmg_Linux_x86_64.tar.gz\n", want: map[string]string{"pmg_Linux_x86_64.tar.gz": d}},
		{name: "one space", input: d + " pmg.tar.gz\n", err: true},
		{name: "a path", input: d + "  dist/pmg.tar.gz\n", err: true},
		{name: "upper case hex", input: "05AADCD6ED708AF7AFD450DB10AC21DA5E7FBBD74D597ADB685FD79077945691  pmg.tar.gz\n", err: true},
		{name: "short digest", input: "05aa  pmg.tar.gz\n", err: true},
		{name: "a name twice", input: d + "  pmg.tar.gz\n" + d + "  pmg.tar.gz\n", err: true},
		{name: "empty", input: "\n", err: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseChecksums([]byte(tt.input))
			if tt.err {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// An empty cache folder would make TUF write its cache into the working directory of the caller. The
// call refuses it before any network call.
func TestFetchTrustedRootWithCacheDirRefusesAnEmptyFolder(t *testing.T) {
	tr, err := FetchTrustedRootWithCacheDir("")
	assert.Nil(t, tr)
	assert.EqualError(t, err, "fetch the Sigstore trusted root: the TUF cache folder is empty")

	tr, err = FetchTrustedRootContext(context.Background(), "", nil)
	assert.Nil(t, tr)
	assert.EqualError(t, err, "fetch the Sigstore trusted root: the TUF cache folder is empty")
}
