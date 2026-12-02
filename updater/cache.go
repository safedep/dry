package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/safedep/dry/log"
)

const (
	defaultCheckInterval  = 24 * time.Hour
	defaultRetryInterval  = time.Hour
	defaultNoticeInterval = 24 * time.Hour

	cacheFormatVersion = 1
	maxCacheFileSize   = 64 << 10
)

// CacheConfig sets where and how often a CachedChecker saves the GitHub answer.
type CacheConfig struct {
	// Path is the file that holds the saved answer. The tool picks a path in
	// its state directory.
	Path string

	// CheckInterval is the shortest time between two GitHub answers. Defaults
	// to 24 hours. An error status such as a rate limit also counts as an
	// answer, so it does not cause a call on every run.
	CheckInterval time.Duration

	// RetryInterval is the shortest time between two calls when the last call
	// got no answer: a network error, or a process that ended first. Defaults
	// to 1 hour.
	RetryInterval time.Duration

	// NoticeInterval is the shortest time between two notices. Defaults to 24
	// hours.
	NoticeInterval time.Duration
}

// cacheFile is the format of the saved answer. Change formatVersion with the
// fields. A reader treats a file with another version as empty.
type cacheFile struct {
	FormatVersion int       `json:"format_version"`
	AttemptedAt   time.Time `json:"attempted_at,omitzero"`
	CheckedAt     time.Time `json:"checked_at,omitzero"`
	LatestVersion string    `json:"latest_version,omitempty"`
	ReleaseURL    string    `json:"release_url,omitempty"`
	ETag          string    `json:"etag,omitempty"`
	NotifiedAt    time.Time `json:"notified_at,omitzero"`
}

// CachedChecker saves the last GitHub answer in a file. A tool reads the saved
// answer with no network call and refreshes it in the background, so a command
// never waits for GitHub. The notice can lag one run behind a new release.
//
// Two processes that share the file can each make one call when the answer
// is stale, and one process can lose the notice time of the other. Both cost
// one extra call or one extra notice, so the file has no lock.
type CachedChecker struct {
	checker *Checker
	config  CacheConfig
	now     func() time.Time
	mu      sync.Mutex
}

// NewCachedChecker returns a CachedChecker that saves the answers of checker
// in config.Path.
func NewCachedChecker(checker *Checker, config CacheConfig) (*CachedChecker, error) {
	if checker == nil {
		return nil, fmt.Errorf("checker is required")
	}
	if config.Path == "" {
		return nil, fmt.Errorf("cache path is required")
	}
	if config.CheckInterval <= 0 {
		config.CheckInterval = defaultCheckInterval
	}
	if config.RetryInterval <= 0 {
		config.RetryInterval = defaultRetryInterval
	}
	if config.NoticeInterval <= 0 {
		config.NoticeInterval = defaultNoticeInterval
	}
	return &CachedChecker{checker: checker, config: config, now: time.Now}, nil
}

// Cached returns the saved answer, compared with currentVersion. It makes no
// network call. ok is false when no answer is saved.
func (c *CachedChecker) Cached(currentVersion string) (*UpdateResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, err := c.read()
	if err != nil {
		log.Debugf("updater: %v", err)
		return nil, false
	}
	if entry.LatestVersion == "" {
		return nil, false
	}
	return newUpdateResult(currentVersion, entry.LatestVersion, entry.ReleaseURL), true
}

// DueNotice returns the saved answer when it offers an update to
// currentVersion and the last notice is older than NoticeInterval. It makes no
// network call. A tool that shows the notice then calls MarkNotified.
func (c *CachedChecker) DueNotice(currentVersion string) (*UpdateResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, err := c.read()
	if err != nil {
		log.Debugf("updater: %v", err)
		return nil, false
	}
	if entry.LatestVersion == "" {
		return nil, false
	}
	result := newUpdateResult(currentVersion, entry.LatestVersion, entry.ReleaseURL)
	if !result.UpdateAvailable || !c.elapsed(entry.NotifiedAt, c.config.NoticeInterval) {
		return nil, false
	}
	return result, true
}

// MarkNotified records that the tool showed a notice now.
func (c *CachedChecker) MarkNotified() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, err := c.read()
	if err != nil {
		return err
	}
	entry.NotifiedAt = c.now()
	return c.write(entry)
}

