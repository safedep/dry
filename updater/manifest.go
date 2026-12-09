package updater

import (
	"context"
	"errors"
	"fmt"

	"github.com/safedep/dry/supplychain/schema"
)

// ManifestConfig sets where a manifest Checker reads the latest version.
type ManifestConfig struct {
	// Tool is the name of the tool in the manifest, for example "vet".
	Tool string

	// Manifest returns the tool manifest. The checker trusts it as it is, so
	// the caller verifies it first with supplychain/verifier. The checker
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
	return latestRelease{release: githubRelease{TagName: tool.Version}}, nil
}
