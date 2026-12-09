package verifier

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/safedep/dry/supplychain/schema"
)

var issued = time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)

func sampleManifest(serial uint64) schema.Manifest {
	m := schema.Manifest{
		Schema:    1,
		Channel:   "stable",
		Serial:    serial,
		Suite:     "26.11.412",
		IssuedAt:  issued,
		ExpiresAt: issued.Add(14 * 24 * time.Hour),
		UseCases:  map[string]string{"packages": "pmg"},
		Revoked:   map[string][]string{"pmg": {"2.2.0"}},
		Tools: map[string]schema.ManifestTool{
			"pmg": {
				Version:    "2.4.0",
				MinVersion: "2.3.3",
				Artifacts: map[string]schema.ManifestArtifact{
					"linux/amd64": {
						URL:                "https://pkg.safedep.io/pmg/2.4.0/pmg_Linux_x86_64.tar.gz",
						SHA256:             "05aadcd6ed708af7afd450db10ac21da5e7fbbd74d597adb685fd79077945691",
						Files:              map[string]string{"pmg": "05aadcd6ed708af7afd450db10ac21da5e7fbbd74d597adb685fd79077945691"},
						Checksums:          "https://pkg.safedep.io/pmg/2.4.0/checksums.txt",
						Bundle:             "https://pkg.safedep.io/pmg/2.4.0/checksums.txt.sigstore.json",
						SourceRepositoryID: "951643407",
						SourceWorkflow:     ".github/workflows/goreleaser.yml",
						SourceRef:          "refs/tags/v2.4.0",
						SourceCommit:       "2bbc9d622193ca5eb0481534346dd22ddc72bb0e",
					},
				},
			},
		},
	}
	m.Tools["pmg"] = withCurrentEntry("pmg", m.Tools["pmg"], schema.AllowedVersion{
		Version: "2.3.3", Record: "https://pkg.safedep.io/pmg/2.3.3/release.json", RecordSHA256: strings.Repeat("e", 64),
	})
	return m
}

// withCurrentEntry sets the allowed list of a tool: the current version with the digest of its release
// record, then the older entries.
func withCurrentEntry(name string, tool schema.ManifestTool, older ...schema.AllowedVersion) schema.ManifestTool {
	record, err := tool.Record(name).Marshal()
	if err != nil {
		panic(err)
	}
	tool.Allowed = append([]schema.AllowedVersion{{
		Version:      tool.Version,
		Record:       "https://pkg.safedep.io/" + name + "/" + tool.Version + "/release.json",
		RecordSHA256: SHA256Hex(record),
	}}, older...)
	return tool
}

func marshal(t *testing.T, m schema.Manifest) []byte {
	t.Helper()
	data, err := m.Marshal()
	require.NoError(t, err)
	return data
}

// Steps 3 and 4 of the verification order: a replayed manifest with a lower serial, a second manifest
// with the stored serial and other content, and an expired manifest all fail. Without them an attacker
// who controls the bucket could serve an old revoked list for ever.
func TestCheckManifestRefusesAReplayAndAnExpiredManifest(t *testing.T) {
	current := marshal(t, sampleManifest(412))
	otherContent := sampleManifest(412)
	otherContent.Revoked = map[string][]string{}
	other := marshal(t, otherContent)

	tests := []struct {
		name    string
		data    []byte
		policy  ManifestPolicy
		wantErr string
	}{
		{
			name:   "fresh and above the stored serial",
			data:   current,
			policy: ManifestPolicy{Channel: "stable", Now: issued.Add(time.Hour), Stored: &Stored{Serial: 411, Digest: "x"}},
		},
		{
			name:   "the stored manifest again",
			data:   current,
			policy: ManifestPolicy{Channel: "stable", Now: issued.Add(time.Hour), Stored: &Stored{Serial: 412, Digest: SHA256Hex(current)}},
		},
		{
			name:    "a lower serial",
			data:    current,
			policy:  ManifestPolicy{Channel: "stable", Now: issued.Add(time.Hour), Stored: &Stored{Serial: 413, Digest: "x"}},
			wantErr: "below the stored serial",
		},
		{
			name:    "the stored serial with other content",
			data:    other,
			policy:  ManifestPolicy{Channel: "stable", Now: issued.Add(time.Hour), Stored: &Stored{Serial: 412, Digest: SHA256Hex(current)}},
			wantErr: "different digest",
		},
		{
			name:    "expired",
			data:    current,
			policy:  ManifestPolicy{Channel: "stable", Now: issued.Add(14 * 24 * time.Hour)},
			wantErr: "expired",
		},
		{
			name:   "expired, for the resign job",
			data:   current,
			policy: ManifestPolicy{Channel: "stable", Now: issued.Add(30 * 24 * time.Hour), AllowExpired: true},
		},
		{
			name:    "another channel",
			data:    current,
			policy:  ManifestPolicy{Channel: "edge", Now: issued},
			wantErr: "channel",
		},
		{
			name:    "a field that the schema does not name",
			data:    []byte(`{"schema":1,"extra":true}`),
			policy:  ManifestPolicy{Channel: "stable", Now: issued},
			wantErr: "manifest.schema.json",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := checkManifest(tt.data, tt.policy)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, uint64(412), m.Serial)
		})
	}
}