// RefreshIfStale calls GitHub in a goroutine when the last answer is older
// than CheckInterval and the last call is older than RetryInterval. The channel
// receives the error of the refresh, if any, and closes when the refresh ends.
// It closes at once when no refresh is due. A caller that must not wait does
// not read it.
func (c *CachedChecker) RefreshIfStale(ctx context.Context) <-chan error {
	done := make(chan error, 1)

	c.mu.Lock()
	entry, err := c.read()
	if err != nil {
		c.mu.Unlock()
		// A write now would drop a saved answer that the next read can find.
		done <- err
		close(done)
		return done
	}
	if !c.elapsed(entry.CheckedAt, c.config.CheckInterval) || !c.elapsed(entry.AttemptedAt, c.config.RetryInterval) {
		c.mu.Unlock()
		close(done)
		return done
	}

	// Save the attempt first, so another process that reads the file now does
	// not call GitHub too.
	entry.AttemptedAt = c.now()
	if err := c.write(entry); err != nil {
		c.mu.Unlock()
		// Without a saved attempt each run would call GitHub, so skip the call.
		done <- err
		close(done)
		return done
	}
	var etag string
	if entry.LatestVersion != "" {
		etag = entry.ETag
	}
	c.mu.Unlock()

	go func() {
		defer close(done)
		if err := c.refresh(ctx, etag); err != nil {
			done <- err
		}
	}()
	return done
}

func (c *CachedChecker) refresh(ctx context.Context, etag string) error {
	latest, err := c.checker.fetchLatest(ctx, etag)
	var status *statusError
	if err != nil && !errors.As(err, &status) {
		// No answer. The next attempt comes after RetryInterval.
		return fmt.Errorf("refresh update check: %w", err)
	}
	if err == nil && !latest.notModified && latest.release.TagName == "" {
		return fmt.Errorf("refresh update check: the latest release has no tag")
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	entry, readErr := c.read()
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	entry.CheckedAt = c.now()
	if err == nil && !latest.notModified {
		entry.LatestVersion = latest.release.TagName
		entry.ReleaseURL = latest.release.HTMLURL
		entry.ETag = latest.etag
	}
	if writeErr := c.write(entry); writeErr != nil {
		return errors.Join(err, writeErr)
	}
	if err != nil {
		return fmt.Errorf("refresh update check: %w", err)
	}
	return nil
}

// elapsed reports whether interval has passed since t. A time in the future
// counts as passed, so a clock that moved back does not stop the checks.
func (c *CachedChecker) elapsed(t time.Time, interval time.Duration) bool {
	now := c.now()
	return t.IsZero() || t.After(now) || now.Sub(t) >= interval
}

// read returns an empty entry for a missing file, a file that the user cannot
// read, or a file that does not parse or has another format. The next write
// replaces it, so a file that a root run left behind does not stop the check.
// Other open errors return an error, so the caller does not overwrite a saved
// answer that the next read can find, for example a Windows sharing violation.
func (c *CachedChecker) read() (cacheFile, error) {
	empty := cacheFile{FormatVersion: cacheFormatVersion}

	f, err := os.Open(c.config.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return empty, nil
	}
	if errors.Is(err, fs.ErrPermission) {
		log.Debugf("updater: replacing the cache %q that this user cannot read: %v", c.config.Path, err)
		return empty, nil
	}
	if err != nil {
		return empty, fmt.Errorf("open the cache: %w", err)
	}
	defer func() { _ = f.Close() }()

	var entry cacheFile
	if err := json.NewDecoder(io.LimitReader(f, maxCacheFileSize)).Decode(&entry); err != nil || entry.FormatVersion != cacheFormatVersion {
		log.Debugf("updater: ignoring the cache %q: format %d, error %v", c.config.Path, entry.FormatVersion, err)
		return empty, nil
	}
	return entry, nil
}

// write replaces the file through a rename, so a reader never sees half a file.
func (c *CachedChecker) write(entry cacheFile) error {
	dir := filepath.Dir(c.config.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create the cache directory: %w", err)
	}

	data, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("encode the cache: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".update-check-*")
	if err != nil {
		return fmt.Errorf("create the cache: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		return errors.Join(fmt.Errorf("write the cache: %w", err), tmp.Close(), os.Remove(tmpPath))
	}
	if err := tmp.Close(); err != nil {
		return errors.Join(fmt.Errorf("close the cache: %w", err), os.Remove(tmpPath))
	}
	if err := os.Rename(tmpPath, c.config.Path); err != nil {
		return errors.Join(fmt.Errorf("replace the cache: %w", err), os.Remove(tmpPath))
	}
	return nil
}
