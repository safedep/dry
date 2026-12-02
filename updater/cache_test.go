package updater

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeReleases struct {
	mu       sync.Mutex
	tag      string
	status   int
	etag     string
	hold     chan struct{}
	requests []string
}

func (f *fakeReleases) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	hold := f.hold
	f.requests = append(f.requests, r.Header.Get("If-None-Match"))
	f.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.status != 0 && f.status != http.StatusOK {
		w.WriteHeader(f.status)
		return
	}
	if f.etag != "" && r.Header.Get("If-None-Match") == f.etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if f.etag != "" {
		w.Header().Set("ETag", f.etag)
	}
	_ = json.NewEncoder(w).Encode(githubRelease{TagName: f.tag, HTMLURL: "https://example.com/" + f.tag, Body: "notes of " + f.tag})
}

func (f *fakeReleases) set(tag string, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tag, f.status = tag, status
}

func (f *fakeReleases) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

type cacheFixture struct {
	releases *fakeReleases
	cached   *CachedChecker
	path     string
	now      time.Time
}

func newCacheFixture(t *testing.T) *cacheFixture {
	t.Helper()
	releases := &fakeReleases{tag: "v2.0.0", etag: `"abc"`}
	server := httptest.NewServer(releases)
	t.Cleanup(server.Close)

	checker, err := NewChecker(Config{Owner: "safedep", Repo: "pmg", BaseURL: server.URL})
	require.NoError(t, err)

	f := &cacheFixture{
		releases: releases,
		path:     filepath.Join(t.TempDir(), "state", "update-check.json"),
		now:      time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC),
	}
	f.cached, err = NewCachedChecker(checker, CacheConfig{Path: f.path})
	require.NoError(t, err)
	f.cached.now = func() time.Time { return f.now }
	return f
}

func refresh(t *testing.T, c *CachedChecker) error {
	t.Helper()
	select {
	case err := <-c.RefreshIfStale(context.Background()):
		return err
	case <-time.After(10 * time.Second):
		require.Fail(t, "the refresh did not end")
		return nil
	}
}

func TestNewCachedCheckerValidates(t *testing.T) {
	checker, err := NewChecker(Config{Owner: "safedep", Repo: "pmg"})
	require.NoError(t, err)

	_, err = NewCachedChecker(nil, CacheConfig{Path: "x"})
	assert.Error(t, err)
	_, err = NewCachedChecker(checker, CacheConfig{})
	assert.Error(t, err)

	c, err := NewCachedChecker(checker, CacheConfig{Path: "x"})
	require.NoError(t, err)
	assert.Equal(t, defaultCheckInterval, c.config.CheckInterval)
	assert.Equal(t, defaultNoticeInterval, c.config.NoticeInterval)
}

func TestCachedIsEmptyBeforeTheFirstRefresh(t *testing.T) {
	f := newCacheFixture(t)

	_, ok := f.cached.Cached("v1.0.0")
	assert.False(t, ok)
	_, ok = f.cached.DueNotice("v1.0.0")
	assert.False(t, ok)
	assert.Empty(t, f.releases.calls())
}

