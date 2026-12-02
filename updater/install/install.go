// Package install finds how a SafeDep tool was installed, and the command
// that upgrades it. A tool declares the channels it publishes to in a Spec.
// The package owns the platform rules. A wrong command installs a second copy
// and leaves the running binary old, so Detect gives no command when it is
// not certain.
package install

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/safedep/dry/log"
)

// Method names an install channel.
type Method string

const (
	MethodHomebrew   Method = "homebrew"
	MethodNPM        Method = "npm"
	MethodMise       Method = "mise"
	MethodChocolatey Method = "chocolatey"
	MethodGo         Method = "go"
	MethodScript     Method = "install-script"
)

// Install is the channel of the running binary. Method is empty when no
// channel matches. Command is empty when the channel is known but the
// upgrade command is not certain.
type Install struct {
	Method  Method
	Command string
}

// Spec lists the channels that a tool publishes to. A channel with an empty
// field never matches.
type Spec struct {
	// Binary is the name of the executable without ".exe", for example "pmg".
	// The npm, Go and install script rules give no command without it, because
	// a copy with another name, such as "pmg-dev", is not the one that the
	// command replaces.
	Binary string

	Homebrew   Homebrew
	NPM        NPM
	Go         Go
	Script     Script
	Chocolatey Chocolatey
}

// Homebrew names the cask or the formula, with its tap when it has one, for
// example "safedep/tap/pmg".
type Homebrew struct {
	Cask    string
	Formula string
}

// NPM names the package, for example "@safedep/pmg". A platform package whose
// name starts with it, such as "@safedep/pmg-linux-x64", also matches.
type NPM struct {
	Package string
}

// Script is the URL of an install script that follows the rule of the SafeDep
// install.sh. The script installs into $HOME/.local/bin when PATH has that
// exact entry, else into /usr/local/bin.
type Script struct {
	URL string
}

// Go names the package that go install builds, for example
// "github.com/safedep/gryph/cmd/gryph". Env is a POSIX variable prefix for the
// command, for example "CGO_ENABLED=0". Windows shells have no such prefix, so
// the command leaves Env out there.
type Go struct {
	Package string
	Env     string
}

// Chocolatey names the package and the directory under Program Files where
// the package installs the binary, for example "safedep/pmg".
type Chocolatey struct {
	Package string
	Dir     string
}

// Detect reads the running binary and the machine.
func Detect(spec Spec) Install {
	exe, err := os.Executable()
	if err != nil {
		log.Debugf("install: cannot find the running binary: %v", err)
		return Install{}
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	home, err := os.UserHomeDir()
	if err != nil {
		log.Debugf("install: cannot find the home directory: %v", err)
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		log.Debugf("install: cannot find the config directory: %v", err)
	}
	return detect(spec, host{
		executable: exe,
		home:       home,
		windows:    os.PathSeparator == '\\',
		getenv:     withGoEnvFile(os.Getenv, os.ReadFile, configDir),
		// A command needs proof, so a stat error means no.
		exists: func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		},
		resolve: func(path string) string {
			if resolved, err := filepath.EvalSymlinks(path); err == nil {
				return resolved
			}
			return path
		},
	})
}

// host is what detect reads, so a test can describe any machine.
type host struct {
	executable string
	home       string
	windows    bool
	getenv     func(string) string
	exists     func(string) bool
	resolve    func(string) string
}

