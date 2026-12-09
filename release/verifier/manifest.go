package verifier

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"time"

	"github.com/safedep/dry/release/schema"
)

// Stored is the highest manifest serial that a reader saw for a channel, with the SHA-256 of that
// manifest.
type Stored struct {
	Serial uint64
	Digest string
}

// ManifestPolicy holds what a reader knows before it reads a manifest.
type ManifestPolicy struct {
	// Channel is the channel that the reader asked for. An empty Channel is schema.ChannelStable.
	Channel string
	// Now is the time of the check. It is required unless AllowExpired is set.
	Now time.Time
	// Stored is the highest serial that the reader saw, or nil when it saw none.
	Stored *Stored
	// AllowExpired skips the expiry check. Only the resign job sets it: it signs again a manifest that
	// expired because the daily schedule stopped.
	AllowExpired bool
}

// BundleURL returns the URL of the bundle that signs the manifest at manifestURL: the history key
// history/<serial>.json.sigstore.json next to manifest.json. A release replaces only manifest.json, and
// a history key never changes. So a reader that fetches manifest.json and then this URL always gets the
// bundle of the bytes that it read, also while a release runs. BundleURL reads the serial before the
// signature check. A false serial names a bundle that does not sign the bytes, and VerifyManifest
// refuses it.
func BundleURL(manifestURL string, manifestJSON []byte) (string, error) {
	u, err := url.Parse(manifestURL)
	if err != nil {
		return "", fmt.Errorf("manifest URL: %w", err)
	}
	if u.Scheme != "https" || path.Base(u.Path) != "manifest.json" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("manifest URL %s: want an https URL that ends in manifest.json", manifestURL)
	}
	var head struct {
		Serial uint64 `json:"serial"`
	}
	if err := json.Unmarshal(manifestJSON, &head); err != nil {
		return "", fmt.Errorf("manifest serial: %w", err)
	}
	if head.Serial == 0 {
		return "", errors.New("the manifest has no serial")
	}
	u.Path = path.Join(path.Dir(u.Path), "history", strconv.FormatUint(head.Serial, 10)+".json.sigstore.json")
	return u.String(), nil
}

// VerifyManifest checks the manifest bytes in this order:
//  1. the bundle signs the manifest with the exact identity of ManifestPin,
//  2. Rekor logged the signature, with an inclusion proof against the trusted root,
//  3. the serial is above the stored serial, or equal to it with the same digest,
//  4. expires_at has not passed.
//
// Step 5, the digest and the bundle of each artifact, is VerifyArtifact.
func (v *Verifier) VerifyManifest(manifestJSON, bundleJSON []byte, p ManifestPolicy) (schema.Manifest, error) {
	if err := p.validate(); err != nil {
		return schema.Manifest{}, err
	}
	id, err := ManifestIdentity()
	if err != nil {
		return schema.Manifest{}, err
	}
	if _, err := v.VerifyBlob(manifestJSON, bundleJSON, id); err != nil {
		return schema.Manifest{}, fmt.Errorf("manifest signature: %w", err)
	}
	return checkManifest(manifestJSON, p)
}

// validate refuses a policy that would skip the expiry check. The zero time is before every expiry, so a
// caller that forgets Now would accept an expired manifest with no error.
func (p ManifestPolicy) validate() error {
	if p.Now.IsZero() && !p.AllowExpired {
		return errors.New("manifest policy: the time of the check is required")
	}
	return nil
}

// channel returns the channel to check. An empty Channel is stable, so a reader that sets no channel
// still checks it and refuses the manifest of edge.
func (p ManifestPolicy) channel() string {
	if p.Channel == "" {
		return schema.ChannelStable
	}
	return p.Channel
}

// checkManifest runs steps 3 and 4 on manifest bytes whose signature VerifyManifest verified.
func checkManifest(manifestJSON []byte, p ManifestPolicy) (schema.Manifest, error) {
	m, err := schema.ParseManifest(manifestJSON)
	if err != nil {
		return schema.Manifest{}, err
	}
	if want := p.channel(); m.Channel != want {
		return schema.Manifest{}, fmt.Errorf("manifest channel is %s, want %s", m.Channel, want)
	}
	if p.Stored != nil {
		if m.Serial < p.Stored.Serial {
			return schema.Manifest{}, fmt.Errorf("manifest serial %d is below the stored serial %d", m.Serial, p.Stored.Serial)
		}
		if m.Serial == p.Stored.Serial && SHA256Hex(manifestJSON) != p.Stored.Digest {
			return schema.Manifest{}, fmt.Errorf("manifest serial %d equals the stored serial with a different digest", m.Serial)
		}
	}
	if !p.AllowExpired && !p.Now.Before(m.ExpiresAt) {
		return schema.Manifest{}, fmt.Errorf("manifest expired at %s", m.ExpiresAt.Format(time.RFC3339))
	}
	return m, nil
}

// Fetcher gets the bytes at a URL.
type Fetcher interface {
	Fetch(ctx context.Context, url string) ([]byte, error)
}