func TestRefreshIfStaleSavesTheAnswer(t *testing.T) {
	f := newCacheFixture(t)

	require.NoError(t, refresh(t, f.cached))

	result, ok := f.cached.Cached("v1.0.0")
	require.True(t, ok)
	assert.Equal(t, &UpdateResult{
		UpdateAvailable: true,
		LatestVersion:   "v2.0.0",
		CurrentVersion:  "v1.0.0",
		ReleaseURL:      "https://example.com/v2.0.0",
	}, result)

	saved, err := os.ReadFile(f.path)
	require.NoError(t, err)
	assert.NotContains(t, string(saved), "notes of", "the cache keeps no release notes")

	info, err := os.Stat(f.path)
	require.NoError(t, err)
	if os.PathSeparator == '/' {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
}

func TestCachedComparesWithTheCurrentVersion(t *testing.T) {
	f := newCacheFixture(t)
	require.NoError(t, refresh(t, f.cached))

	result, ok := f.cached.Cached("v2.0.0")
	require.True(t, ok)
	assert.False(t, result.UpdateAvailable, "the user upgraded after the answer was saved")
}

func TestRefreshIfStaleWaitsForTheInterval(t *testing.T) {
	f := newCacheFixture(t)
	require.NoError(t, refresh(t, f.cached))

	f.now = f.now.Add(23 * time.Hour)
	require.NoError(t, refresh(t, f.cached))
	assert.Len(t, f.releases.calls(), 1)

	f.now = f.now.Add(time.Hour)
	require.NoError(t, refresh(t, f.cached))
	assert.Equal(t, []string{"", `"abc"`}, f.releases.calls(), "the second call sends the saved etag")

	result, ok := f.cached.Cached("v1.0.0")
	require.True(t, ok)
	assert.Equal(t, "v2.0.0", result.LatestVersion, "a 304 keeps the saved answer")
}

func TestRefreshIfStaleSavesANewRelease(t *testing.T) {
	f := newCacheFixture(t)
	require.NoError(t, refresh(t, f.cached))

	f.releases.mu.Lock()
	f.releases.tag, f.releases.etag = "v3.0.0", `"def"`
	f.releases.mu.Unlock()
	f.now = f.now.Add(25 * time.Hour)
	require.NoError(t, refresh(t, f.cached))

	result, ok := f.cached.Cached("v1.0.0")
	require.True(t, ok)
	assert.Equal(t, "v3.0.0", result.LatestVersion)
}

func TestRefreshIfStaleWaitsTheCheckIntervalAfterAnErrorStatus(t *testing.T) {
	f := newCacheFixture(t)
	f.releases.set("", http.StatusForbidden)

	assert.ErrorContains(t, refresh(t, f.cached), "status 403")

	f.now = f.now.Add(2 * time.Hour)
	require.NoError(t, refresh(t, f.cached))
	assert.Len(t, f.releases.calls(), 1, "a rate limit must not cause a call on every run")

	f.releases.set("v2.0.0", http.StatusOK)
	f.now = f.now.Add(22 * time.Hour)
	require.NoError(t, refresh(t, f.cached))
	assert.Len(t, f.releases.calls(), 2)
	_, ok := f.cached.Cached("v1.0.0")
	assert.True(t, ok)
}

// A short command can end before GitHub answers. The next attempt must not
// wait a full CheckInterval, or a user who runs short commands never gets an
// answer.
func TestRefreshIfStaleRetriesSoonWhenTheCallGotNoAnswer(t *testing.T) {
	f := newCacheFixture(t)
	f.releases.mu.Lock()
	f.releases.hold = make(chan struct{})
	f.releases.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	done := f.cached.RefreshIfStale(ctx)
	require.Eventually(t, func() bool { return len(f.releases.calls()) == 1 }, 5*time.Second, 10*time.Millisecond)
	cancel()
	assert.ErrorIs(t, <-done, context.Canceled)

	f.releases.mu.Lock()
	close(f.releases.hold)
	f.releases.hold = nil
	f.releases.mu.Unlock()

	f.now = f.now.Add(30 * time.Minute)
	require.NoError(t, refresh(t, f.cached))
	assert.Len(t, f.releases.calls(), 1, "RetryInterval has not passed")

	f.now = f.now.Add(30 * time.Minute)
	require.NoError(t, refresh(t, f.cached))
	assert.Len(t, f.releases.calls(), 2)
	_, ok := f.cached.Cached("v1.0.0")
	assert.True(t, ok)
}

func TestRefreshIfStaleSavesNothingForAReleaseWithoutATag(t *testing.T) {
	f := newCacheFixture(t)
	f.releases.set("", http.StatusOK)

	assert.ErrorContains(t, refresh(t, f.cached), "no tag")
	_, ok := f.cached.Cached("v1.0.0")
	assert.False(t, ok)

	f.releases.set("v2.0.0", http.StatusOK)
	f.now = f.now.Add(time.Hour)
	require.NoError(t, refresh(t, f.cached))
	assert.Equal(t, []string{"", ""}, f.releases.calls(), "an etag without a saved release must not be sent")
	_, ok = f.cached.Cached("v1.0.0")
	assert.True(t, ok)
}

func TestRefreshIfStaleMakesOneCallForTwoRefreshes(t *testing.T) {
	f := newCacheFixture(t)

	first := f.cached.RefreshIfStale(context.Background())
	second := f.cached.RefreshIfStale(context.Background())
	require.NoError(t, <-first)
	require.NoError(t, <-second)
	assert.Len(t, f.releases.calls(), 1)
}

func TestRefreshIfStaleTreatsAFutureTimeAsStale(t *testing.T) {
	f := newCacheFixture(t)
	require.NoError(t, refresh(t, f.cached))

	f.now = f.now.Add(-48 * time.Hour)
	require.NoError(t, refresh(t, f.cached))
	assert.Len(t, f.releases.calls(), 2)
}

func TestRefreshIfStaleSkipsTheCallWhenTheCacheCannotBeWritten(t *testing.T) {
	f := newCacheFixture(t)
	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	f.cached.config.Path = filepath.Join(blocker, "update-check.json")

	assert.Error(t, refresh(t, f.cached))
	assert.Empty(t, f.releases.calls())
}

func TestCacheIgnoresABadFile(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{"not json", "not json"},
		{"another format", `{"format_version":2,"latest_version":"v9.0.0"}`},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			f := newCacheFixture(t)
			require.NoError(t, os.MkdirAll(filepath.Dir(f.path), 0o700))
			require.NoError(t, os.WriteFile(f.path, []byte(tt.content), 0o600))

			_, ok := f.cached.Cached("v1.0.0")
			assert.False(t, ok)

			require.NoError(t, refresh(t, f.cached))
			result, ok := f.cached.Cached("v1.0.0")
			require.True(t, ok)
			assert.Equal(t, "v2.0.0", result.LatestVersion)
		})
	}
}