// detect reads the resolved path of the binary. Homebrew and mise link the
// binary from their own trees, so the caller resolves symlinks first.
func detect(spec Spec, h host) Install {
	exe := slashPath(h.executable)
	dir := path.Dir(exe)
	named := spec.Binary != "" && h.sameName(path.Base(exe), spec.Binary)

	switch {
	case spec.Homebrew.Cask != "" && strings.Contains(exe, "/Caskroom/"+lastSegment(spec.Homebrew.Cask)+"/"):
		return Install{Method: MethodHomebrew, Command: "brew upgrade --cask " + spec.Homebrew.Cask}
	case spec.Homebrew.Formula != "" && strings.Contains(exe, "/Cellar/"+lastSegment(spec.Homebrew.Formula)+"/"):
		return Install{Method: MethodHomebrew, Command: "brew upgrade " + spec.Homebrew.Formula}
	case isMiseTool(exe):
		return Install{Method: MethodMise}
	case spec.NPM.Package != "" && h.contains(exe, "/node_modules/"+spec.NPM.Package):
		return npmInstall(spec, h, exe, named)
	case isChocolatey(spec.Chocolatey, h, dir):
		return Install{Method: MethodChocolatey, Command: "choco upgrade " + spec.Chocolatey.Package}
	}

	goDir := named && spec.Go.Package != "" && h.sameDir(dir, goBinDir(h))
	scriptDir := named && spec.Script.URL != "" && isScriptDir(h, dir)
	switch {
	case goDir && scriptDir:
		// Both commands write to this directory, so the channel is a guess.
		return Install{}
	case goDir && setsGoDir(spec.Go.Env):
		// The command would write to the directory that Env names.
		return Install{Method: MethodGo}
	case goDir:
		return goInstall(spec.Go, h.windows)
	case scriptDir:
		return Install{Method: MethodScript, Command: "curl -fsSL " + spec.Script.URL + " | sh"}
	}
	return Install{}
}

// isMiseTool is true for a tool that mise installed. A binary that npm or go
// installed under a Node or Go runtime that mise manages is not one.
func isMiseTool(exe string) bool {
	_, rest, ok := strings.Cut(exe, "/mise/installs/")
	if !ok {
		return false
	}
	runtime, _, _ := strings.Cut(rest, "/")
	return runtime != "node" && runtime != "go"
}

// npmInstall gives a command only for a global install. npm writes the bin
// shim of a global package next to the prefix: <prefix>/bin/<name> on Unix,
// <prefix>/<name>.cmd on Windows. pnpm, bun, npx and a project dependency get
// no command, because npm install -g never replaces their copy.
//
// The command names the prefix. The prefix that npm uses now can differ from
// the one of the running copy, for example after nvm changes the Node version
// or the npm prefix setting changes.
func npmInstall(spec Spec, h host, exe string, named bool) Install {
	none := Install{Method: MethodNPM}
	for _, other := range []string{"/.pnpm/", "/_npx/", "/.bun/"} {
		if strings.Contains(exe, other) {
			return none
		}
	}
	if !named {
		return none
	}
	root, shim := "/lib/node_modules/", "/bin/"+spec.Binary
	if h.windows {
		root, shim = "/node_modules/", "/"+spec.Binary+".cmd"
	}
	prefix, ok := h.before(exe, root+spec.NPM.Package+"/")
	if !ok || !h.exists(filepath.FromSlash(prefix+shim)) {
		return none
	}
	quoted, ok := quotePath(prefix, h.windows)
	if !ok {
		return none
	}
	return Install{Method: MethodNPM, Command: "npm install -g --prefix " + quoted + " " + spec.NPM.Package + "@latest"}
}

// safePath allows the characters of an ordinary install path. A user or an
// agent runs the command, so a path with any other character, such as a quote
// or "$", gets no command.
var safePath = regexp.MustCompile(`^[A-Za-z0-9 ._/:\\@+~-]+$`)

