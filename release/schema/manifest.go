package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// The channels of the tool manifest.
const (
	ChannelStable = "stable"
	ChannelEdge   = "edge"
)

// Manifest is the tool manifest of one channel.
type Manifest struct {
	Schema        int                     `json:"schema"`
	Channel       string                  `json:"channel"`
	Serial        uint64                  `json:"serial"`
	Suite         string                  `json:"suite"`
	IssuedAt      time.Time               `json:"issued_at"`
	ExpiresAt     time.Time               `json:"expires_at"`
	UseCases      map[string]string       `json:"use_cases"`
	Revoked       map[string][]string     `json:"revoked"`
	LegacyDigests map[string][]string     `json:"legacy_digests,omitempty"`
	Tools         map[string]ManifestTool `json:"tools"`
}

// ManifestTool is one tool of the manifest.
type ManifestTool struct {
	Version         string                      `json:"version"`
	MinVersion      string                      `json:"min_version"`
	Allowed         []AllowedVersion            `json:"allowed"`
	SecurityRelease string                      `json:"security_release,omitempty"`
	Artifacts       map[string]ManifestArtifact `json:"artifacts"`
}

// AllowedVersion is one version that the channel keeps. The artifacts of the current version are in the
// manifest. The artifacts of an older version are in its release record. The manifest names the digest
// of that record, so the record needs no signature of its own, and a reader can install any allowed
// version from the current manifest alone.
type AllowedVersion struct {
	Version      string `json:"version"`
	Record       string `json:"record"`
	RecordSHA256 string `json:"record_sha256"`
}

// ReleaseRecord is the release of one version of a tool, at <base_url>/<tool>/<version>/release.json.
// publish.yml writes it once, when the version becomes the current version, and never changes it.
type ReleaseRecord struct {
	Schema    int                         `json:"schema"`
	Tool      string                      `json:"tool"`
	Version   string                      `json:"version"`
	Artifacts map[string]ManifestArtifact `json:"artifacts"`
}

// ReleaseRecordName is the file name of a release record under <base_url>/<tool>/<version>/.
const ReleaseRecordName = "release.json"

// Record returns the release record of the current version of the tool.
func (t ManifestTool) Record(tool string) ReleaseRecord {
	return ReleaseRecord{Schema: 1, Tool: tool, Version: t.Version, Artifacts: t.Artifacts}
}

// AllowedEntry returns the allowed entry of a version.
func (t ManifestTool) AllowedEntry(version string) (AllowedVersion, bool) {
	for _, a := range t.Allowed {
		if a.Version == version {
			return a, true
		}
	}
	return AllowedVersion{}, false
}

// Marshal encodes the record as indented JSON with a final newline. The same record always gives the
// same bytes, so a rebuild of the current version gives the digest that the manifest names.
func (r ReleaseRecord) Marshal() ([]byte, error) {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode release record: %w", err)
	}
	return append(data, '\n'), nil
}

// ParseReleaseRecord validates release record bytes against the JSON Schema and decodes them. It
// refuses an unknown field and trailing data.
func ParseReleaseRecord(data []byte) (ReleaseRecord, error) {
	if err := validateJSON(KindReleaseRecord, data); err != nil {
		return ReleaseRecord{}, err
	}
	var r ReleaseRecord
	if err := decodeStrictJSON(data, &r); err != nil {
		return ReleaseRecord{}, fmt.Errorf("decode release record: %w", err)
	}
	if err := checkVersion("version", r.Version); err != nil {
		return ReleaseRecord{}, err
	}
	return r, nil
}

// ManifestArtifact is one archive of a tool for one platform, with the identity that must have signed
// the checksums.txt of its release.
type ManifestArtifact struct {
	URL                string            `json:"url"`
	SHA256             string            `json:"sha256"`
	Files              map[string]string `json:"files"`
	Checksums          string            `json:"checksums"`
	Bundle             string            `json:"bundle"`
	SourceRepositoryID string            `json:"source_repository_id"`
	SourceWorkflow     string            `json:"source_workflow"`
	SourceRef          string            `json:"source_ref"`
	// SourceCommit is the commit that the certificate of the release bundle must name in the Source
	// Repository Digest extension: the commit of the tag v<version>.
	SourceCommit string `json:"source_commit"`
}

// ParseManifest validates manifest bytes against the JSON Schema and decodes them. It refuses an
// unknown field and trailing data, so the decoded value holds every byte that the signature covers.
func ParseManifest(data []byte) (Manifest, error) {
	if err := validateJSON(KindManifest, data); err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := decodeStrictJSON(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("decode manifest: %w", err)
	}
	if !m.ExpiresAt.After(m.IssuedAt) {
		return Manifest{}, errors.New("manifest expires_at is not after issued_at")
	}
	if err := m.checkVersions(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// Marshal encodes the manifest as indented JSON with a final newline. encoding/json sorts map keys, so
// one manifest always gives the same bytes.
func (m Manifest) Marshal() ([]byte, error) {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode manifest: %w", err)
	}
	return append(data, '\n'), nil
}

func decodeStrictJSON(data []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("data after the document")
	}
	return nil
}

func (m Manifest) checkVersions() error {
	for tool, versions := range m.Revoked {
		for _, v := range versions {
			if err := checkVersion("revoked."+tool, v); err != nil {
				return err
			}
		}
	}
	for name, t := range m.Tools {
		vs := []string{t.Version, t.MinVersion}
		seen := map[string]bool{}
		for _, a := range t.Allowed {
			if seen[a.Version] {
				return fmt.Errorf("tools.%s.allowed names %s twice", name, a.Version)
			}
			seen[a.Version] = true
			vs = append(vs, a.Version)
		}
		if !seen[t.Version] {
			return fmt.Errorf("tools.%s.allowed does not name the current version %s", name, t.Version)
		}
		if t.SecurityRelease != "" {
			vs = append(vs, t.SecurityRelease)
		}
		for _, v := range vs {
			if err := checkVersion("tools."+name, v); err != nil {
				return err
			}
		}
	}
	return nil
}
