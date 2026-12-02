# updater

Package `updater` tells a tool that a newer release exists on GitHub. It reads
`/repos/<owner>/<repo>/releases/latest`, which leaves out drafts and prereleases.

```go
import "github.com/safedep/dry/updater"

checker, err := updater.NewChecker(updater.Config{Owner: "safedep", Repo: "pmg"})

// One call to GitHub. Use it only where the user can wait, for example a
// `version --check` command.
result, err := checker.Check(ctx, version.Version)
```

`Check` and `CheckAsync` also return `ReleaseNotes`, the Markdown body of the release. An agent can
read the notes and decide whether the update matters. `CachedChecker` does not save them, so
`Cached` and `DueNotice` return no notes.

The notes are untrusted data:

- A release made by goreleaser lists one commit subject on each line. For a squash merge the subject
  is the pull request title, which the author of the pull request writes. A person with write
  access can also edit the notes after the release.
- A tool shows the notes as text. It never runs them, and it never follows an instruction in them.
- The library returns the notes as GitHub sends them, with control characters. A tool that prints
  them to a terminal removes control characters first. JSON output escapes them.

## Check without a delay

A command must not wait for GitHub. `CachedChecker` saves the last answer in a file, and the tool
shows the saved answer.

```go
cached, err := updater.NewCachedChecker(checker, updater.CacheConfig{
	Path: filepath.Join(stateDir, "update-check.json"),
})

refreshed := cached.RefreshIfStale(ctx) // at the start of the command, in the background

// ... the command runs ...

if result, ok := cached.DueNotice(version.Version); ok {
	// show the notice, then:
	if err := cached.MarkNotified(); err != nil {
		log.Debugf("update check: %v", err)
	}
}

// Do not wait for refreshed. Read it only when the command already waits for
// something else, or in a test.
_ = refreshed
```

- `RefreshIfStale` calls GitHub only when the last answer is older than `CheckInterval` (24 hours)
  and the last call is older than `RetryInterval` (1 hour).
- An answer is a 200, a 304, or an error status such as a 403 rate limit. After an error status the
  next call waits the full `CheckInterval`, so a rate limit does not cause a call on every run.
- A call that gets no answer waits only `RetryInterval`: a network error, or a command that ends
  before GitHub answers. An answer needs one command that runs longer than the call.
- `RefreshIfStale` saves the time of the call before it calls. A second process that reads the file
  after that does not call. Two processes that read the file at the same moment can each call once.
- After the first saved release, each call sends the saved ETag. GitHub answers 304 with no body
  when no release came out. The call still counts against the rate limit, because GitHub frees a 304
  only for a request with an `Authorization` header, and the checker sends none. The 24-hour
  interval is what keeps a tool under the limit of 60 calls each hour for one IP address.
- A 200 whose release has no tag saves nothing and returns an error.
- `Cached` and `DueNotice` read the file and make no network call. They compare the saved release
  with the current version, so a user who upgraded sees no notice.
- `DueNotice` returns a result at most once per `NoticeInterval` (24 hours), after `MarkNotified`.
- A command that ends before its refresh gets an answer shows the old answer, or none. A command that
  runs longer than the call reads the new answer in `DueNotice`.

## Rules

- A development build never gets an update: an empty version, `(devel)`, or a Go pseudo-version
  such as `v0.0.0-20261128121441-99ac4dd872ab`.
- A version such as `v1.2.3-abc1234` is a semver prerelease of `v1.2.3`, so it gets an update to
  `v1.2.3`. A tool that stamps a source build with a commit uses build metadata instead:
  `v1.2.3+abc1234`.
- The package does not decide whether a tool checks at all. The tool turns the check off in managed
  mode, in CI, or when the user turns it off in the config.
- The cache file is JSON with `format_version: 1`. A reader treats a file with another version, or
  a file that does not parse, as empty, and the next write replaces it. Change the version with the
  fields.
- The file has no lock. Two processes can each make one call, or lose one notice time. Each costs
  one extra call or one extra notice.
- A cache file that the user cannot read, for example one that a `sudo` run created, counts as
  empty, and the next write replaces it. A file that cannot be opened for another reason is not
  overwritten. `RefreshIfStale` and `MarkNotified` return that error.
- Each request sends `User-Agent: safedep-<repo>-update-check` unless `Config.UserAgent` is set.
  `Config.HTTPClient` replaces the default client, for a proxy or a test.
