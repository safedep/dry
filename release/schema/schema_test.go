package schema

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const validProducts = `schema: 1
channel: stable
base_url: https://pkg.safedep.io
use_cases: { packages: pmg }
revoked: { pmg: ["0.36.0"] }
tools:
  pmg:
    repository: safedep/pmg
    repository_id: "951643407"
    workflow: .github/workflows/goreleaser.yml
    ref: refs/tags/v*
    release_channel: stable
    min_version: 0.37.0
    archives:
      linux/amd64: pmg_Linux_x86_64.tar.gz
`

// products.yaml is the trust input that only a person changes. A typo must fail the load, not drop a
// pin or a revoked version in silence.
func TestParseProductsRefusesAnInvalidDocument(t *testing.T) {
	tests := []struct {
		name    string
		edit    func(string) string
		wantErr string
	}{
		{name: "valid", edit: func(s string) string { return s }},
		{
			name: "an unknown field",
			edit: func(s string) string {
				return strings.Replace(s, "    min_version:", "    minversion: 1.0.0\n    min_version:", 1)
			},
			wantErr: "minversion",
		},
		{
			name:    "a repository id that YAML reads as a number",
			edit:    func(s string) string { return strings.Replace(s, `"951643407"`, "951643407", 1) },
			wantErr: "repository_id",
		},
		{
			name:    "a ref with a pattern in the middle",
			edit:    func(s string) string { return strings.Replace(s, "refs/tags/v*", "refs/tags/*-rc", 1) },
			wantErr: "ref",
		},
		{
			name:    "a use case that names no tool",
			edit:    func(s string) string { return strings.Replace(s, "packages: pmg", "packages: gryph", 1) },
			wantErr: "use case packages",
		},
		{
			name:    "a revoked list of an unknown tool",
			edit:    func(s string) string { return strings.Replace(s, "revoked: { pmg:", "revoked: { vet:", 1) },
			wantErr: "revoked names vet",
		},
		{
			name:    "a min_version with a leading zero",
			edit:    func(s string) string { return strings.Replace(s, "min_version: 0.37.0", "min_version: 01.37.0", 1) },
			wantErr: "min_version",
		},
		{
			name: "a pre-release number with a leading zero, which the pattern allows and semver refuses",
			edit: func(s string) string {
				return strings.Replace(s, "min_version: 0.37.0", "min_version: 0.37.0-alpha.01", 1)
			},
			wantErr: "is not a semantic version",
		},
		{
			name: "a staged tool that serves a use case",
			edit: func(s string) string {
				return strings.Replace(s, "    min_version:", "    status: staged\n    min_version:", 1)
			},
			wantErr: "use case packages names pmg, which is staged",
		},
		{
			name: "an unknown status",
			edit: func(s string) string {
				return strings.Replace(s, "    min_version:", "    status: paused\n    min_version:", 1)
			},
			wantErr: "status",
		},
		{
			name:    "an unknown platform",
			edit:    func(s string) string { return strings.Replace(s, "linux/amd64:", "freebsd/amd64:", 1) },
			wantErr: "freebsd/amd64",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := ParseProducts([]byte(tt.edit(validProducts)))
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "951643407", p.Tools["pmg"].RepositoryID)
			assert.True(t, p.IsRevoked("pmg", "0.36.0"))
		})
	}
}

// The lock in the repository must load, and a lock that pkgtool writes must read back the same.
func TestLockWritesAndReadsBackTheSameEntries(t *testing.T) {
	l := Lock{Schema: 1, Tools: map[string]LockTool{
		"vet": {
			Version:         "2.0.0-alpha.20261207081844",
			Commit:          strings.Repeat("c", 40),
			ChecksumsSHA256: strings.Repeat("1", 64),
			BundleSHA256:    strings.Repeat("4", 64),
			Artifacts: map[string]LockArtifact{
				"darwin/all": {Name: "vet_Darwin_all.tar.gz", SHA256: strings.Repeat("2", 64), Files: map[string]string{"vet": strings.Repeat("3", 64)}},
			},
		},
	}}
	path := t.TempDir() + "/release.lock"
	require.NoError(t, WriteLock(path, l))
	got, err := LoadLock(path)
	require.NoError(t, err)
	assert.Equal(t, l, got)

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(raw), "# "), "the lock starts with its header")
}

func TestWriteLockRefusesAnInvalidLock(t *testing.T) {
	l := Lock{Schema: 1, Tools: map[string]LockTool{
		"vet": {Version: "2.0.0", ChecksumsSHA256: "not hex", Artifacts: map[string]LockArtifact{}},
	}}
	err := WriteLock(t.TempDir()+"/release.lock", l)
	assert.Error(t, err)
}