// Step 1: a bundle from any identity other than publish.yml of safedep/packages on main fails, even
// when the bundle is a valid Sigstore signature of the bytes.
func TestVerifyManifestRefusesASignatureFromAnotherIdentity(t *testing.T) {
	v := testVerifier(t)
	_, err := v.VerifyManifest(readFixture(t, "checksums.txt"), readFixture(t, "checksums.txt.sigstore.json"), ManifestPolicy{Channel: "stable", Now: issued})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "manifest signature")
	assert.Contains(t, err.Error(), "https://github.com/safedep/packages/.github/workflows/publish.yml@refs/heads/main")
}

type mapFetcher map[string][]byte

func (f mapFetcher) Fetch(_ context.Context, url string) ([]byte, error) {
	data, ok := f[url]
	if !ok {
		return nil, errors.New("not found: " + url)
	}
	return data, nil
}

// Step 5 for one artifact: the manifest entry names the pin, the artifact's own bundle passes, and the
// archive bytes have the digest that both checksums.txt and the manifest give.
func TestVerifyArtifactChecksTheOwnBundleAndTheDigest(t *testing.T) {
	v := testVerifier(t)
	const (
		name = "goreleaser_Linux_x86_64.tar.gz.sbom.json"
		base = "https://pkg.safedep.io/goreleaser/2.20.5/"
	)
	artifact := readFixture(t, name)
	manifestFor := func(mutate func(*schema.ManifestArtifact, *schema.ManifestTool)) schema.Manifest {
		a := schema.ManifestArtifact{
			URL:                base + name,
			SHA256:             SHA256Hex(artifact),
			Files:              map[string]string{"goreleaser": SHA256Hex(artifact)},
			Checksums:          base + "checksums.txt",
			Bundle:             base + "checksums.txt.sigstore.json",
			SourceRepositoryID: "77071454",
			SourceWorkflow:     ".github/workflows/release.yml",
			SourceRef:          "refs/tags/v2.20.5",
			SourceCommit:       goreleaserCommit,
		}
		tool := schema.ManifestTool{Version: "2.20.5", MinVersion: "2.20.5"}
		mutate(&a, &tool)
		tool.Artifacts = map[string]schema.ManifestArtifact{"linux/amd64": a}
		m := sampleManifest(1)
		m.Tools = map[string]schema.ManifestTool{"goreleaser": withCurrentEntry("goreleaser", tool)}
		return m
	}
	files := mapFetcher{
		base + "checksums.txt":               readFixture(t, "checksums.txt"),
		base + "checksums.txt.sigstore.json": readFixture(t, "checksums.txt.sigstore.json"),
		base + name:                          artifact,
	}
	tampered := mapFetcher{}
	for k, val := range files {
		tampered[k] = val
	}
	tampered[base+name] = []byte("not the release bytes")

	tests := []struct {
		name    string
		mutate  func(*schema.ManifestArtifact, *schema.ManifestTool)
		fetch   mapFetcher
		wantErr string
	}{
		{name: "the release bytes", mutate: func(*schema.ManifestArtifact, *schema.ManifestTool) {}, fetch: files},
		{
			name:    "bytes that differ from the digest",
			mutate:  func(*schema.ManifestArtifact, *schema.ManifestTool) {},
			fetch:   tampered,
			wantErr: "digest",
		},
		{
			name: "a manifest digest that checksums.txt does not give",
			mutate: func(a *schema.ManifestArtifact, _ *schema.ManifestTool) {
				a.SHA256 = SHA256Hex([]byte("not the release bytes"))
			},
			fetch:   tampered,
			wantErr: "checksums.txt gives",
		},
		{
			name:    "an entry with another repository id",
			mutate:  func(a *schema.ManifestArtifact, _ *schema.ManifestTool) { a.SourceRepositoryID = "1" },
			fetch:   files,
			wantErr: "source_repository_id",
		},
		{
			name:    "an entry with another workflow",
			mutate:  func(a *schema.ManifestArtifact, _ *schema.ManifestTool) { a.SourceWorkflow = ".github/workflows/x.yml" },
			fetch:   files,
			wantErr: "source_workflow",
		},
		{
			name: "an entry with another commit",
			mutate: func(a *schema.ManifestArtifact, _ *schema.ManifestTool) {
				a.SourceCommit = "2bbc9d622193ca5eb0481534346dd22ddc72bb0e"
			},
			fetch:   files,
			wantErr: "SourceRepositoryDigest",
		},
		{
			name:    "the archive of one release under the version of another",
			mutate:  func(_ *schema.ManifestArtifact, tool *schema.ManifestTool) { tool.Version = "2.21.0" },
			fetch:   files,
			wantErr: "source_ref",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := manifestFor(tt.mutate)
			got, err := v.VerifyArtifact(context.Background(), m, "goreleaser", m.Tools["goreleaser"].Version, "linux/amd64", goreleaserPin, tt.fetch)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, artifact, got)
		})
	}
}