// quotePath quotes a path for a POSIX shell, or for cmd and PowerShell on
// Windows. The path is in forward slash form.
func quotePath(p string, windows bool) (string, bool) {
	if !safePath.MatchString(p) {
		return "", false
	}
	if windows {
		return `"` + strings.ReplaceAll(p, "/", `\`) + `"`, true
	}
	return "'" + p + "'", true
}

// isChocolatey needs the package in Chocolatey and the binary in the
// directory where the package puts it. An MSI can install to the same
// directory, and a go install or ZIP copy can sit on the same machine.
func isChocolatey(spec Chocolatey, h host, dir string) bool {
	if spec.Package == "" || spec.Dir == "" {
		return false
	}
	root, programFiles := h.getenv("ChocolateyInstall"), h.getenv("ProgramFiles")
	if root == "" || programFiles == "" {
		return false
	}
	return h.sameDir(dir, slashPath(programFiles)+"/"+slashPath(spec.Dir)) &&
		h.exists(filepath.Join(root, "lib", spec.Package))
}

func setsGoDir(env string) bool {
	for _, field := range strings.Fields(env) {
		if strings.HasPrefix(field, "GOBIN=") || strings.HasPrefix(field, "GOPATH=") {
			return true
		}
	}
	return false
}

func goInstall(spec Go, windows bool) Install {
	command := "go install " + spec.Package + "@latest"
	if spec.Env != "" && !windows {
		command = spec.Env + " " + command
	}
	return Install{Method: MethodGo, Command: command}
}

// goBinDir is where go install writes: GOBIN, else the bin directory of the
// first GOPATH entry, else ~/go/bin. A copy in any other directory stays old
// after go install.
func goBinDir(h host) string {
	if gobin := h.getenv("GOBIN"); gobin != "" {
		return slashPath(gobin)
	}
	if gopath := filepath.SplitList(h.getenv("GOPATH")); len(gopath) > 0 && gopath[0] != "" {
		return slashPath(gopath[0]) + "/bin"
	}
	if h.home != "" {
		return slashPath(h.home) + "/go/bin"
	}
	return ""
}

// isScriptDir follows the choice in install.sh. The PATH match is literal, as
// in the script, so a trailing slash counts. The script runs only on Unix.
func isScriptDir(h host, dir string) bool {
	if h.home == "" || h.windows {
		return false
	}
	if slices.Contains(filepath.SplitList(h.getenv("PATH")), h.home+"/.local/bin") {
		return h.sameDir(dir, h.home+"/.local/bin")
	}
	return h.sameDir(dir, "/usr/local/bin")
}

// sameDir compares a directory of the resolved executable with a candidate.
// It also resolves the candidate, because the home directory can be a
// symlink. Windows paths ignore case.
func (h host) sameDir(dir, candidate string) bool {
	if candidate == "" {
		return false
	}
	for _, c := range []string{candidate, h.resolve(candidate)} {
		if h.samePath(dir, slashPath(c)) {
			return true
		}
	}
	return false
}

// contains and before match a path part, ignoring case on Windows. before
// returns the original text before the part.
func (h host) contains(s, part string) bool {
	_, ok := h.before(s, part)
	return ok
}

func (h host) before(s, part string) (string, bool) {
	i := strings.Index(s, part)
	if h.windows {
		i = strings.Index(strings.ToLower(s), strings.ToLower(part))
	}
	if i < 0 {
		return "", false
	}
	return s[:i], true
}

func (h host) sameName(file, binary string) bool {
	if h.windows {
		file = strings.TrimSuffix(strings.ToLower(file), ".exe")
	}
	return h.samePath(file, binary)
}

func (h host) samePath(a, b string) bool {
	if h.windows {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// withGoEnvFile adds GOBIN and GOPATH from the file that go env -w writes.
// The process environment wins, as it does for the go command.
func withGoEnvFile(getenv func(string) string, readFile func(string) ([]byte, error), configDir string) func(string) string {
	saved := map[string]string{}
	file := getenv("GOENV")
	if file == "" && configDir != "" {
		file = filepath.Join(configDir, "go", "env")
	}
	if file != "" && file != "off" {
		data, err := readFile(file)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Debugf("install: cannot read the go env file %s: %v", file, err)
		}
		for line := range strings.Lines(string(data)) {
			key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
			if ok && (key == "GOBIN" || key == "GOPATH") {
				saved[key] = value
			}
		}
	}
	return func(key string) string {
		if value := getenv(key); value != "" {
			return value
		}
		return saved[key]
	}
}

func lastSegment(name string) string {
	return name[strings.LastIndex(name, "/")+1:]
}

// slashPath cleans a path with forward slashes on every OS, so one rule
// matches a Windows path in a test on Linux.
func slashPath(p string) string {
	return path.Clean(strings.ReplaceAll(p, `\`, "/"))
}