func manifestSeed() Manifest {
	at := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	sha := strings.Repeat("a", 64)
	return Manifest{
		Schema: 1, Channel: "stable", Serial: 412, Suite: "26.11.412",
		IssuedAt: at, ExpiresAt: at.Add(14 * 24 * time.Hour),
		UseCases: map[string]string{"packages": "pmg"},
		Revoked:  map[string][]string{},
		Tools: map[string]ManifestTool{"pmg": {
			Version: "2.4.0", MinVersion: "2.3.3",
			Allowed: []AllowedVersion{
				{Version: "2.4.0", Record: "https://pkg.safedep.io/pmg/2.4.0/release.json", RecordSHA256: sha},
				{Version: "2.3.3", Record: "https://pkg.safedep.io/pmg/2.3.3/release.json", RecordSHA256: sha},
			},
			Artifacts: map[string]ManifestArtifact{"darwin/all": {
				URL: "https://pkg.safedep.io/pmg/2.4.0/pmg_Darwin_all.tar.gz", SHA256: sha,
				Files:              map[string]string{"pmg": sha},
				Checksums:          "https://pkg.safedep.io/pmg/2.4.0/checksums.txt",
				Bundle:             "https://pkg.safedep.io/pmg/2.4.0/checksums.txt.sigstore.json",
				SourceRepositoryID: "951643407", SourceWorkflow: ".github/workflows/goreleaser.yml", SourceRef: "refs/tags/v2.4.0",
				SourceCommit: strings.Repeat("c", 40),
			}},
		}},
	}
}

// The CLI parses the manifest from the network before it trusts any field, so the parser reads hostile
// bytes. A manifest that parses must survive a write and a read unchanged: the resign check compares
// parsed values, and a field that a round trip drops would let a change through.
func FuzzParseManifest(f *testing.F) {
	valid, err := manifestSeed().Marshal()
	require.NoError(f, err)
	f.Add(valid)
	f.Add(append(append([]byte(nil), valid...), []byte(`{}`)...))
	f.Add([]byte(strings.Replace(string(valid), `"schema": 1`, `"schema": 1, "extra": 1`, 1)))
	f.Add([]byte(strings.Replace(string(valid), `"serial": 412`, `"serial": -1`, 1)))
	f.Add([]byte(strings.Replace(string(valid), `"serial": 412`, `"serial": 1e3`, 1)))
	f.Add([]byte(strings.Replace(string(valid), `2026-11-17T10:00:00Z`, `2026-11-01T10:00:00Z`, 1)))
	f.Add([]byte(strings.Replace(string(valid), `"version": "2.3.3",`, `"version": "2.4.0",`, 1)))
	f.Add([]byte(strings.Replace(string(valid), `"version": "2.4.0",
          "record"`, `"version": "2.4.1",
          "record"`, 1)))
	// The schema check keeps the last "tools", but encoding/json merges both into one map. The tool
	// ghost then skips the schema, and the write and read fail.
	f.Add([]byte(strings.Replace(string(valid), `"tools": {`,
		`"tools": {"ghost": {"version": "1.0.0", "min_version": "1.0.0", "allowed": [{"version": "1.0.0"}]}}, "tools": {`, 1)))
	f.Add([]byte(`{"schema":1}`))
	f.Add([]byte(`[]`))
	f.Add([]byte(``))
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := ParseManifest(data)
		if err != nil {
			return
		}
		out, err := m.Marshal()
		require.NoError(t, err)
		again, err := ParseManifest(out)
		require.NoError(t, err)
		assert.Equal(t, m, again)
		assert.True(t, again.ExpiresAt.After(again.IssuedAt))
	})
}

// A reader installs an older allowed version from its release record. The record must parse with the
// artifact definition of the manifest, so the record and the manifest cannot disagree on what an
// artifact is. A record that names a field the schema does not know fails, as a manifest does.
func TestReleaseRecordReadsBackAndRefusesAnUnknownField(t *testing.T) {
	m := manifestSeed()
	rec := m.Tools["pmg"].Record("pmg")
	data, err := rec.Marshal()
	require.NoError(t, err)
	got, err := ParseReleaseRecord(data)
	require.NoError(t, err)
	assert.Equal(t, ReleaseRecord{Schema: 1, Tool: "pmg", Version: "2.4.0", Artifacts: m.Tools["pmg"].Artifacts}, got)

	_, err = ParseReleaseRecord([]byte(strings.Replace(string(data), `"schema": 1`, `"schema": 1, "extra": 1`, 1)))
	assert.Error(t, err)
	_, err = ParseReleaseRecord([]byte(strings.Replace(string(data), `"source_commit": "`, `"source_commit": "x`, 1)))
	assert.Error(t, err, "the artifact definition of the manifest schema applies")
	_, err = ParseReleaseRecord([]byte(strings.Replace(string(data), `"artifacts": {`,
		`"artifacts": {"linux/all": {"url": "https://example.com/x"}}, "artifacts": {`, 1)))
	assert.ErrorContains(t, err, "duplicate key", "a second artifacts member would merge into the map past the schema")
}

// The error names the path of the duplicate key, so a person can find it in a large document. The
// walk reuses one path stack for sibling members, and the path must name the member that failed.
func TestRejectDuplicateKeysNamesThePathOfTheDuplicate(t *testing.T) {
	err := rejectDuplicateKeys([]byte(`{"a": [{"x": 1, "z": {"k": 1}}, {"y": 1, "y": 2}], "b": 1}`))
	require.Error(t, err)
	assert.Equal(t, "/a/1/y: duplicate key", err.Error())

	assert.NoError(t, rejectDuplicateKeys([]byte(`{"a": {"y": 1}, "b": {"y": 1}, "c": [{"y": 1}, {"y": 1}]}`)),
		"one key in two different objects is not a duplicate")
}
