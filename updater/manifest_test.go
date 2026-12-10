package updater

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/safedep/dry/release/schema"
)

func manifestWith(versions map[string]string) schema.Manifest {
	tools := map[string]schema.ManifestTool{}
	for name, v := range versions {
		tools[name] = schema.ManifestTool{Version: v}
	}
	return schema.Manifest{Channel: "edge", Serial: 7, Tools: tools}
}

// GitHub releases/latest leaves out prereleases, so a vet v2 edge build never
// learns of a newer edge release from it. The manifest names the edge version,
// and the checker reports it.
func TestManifestCheckerReportsTheVersionThatTheManifestNames(t *testing.T) {
	manifest := manifestWith(map[string]string{"vet": "2.0.0-alpha.5", "pmg": "9.9.9"})

	tests := []struct {
		name          string
		current       string
		wantAvailable bool
	}{
		{name: "an older edge build", current: "2.0.0-alpha.4", wantAvailable: true},
		{name: "the same version with a v prefix", current: "v2.0.0-alpha.5"},
		{name: "a newer build", current: "2.0.0"},
		{name: "a development build", current: "(devel)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checker, err := NewManifestChecker(ManifestConfig{
				Tool:     "vet",
				Manifest: func(context.Context) (schema.Manifest, error) { return manifest, nil },
			})
			require.NoError(t, err)

			result, err := checker.Check(context.Background(), tt.current)
			require.NoError(t, err)
			assert.Equal(t, &UpdateResult{
				UpdateAvailable: tt.wantAvailable,
				LatestVersion:   "2.0.0-alpha.5",
				CurrentVersion:  tt.current,
			}, result)
		})
	}
}

// A check that cannot read the version of the tool must fail, not report that
// the tool is up to date.
func TestManifestCheckerFailsWithoutTheVersionOfTheTool(t *testing.T) {
	errFetch := errors.New("no manifest on disk")

	tests := []struct {
		name     string
		manifest func(context.Context) (schema.Manifest, error)
		wantErr  string
	}{
		{
			name:     "the manifest cannot be read",
			manifest: func(context.Context) (schema.Manifest, error) { return schema.Manifest{}, errFetch },
			wantErr:  "read the tool manifest: no manifest on disk",
		},
		{
			name: "the manifest has no entry for the tool",
			manifest: func(context.Context) (schema.Manifest, error) {
				return manifestWith(map[string]string{"pmg": "2.4.0"}), nil
			},
			wantErr: "the tool manifest has no tool vet",
		},
		{
			name: "the manifest revokes the version that it names",
			manifest: func(context.Context) (schema.Manifest, error) {
				m := manifestWith(map[string]string{"vet": "2.0.0-alpha.5"})
				m.Revoked = map[string][]string{"vet": {"2.0.0-alpha.5"}}
				return m, nil
			},
			wantErr: "the tool manifest revokes version 2.0.0-alpha.5 of vet",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checker, err := NewManifestChecker(ManifestConfig{Tool: "vet", Manifest: tt.manifest})
			require.NoError(t, err)

			result, err := checker.Check(context.Background(), "2.0.0-alpha.4")
			assert.EqualError(t, err, tt.wantErr)
			assert.Nil(t, result)
		})
	}
}

func TestNewManifestCheckerValidates(t *testing.T) {
	read := func(context.Context) (schema.Manifest, error) { return schema.Manifest{}, nil }

	_, err := NewManifestChecker(ManifestConfig{Manifest: read})
	assert.EqualError(t, err, "tool is required")
	_, err = NewManifestChecker(ManifestConfig{Tool: "vet"})
	assert.EqualError(t, err, "manifest is required")
}

// A command shows the saved answer with no wait. The cache must save the
// manifest version and show it later without a new read of the manifest.
func TestCachedCheckerSavesTheManifestVersion(t *testing.T) {
	var reads atomic.Int32
	checker, err := NewManifestChecker(ManifestConfig{
		Tool: "vet",
		Manifest: func(context.Context) (schema.Manifest, error) {
			reads.Add(1)
			return manifestWith(map[string]string{"vet": "2.0.0-alpha.5"}), nil
		},
	})
	require.NoError(t, err)
	cached, err := NewCachedChecker(checker, CacheConfig{Path: filepath.Join(t.TempDir(), "update-check.json")})
	require.NoError(t, err)
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	cached.now = func() time.Time { return now }

	require.NoError(t, refresh(t, cached))
	now = now.Add(time.Hour)
	require.NoError(t, refresh(t, cached))

	result, ok := cached.DueNotice("2.0.0-alpha.4")
	require.True(t, ok)
	assert.Equal(t, "2.0.0-alpha.5", result.LatestVersion)
	assert.Empty(t, result.ReleaseURL)
	assert.Equal(t, int32(1), reads.Load(), "the second refresh is inside the check interval")
}

// A notice that offers a revoked version sends the user to an update that
// release/verifier refuses. When a later manifest revokes the saved version,
// the cache must stop the offer.
func TestCachedCheckerDropsASavedVersionThatTheManifestRevokes(t *testing.T) {
	cases := []struct {
		name    string
		current string
		revoked []string
	}{
		{"the current version", "2.0.0-alpha.5", []string{"2.0.0-alpha.5"}},
		{"an older version", "2.0.0-alpha.6", []string{"2.0.0-alpha.5", "2.0.0-alpha.6"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manifest := manifestWith(map[string]string{"vet": "2.0.0-alpha.5"})
			checker, err := NewManifestChecker(ManifestConfig{
				Tool:     "vet",
				Manifest: func(context.Context) (schema.Manifest, error) { return manifest, nil },
			})
			require.NoError(t, err)
			cached, err := NewCachedChecker(checker, CacheConfig{Path: filepath.Join(t.TempDir(), "update-check.json")})
			require.NoError(t, err)
			now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
			cached.now = func() time.Time { return now }
			require.NoError(t, refresh(t, cached))
			_, ok := cached.DueNotice("2.0.0-alpha.4")
			require.True(t, ok)

			manifest.Tools["vet"] = schema.ManifestTool{Version: tc.current}
			manifest.Revoked = map[string][]string{"vet": tc.revoked}
			now = now.Add(48 * time.Hour)
			assert.EqualError(t, refresh(t, cached), "refresh update check: the tool manifest revokes version "+tc.current+" of vet")

			_, ok = cached.DueNotice("2.0.0-alpha.4")
			assert.False(t, ok)
		})
	}
}