func TestDueNoticeWaitsForTheNoticeInterval(t *testing.T) {
	f := newCacheFixture(t)
	require.NoError(t, refresh(t, f.cached))

	result, ok := f.cached.DueNotice("v1.0.0")
	require.True(t, ok)
	assert.Equal(t, "v2.0.0", result.LatestVersion)

	require.NoError(t, f.cached.MarkNotified())
	_, ok = f.cached.DueNotice("v1.0.0")
	assert.False(t, ok)

	f.now = f.now.Add(24 * time.Hour)
	_, ok = f.cached.DueNotice("v1.0.0")
	assert.True(t, ok)
}

func TestDueNoticeTreatsAFutureNoticeTimeAsPassed(t *testing.T) {
	f := newCacheFixture(t)
	require.NoError(t, refresh(t, f.cached))
	require.NoError(t, f.cached.MarkNotified())

	f.now = f.now.Add(-48 * time.Hour)
	_, ok := f.cached.DueNotice("v1.0.0")
	assert.True(t, ok)
}

func TestDueNoticeSkipsCurrentAndDevelopmentBuilds(t *testing.T) {
	f := newCacheFixture(t)
	require.NoError(t, refresh(t, f.cached))

	for _, version := range []string{"v2.0.0", "v0.0.0-20261128121441-99ac4dd872ab", "(devel)"} {
		_, ok := f.cached.DueNotice(version)
		assert.False(t, ok, version)
	}
}

func TestMarkNotifiedKeepsTheSavedAnswer(t *testing.T) {
	f := newCacheFixture(t)
	require.NoError(t, refresh(t, f.cached))
	require.NoError(t, f.cached.MarkNotified())

	result, ok := f.cached.Cached("v1.0.0")
	require.True(t, ok)
	assert.Equal(t, "v2.0.0", result.LatestVersion)
}