// A CI job pins an older version. The manifest holds the artifacts of the
// current version only, so the older version comes from its release record. The digest in allowed
// binds the record to the signed manifest: a changed record, a version outside allowed, a revoked
// version and a record of another version all fail.
func TestVerifyArtifactInstallsAnOlderAllowedVersionFromItsReleaseRecord(t *testing.T) {
	v := testVerifier(t)
	const (
		name   = "goreleaser_Linux_x86_64.tar.gz.sbom.json"
		base   = "https://pkg.safedep.io/goreleaser/2.20.5/"
		record = base + "release.json"
	)
	artifact := readFixture(t, name)
	older := schema.ReleaseRecord{Schema: 1, Tool: "goreleaser", Version: "2.20.5", Artifacts: map[string]schema.ManifestArtifact{
		"linux/amd64": {
			URL:                base + name,
			SHA256:             SHA256Hex(artifact),
			Files:              map[string]string{"goreleaser": SHA256Hex(artifact)},
			Checksums:          base + "checksums.txt",
			Bundle:             base + "checksums.txt.sigstore.json",
			SourceRepositoryID: "77071454",
			SourceWorkflow:     ".github/workflows/release.yml",
			SourceRef:          "refs/tags/v2.20.5",
			SourceCommit:       goreleaserCommit,
		},
	}}
	recordBytes := func(r schema.ReleaseRecord) []byte {
		data, err := r.Marshal()
		require.NoError(t, err)
		return data
	}
	current := schema.ManifestTool{Version: "2.21.0", MinVersion: "2.20.0", Artifacts: map[string]schema.ManifestArtifact{
		"linux/amd64": older.Artifacts["linux/amd64"],
	}}
	manifestWith := func(entryBytes []byte, revoked ...string) schema.Manifest {
		m := sampleManifest(1)
		m.Revoked = map[string][]string{"goreleaser": revoked}
		m.Tools = map[string]schema.ManifestTool{"goreleaser": withCurrentEntry("goreleaser", current, schema.AllowedVersion{
			Version: "2.20.5", Record: record, RecordSHA256: SHA256Hex(entryBytes),
		})}
		return m
	}
	fetcher := func(recordBody []byte) mapFetcher {
		return mapFetcher{
			record:                               recordBody,
			base + "checksums.txt":               readFixture(t, "checksums.txt"),
			base + "checksums.txt.sigstore.json": readFixture(t, "checksums.txt.sigstore.json"),
			base + name:                          artifact,
		}
	}
	good := recordBytes(older)

	got, err := v.VerifyArtifact(context.Background(), manifestWith(good), "goreleaser", "2.20.5", "linux/amd64", goreleaserPin, fetcher(good))
	require.NoError(t, err)
	assert.Equal(t, artifact, got)

	changed := older
	changed.Artifacts = map[string]schema.ManifestArtifact{"linux/amd64": older.Artifacts["linux/amd64"]}
	a := changed.Artifacts["linux/amd64"]
	a.SourceCommit = strings.Repeat("0", 40)
	changed.Artifacts["linux/amd64"] = a
	otherVersion := older
	otherVersion.Version = "2.21.0"
	wrongCurrent := manifestWith(good)
	wrongTool := wrongCurrent.Tools["goreleaser"]
	wrongTool.Allowed = slices.Clone(wrongTool.Allowed)
	wrongTool.Allowed[0].RecordSHA256 = strings.Repeat("0", 64)
	wrongCurrent.Tools["goreleaser"] = wrongTool

	tests := []struct {
		name     string
		manifest schema.Manifest
		version  string
		record   []byte
		wantErr  string
	}{
		{name: "a record with other bytes", manifest: manifestWith(good), version: "2.20.5", record: recordBytes(changed), wantErr: "the release record has digest"},
		{name: "a version outside allowed", manifest: manifestWith(good), version: "2.19.0", record: good, wantErr: "not in the allowed list"},
		{name: "a revoked version", manifest: manifestWith(good, "2.20.5"), version: "2.20.5", record: good, wantErr: "revokes"},
		{name: "a current version with another record digest", manifest: wrongCurrent, version: "2.21.0", record: good, wantErr: "the release record has digest"},
		{
			name:     "a record of another version",
			manifest: manifestWith(recordBytes(otherVersion)),
			version:  "2.20.5",
			record:   recordBytes(otherVersion),
			wantErr:  "names goreleaser 2.21.0",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := v.VerifyArtifact(context.Background(), tt.manifest, "goreleaser", tt.version, "linux/amd64", goreleaserPin, fetcher(tt.record))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

// A release replaces only manifest.json. A reader gets its bundle from the history key of the serial
// that it read, so a run that stops during a release never leaves a manifest with the bundle of
// another serial.
func TestBundleURLNamesTheHistoryBundleOfTheSerial(t *testing.T) {
	got, err := BundleURL("https://pkg.safedep.io/manifest/stable/manifest.json", marshal(t, sampleManifest(42)))
	require.NoError(t, err)
	assert.Equal(t, "https://pkg.safedep.io/manifest/stable/history/42.json.sigstore.json", got)

	tests := []struct {
		name     string
		url      string
		manifest string
	}{
		{name: "no serial", url: "https://pkg.safedep.io/manifest/stable/manifest.json", manifest: `{"channel": "stable"}`},
		{name: "serial 0", url: "https://pkg.safedep.io/manifest/stable/manifest.json", manifest: `{"serial": 0}`},
		{name: "a serial that is not a number", url: "https://pkg.safedep.io/manifest/stable/manifest.json", manifest: `{"serial": "../7"}`},
		{name: "a URL that is not https", url: "http://pkg.safedep.io/manifest/stable/manifest.json", manifest: `{"serial": 7}`},
		{name: "a URL of another file", url: "https://pkg.safedep.io/manifest/stable/other.json", manifest: `{"serial": 7}`},
		{name: "a URL with a query", url: "https://pkg.safedep.io/manifest/stable/manifest.json?v=1", manifest: `{"serial": 7}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := BundleURL(tt.url, []byte(tt.manifest))
			assert.Error(t, err)
		})
	}
}
