# updater

Package `updater` tells a tool that a newer release exists. `NewChecker` reads GitHub
`/repos/<owner>/<repo>/releases/latest`, which leaves out drafts and prereleases. `NewManifestChecker`
reads the tool manifest.

```go
import "github.com/safedep/dry/updater"

checker, err := updater.NewChecker(updater.Config{Owner: "safedep", Repo: "pmg"})

// One call to GitHub. Use it only where the user can wait, for example a
// `version --check` command.
result, err := checker.Check(ctx, version.Version)
```

## Read the tool manifest

GitHub `releases/latest` leaves out prereleases, so a tool that releases only prereleases, such as
vet v2 on its edge channel, never learns of a newer release from it. `NewManifestChecker` reads the
version that the tool manifest of pkg.safedep.io names instead, with no call to the GitHub API.

```go
import "github.com/safedep/dry/updater"

checker, err := updater.NewManifestChecker(updater.ManifestConfig{
	Tool: "vet",
	// Return a manifest that supplychain/verifier verified, for example the
	// one that the tool stored at its last sync.
	Manifest: func(ctx context.Context) (schema.Manifest, error) { return loadVerifiedManifest(ctx) },
})
```

- The checker does not fetch or verify the manifest. It trusts the manifest that `Manifest`
  returns, so the caller verifies it first. The caller also decides where the manifest comes from: a
  file on disk, or a fetch that it already makes for installs.
- `LatestVersion` is the version of the manifest, with no `v` prefix. The result has no `ReleaseURL`
  and no `ReleaseNotes`.
- A manifest that cannot be read, or that has no entry for the tool, gives an error. A
  `CachedChecker` treats the error as no answer and tries again after `RetryInterval`.
- `CachedChecker` works with both checkers. A manifest checker ignores the saved ETag.

## Release notes

`Check` and `CheckAsync` of a GitHub checker also return `ReleaseNotes`, the Markdown body of the
release. An agent can read the notes and decide whether the update matters. `CachedChecker` does not save them, so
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

## Upgrade command

Package `updater/install` finds how the running binary was installed, and the command that
upgrades it. The tool declares the channels that it publishes to. The package owns the rules for
each platform.

```go
import "github.com/safedep/dry/updater/install"

inst := install.Detect(install.Spec{
	Binary:     "pmg",
	Homebrew:   install.Homebrew{Cask: "safedep/tap/pmg"},
	NPM:        install.NPM{Package: "@safedep/pmg"},
	Go:         install.Go{Package: "github.com/safedep/pmg", Env: "CGO_ENABLED=0"},
	Script:     install.Script{URL: "https://raw.githubusercontent.com/safedep/pmg/main/install.sh"},
	Chocolatey: install.Chocolatey{Package: "pmg", Dir: "safedep/pmg"},
})
// inst.Method is "homebrew", "npm", "mise", "chocolatey", "go", "install-script" or empty.
// inst.Command is empty when the command is not certain.
```

A wrong command installs a second copy and leaves the running binary old, so the notice never
stops. `Detect` gives a command only when that command replaces the running binary:

- `Binary` is required for the npm, Go and install script commands. A copy with another name,
  such as `pmg-dev`, gets no command.
- Homebrew: the binary is under `Caskroom/<cask>/` or `Cellar/<formula>/`, with the last segment of
  the name that the spec gives.
- mise: the binary is under `mise/installs/<tool>/`. mise has no single upgrade command, so the
  method has no command. A binary that npm or go installed under a Node or Go runtime that mise
  manages (`mise/installs/node/`, `mise/installs/go/`) falls through to the npm and Go rules.
- npm: npm wrote the bin shim of a global install, `<prefix>/bin/<binary>` next to
  `<prefix>/lib/node_modules/<package>/` on Unix, or `<prefix>\<binary>.cmd` next to
  `<prefix>\node_modules\<package>\` on Windows. A copy from pnpm, bun, npx or a project dependency
  gets the method and no command.
- The npm command names the prefix of the running copy, `npm install -g --prefix '<prefix>'
  <package>@latest`. The prefix that npm uses now can differ, for example after nvm changes the
  Node version. The prefix is quoted for a POSIX shell, or for cmd and PowerShell on Windows. A
  prefix with a character outside letters, digits, space and `._/:\@+~-` gets no command, because
  a user or an agent runs the command.
- Chocolatey: the binary is in `%ProgramFiles%\<Dir>` and Chocolatey has `lib\<Package>`. An MSI can
  install to the same directory, so the directory alone is not proof.
- Go: the binary is in the directory that `go install` writes to. That is `GOBIN`, else the bin
  directory of the first `GOPATH` entry, else `~/go/bin`. `Detect` also reads `GOBIN` and `GOPATH`
  from the file that `go env -w` writes, and the process environment wins, as for the `go` command.
  `Go.Env` is left out on Windows, where a shell has no variable prefix. A `Go.Env` that sets
  `GOBIN` or `GOPATH` gives no command, because the command would write to another directory.
- Install script: the script follows the rule of the SafeDep `install.sh`. It installs into
  `$HOME/.local/bin` when `PATH` has that exact entry, else into `/usr/local/bin`. `Detect` matches
  the `PATH` entry literally, as the script does.
- A directory that both `go install` and the script write to gives no method, because the channel
  is a guess.

`Detect` resolves symlinks of the binary and of each directory it compares, because Homebrew and
mise link the binary from their own trees, and a home directory can be a symlink. A stat error
counts as no proof. Windows paths ignore case.
