package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

const (
	defaultTimeout = 5 * time.Second
	defaultBaseURL = "https://api.github.com"

	// A release object is a few kilobytes. The limit stops a bad server from
	// filling memory.
	maxReleaseBodySize = 1 << 20
)

// Config holds the project-specific configuration for the update checker.
type Config struct {
	// Owner is the GitHub repository owner (e.g., "safedep").
	Owner string

	// Repo is the GitHub repository name (e.g., "vet").
	Repo string

	// Timeout for the HTTP request. Defaults to 5 seconds if zero.
	// HTTPClient, when set, keeps its own timeout.
	Timeout time.Duration

	// BaseURL is the GitHub API base URL. Defaults to https://api.github.com if empty.
	BaseURL string

	// HTTPClient sends the request. Defaults to a client with Timeout.
	HTTPClient *http.Client

	// UserAgent is sent with each request. Defaults to "safedep-<Repo>-update-check".
	UserAgent string
}

// UpdateResult contains the result of a version update check.
type UpdateResult struct {
	UpdateAvailable bool   `json:"update_available"`
	LatestVersion   string `json:"latest_version"`
	CurrentVersion  string `json:"current_version"`
	ReleaseURL      string `json:"release_url"`

	// ReleaseNotes is the body of the GitHub release, in Markdown, as GitHub
	// returns it. Only Check and CheckAsync set it. It can hold commit subjects
	// that outside contributors wrote, so a tool treats it as untrusted data.
	ReleaseNotes string `json:"release_notes,omitempty"`
}

// Checker checks for newer versions of a project. NewChecker reads GitHub
// releases, and NewManifestChecker reads the tool manifest.
type Checker struct {
	config Config
	client *http.Client
	latest func(ctx context.Context, etag string) (latestRelease, error)
}

// NewChecker creates a new update checker for the given project config.
// Returns an error if required fields (Owner, Repo) are missing.
func NewChecker(config Config) (*Checker, error) {
	if config.Owner == "" {
		return nil, fmt.Errorf("owner is required")
	}
	if config.Repo == "" {
		return nil, fmt.Errorf("repo is required")
	}

	if config.Timeout == 0 {
		config.Timeout = defaultTimeout
	}
	if config.BaseURL == "" {
		config.BaseURL = defaultBaseURL
	}
	if config.UserAgent == "" {
		config.UserAgent = fmt.Sprintf("safedep-%s-update-check", config.Repo)
	}

	client := config.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: config.Timeout}
	}

	c := &Checker{config: config, client: client}
	c.latest = c.fetchGitHub
	return c, nil
}

type githubRelease struct {
	TagName string `json:"tag_name"`
	HTMLURL string `json:"html_url"`
	Body    string `json:"body"`
}

// latestRelease is the answer of the GitHub API. notModified is true when the
// server answered 304 to the etag, and then release is empty.
type latestRelease struct {
	release     githubRelease
	etag        string
	notModified bool
}

// Check synchronously checks if a newer version is available.
func (c *Checker) Check(ctx context.Context, currentVersion string) (*UpdateResult, error) {
	latest, err := c.fetchLatest(ctx, "")
	if err != nil {
		return nil, err
	}
	result := newUpdateResult(currentVersion, latest.release.TagName, latest.release.HTMLURL)
	result.ReleaseNotes = latest.release.Body
	return result, nil
}

func (c *Checker) fetchLatest(ctx context.Context, etag string) (latestRelease, error) {
	return c.latest(ctx, etag)
}

func (c *Checker) fetchGitHub(ctx context.Context, etag string) (latestRelease, error) {
	url := fmt.Sprintf("%s/repos/%s/%s/releases/latest",
		strings.TrimRight(c.config.BaseURL, "/"), c.config.Owner, c.config.Repo)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return latestRelease{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", c.config.UserAgent)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return latestRelease{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotModified && etag != "" {
		return latestRelease{etag: etag, notModified: true}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return latestRelease{}, &statusError{code: resp.StatusCode}
	}

	var release githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxReleaseBodySize)).Decode(&release); err != nil {
		return latestRelease{}, err
	}
	return latestRelease{release: release, etag: resp.Header.Get("ETag")}, nil
}

// statusError is an answer from GitHub with a status other than 200. GitHub
// answered, so a cache waits the full check interval before it asks again.
type statusError struct {
	code int
}

func (e *statusError) Error() string {
	return fmt.Sprintf("github API returned status %d", e.code)
}

func newUpdateResult(currentVersion, latestVersion, releaseURL string) *UpdateResult {
	return &UpdateResult{
		UpdateAvailable: isNewer(currentVersion, latestVersion),
		LatestVersion:   latestVersion,
		CurrentVersion:  currentVersion,
		ReleaseURL:      releaseURL,
	}
}

// CheckAsync performs a non-blocking update check. The result is sent on
// the returned channel. If the check fails, the channel is closed without
// sending a value, so the caller is never blocked.
func (c *Checker) CheckAsync(ctx context.Context, currentVersion string) <-chan *UpdateResult {
	ch := make(chan *UpdateResult, 1)
	go func() {
		defer close(ch)
		result, err := c.Check(ctx, currentVersion)
		if err != nil {
			return
		}
		ch <- result
	}()
	return ch
}

// isNewer never offers an update to a development build. A Go pseudo-version
// such as v0.0.0-20261128121441-99ac4dd872ab is valid semver and sorts below
// every release, so without this check each build from source would see one.
func isNewer(current, latest string) bool {
	if isDevelopmentBuild(current) {
		return false
	}

	current = normalize(current)
	latest = normalize(latest)

	if !semver.IsValid(current) || !semver.IsValid(latest) {
		return false
	}

	return semver.Compare(latest, current) > 0
}

func isDevelopmentBuild(version string) bool {
	return version == "" || version == "(devel)" || module.IsPseudoVersion(normalize(version))
}

func normalize(v string) string {
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	return v
}