// Release returns the artifacts of one version of a tool. The version must be in the allowed list of
// the manifest, and the manifest must not revoke it. The artifacts of the current version are in the
// manifest, and the digest of their release record must be the one that allowed names. The artifacts of
// an older version are in the release record that allowed names: Release fetches it and checks its
// digest, so the signature of the manifest covers those artifacts too.
func Release(ctx context.Context, m schema.Manifest, tool, version string, f Fetcher) (map[string]schema.ManifestArtifact, error) {
	t, ok := m.Tools[tool]
	if !ok {
		return nil, fmt.Errorf("manifest has no tool %s", tool)
	}
	if slices.Contains(m.Revoked[tool], version) {
		return nil, fmt.Errorf("the manifest revokes %s %s", tool, version)
	}
	entry, ok := t.AllowedEntry(version)
	if !ok {
		return nil, fmt.Errorf("%s %s is not in the allowed list of the manifest", tool, version)
	}
	if version != t.Version {
		r, err := FetchRecord(ctx, tool, entry, f)
		if err != nil {
			return nil, err
		}
		return r.Artifacts, nil
	}
	record, err := t.Record(tool).Marshal()
	if err != nil {
		return nil, err
	}
	if got := SHA256Hex(record); got != entry.RecordSHA256 {
		return nil, fmt.Errorf("%s %s: the release record has digest %s, the manifest gives %s", tool, version, got, entry.RecordSHA256)
	}
	return t.Artifacts, nil
}

// FetchRecord fetches the release record that an allowed entry names, and checks its digest, its tool
// and its version.
func FetchRecord(ctx context.Context, tool string, entry schema.AllowedVersion, f Fetcher) (schema.ReleaseRecord, error) {
	data, err := f.Fetch(ctx, entry.Record)
	if err != nil {
		return schema.ReleaseRecord{}, err
	}
	if got := SHA256Hex(data); got != entry.RecordSHA256 {
		return schema.ReleaseRecord{}, fmt.Errorf("%s %s: the release record has digest %s, the manifest gives %s", tool, entry.Version, got, entry.RecordSHA256)
	}
	r, err := schema.ParseReleaseRecord(data)
	if err != nil {
		return schema.ReleaseRecord{}, fmt.Errorf("%s %s: %w", tool, entry.Version, err)
	}
	if r.Tool != tool || r.Version != entry.Version {
		return schema.ReleaseRecord{}, fmt.Errorf("the release record of %s %s names %s %s", tool, entry.Version, r.Tool, r.Version)
	}
	return r, nil
}

// VerifyArtifact checks the archive of one version of a tool on one platform. Release gives the
// artifact entry. The entry must name the pin, the bundle of checksums.txt
// must match the pin at the source ref and the source commit, checksums.txt must give the digest of the
// entry for the archive, and the archive bytes must have that digest. It returns the archive bytes.
func (v *Verifier) VerifyArtifact(ctx context.Context, m schema.Manifest, tool, version, platform string, pin Pin, f Fetcher) ([]byte, error) {
	artifacts, err := Release(ctx, m, tool, version, f)
	if err != nil {
		return nil, err
	}
	a, ok := artifacts[platform]
	if !ok {
		return nil, fmt.Errorf("%s %s has no %s artifact", tool, version, platform)
	}
	if err := matchSource(a, version, pin); err != nil {
		return nil, fmt.Errorf("%s %s: %w", tool, platform, err)
	}
	id, err := pin.Identity(a.SourceRef, a.SourceCommit)
	if err != nil {
		return nil, err
	}
	name, err := fileName(a.URL)
	if err != nil {
		return nil, err
	}
	checksums, err := f.Fetch(ctx, a.Checksums)
	if err != nil {
		return nil, err
	}
	bundleJSON, err := f.Fetch(ctx, a.Bundle)
	if err != nil {
		return nil, err
	}
	digests, err := v.VerifyChecksums(checksums, bundleJSON, id)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", tool, version, err)
	}
	if digests[name] != a.SHA256 {
		return nil, fmt.Errorf("%s: checksums.txt gives %q, the manifest gives %s", name, digests[name], a.SHA256)
	}
	archive, err := f.Fetch(ctx, a.URL)
	if err != nil {
		return nil, err
	}
	if got := SHA256Hex(archive); got != a.SHA256 {
		return nil, fmt.Errorf("%s: digest %s, the manifest gives %s", name, got, a.SHA256)
	}
	return archive, nil
}

// matchSource checks that the manifest names the pinned repository id, workflow and ref. A tag pin
// also binds the version: the ref must be the tag of that version, so a manifest cannot give the
// archive of one release under the version of another.
func matchSource(a schema.ManifestArtifact, version string, pin Pin) error {
	if a.SourceRepositoryID != pin.RepositoryID {
		return fmt.Errorf("source_repository_id %s, the pin gives %s", a.SourceRepositoryID, pin.RepositoryID)
	}
	if a.SourceWorkflow != pin.Workflow {
		return fmt.Errorf("source_workflow %s, the pin gives %s", a.SourceWorkflow, pin.Workflow)
	}
	want, err := pin.ReleaseRef(schema.ReleaseTag(version))
	if err != nil {
		return err
	}
	if a.SourceRef != want {
		return fmt.Errorf("source_ref %s, want %s", a.SourceRef, want)
	}
	return nil
}

func fileName(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("artifact URL %q: %w", raw, err)
	}
	name := path.Base(u.Path)
	if name == "." || name == "/" {
		return "", errors.New("artifact URL has no file name")
	}
	return name, nil
}
