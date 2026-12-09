package updater

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/safedep/dry/release/schema"
)

// ManifestConfig sets where a manifest Checker reads the latest version.
type ManifestConfig struct {
	// Tool is the name of the tool in the manifest, for example "vet".
	Tool string

	// Manifest returns the tool manifest. The checker trusts it as it is, so
	// the caller verifies it first with release/verifier. The checker
	// makes no network call of its own.
	Manifest func(ctx context.Context) (schema.Manifest, error)
}

// NewManifestChecker returns a Checker that reports the version that the tool
// manifest names for Tool. GitHub releases/latest leaves out prereleases, so
// a tool that releases only prereleases, such as an edge channel, needs the
// manifest to learn its latest version.
//
// The result has no ReleaseURL and no ReleaseNotes, because the manifest has
// neither. LatestVersion is the manifest version, which has no "v" prefix.
// The check fails when the manifest revokes the version that it names.
//
// CachedChecker does not record which checker wrote an answer. A tool that
// moves from NewChecker to NewManifestChecker gives CacheConfig.Path a new
// file, or it shows the GitHub answer until the next check.
func NewManifestChecker(config ManifestConfig) (*Checker, error) {
	if config.Tool == "" {
		return nil, errors.New("tool is required")
	}
	if config.Manifest == nil {
		return nil, errors.New("manifest is required")
	}
	return &Checker{latest: config.latest}, nil
}

// latest ignores the etag. The manifest is a local value with no conditional
// request.
func (c ManifestConfig) latest(ctx context.Context, _ string) (latestRelease, error) {
	m, err := c.Manifest(ctx)
	if err != nil {
		return latestRelease{}, fmt.Errorf("read the tool manifest: %w", err)
	}
	tool, ok := m.Tools[c.Tool]
	if !ok {
		return latestRelease{}, fmt.Errorf("the tool manifest has no tool %s", c.Tool)
	}
	// The schema lets a manifest name a revoked version as current, and
	// release/verifier refuses to install a revoked version. Offering it
	// would send the user to an update that fails.
	if slices.Contains(m.Revoked[c.Tool], tool.Version) {
		return latestRelease{}, &revokedError{tool: c.Tool, version: tool.Version, revoked: m.Revoked[c.Tool]}
	}
	return latestRelease{release: githubRelease{TagName: tool.Version}}, nil
}

// revokedError is a manifest that names a revoked version. It is an answer,
// not a failed read, so CachedChecker drops a saved offer of a version in
// revoked, the full list of revoked versions of the tool.
type revokedError struct {
	tool    string
	version string
	revoked []string
}

func (e *revokedError) Error() string {
	return fmt.Sprintf("the tool manifest revokes version %s of %s", e.version, e.tool)
}
