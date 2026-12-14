package conformance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/safedep/dry/toolcontract"
)

// Tool is the binary under test.
type Tool struct {
	// Binary is the absolute path of the tool binary.
	Binary string
	// Name is the name that the tool reports in its version and its
	// reports, such as "pmg".
	Name string
}

// The names of the cases.
const (
	// CaseVersion: version -o json matches the schema, names a contract
	// that the CLI supports and the name of the tool.
	CaseVersion = "version"
	// CaseStatus: status -o json prints one report with a state and exits
	// by that state, with the network denied, and writes no file outside the
	// state and the cache folders of the user.
	CaseStatus = "status"
	// CaseSetup: setup install -o json twice. Each run reports the result
	// ok. The second run reports changed false and does not touch a file
	// that the first run wrote. setup remove -o json reports ok and removes
	// each such file. Each exit code matches the result of its report. A
	// first install that reports not_supported skips the case.
	CaseSetup = "setup"
	// CaseSystem: setup install --system -o json and setup remove --system
	// -o json, as root, with a PATH and a HOME that a user controls and the
	// network denied. A binary in a folder of the user must not run. The
	// install runs twice, as in CaseSetup. On Windows the case skips. As
	// another account it skips, or fails with StrictEnv.
	CaseSystem = "system"
)

// CaseNames returns the names of the cases, in the order of Run.
func CaseNames() []string {
	return []string{CaseVersion, CaseStatus, CaseSetup, CaseSystem}
}

// StrictEnv is the environment variable that makes a case that cannot run
// on this machine fail instead of skip: a case that cannot deny the network,
// and the system case as an account other than root. A tool sets it to 1 in
// the CI job that must run every case.
const StrictEnv = "SAFEDEP_CONFORMANCE_STRICT"

// cannotRun skips the case, or fails it when StrictEnv is 1.
func cannotRun(r *result, why string) {
	if os.Getenv(StrictEnv) == "1" {
		r.fail("%s, and %s=1 requires every case to run", why, StrictEnv)
		return
	}
	r.skip = why
}

// commandTimeout bounds one command of the tool. A status command must
// return in seconds, so a hang is a failure. A test of the harness sets a
// shorter time.
var commandTimeout = 60 * time.Second

// waitDelay bounds the wait for stdout and stderr after the process ends or
// is stopped. A child that inherits them must not hold the case.
const waitDelay = 5 * time.Second

// maxStderr bounds the log of a command, which the harness only shows.
// Stdout stops at toolcontract.MaxOutputSize, the most that a decode takes.
const maxStderr = 1 << 20

// capped keeps the first limit bytes of a stream and drains the rest, so
// the tool does not block on a full pipe.
type capped struct {
	buf   bytes.Buffer
	limit int
	over  bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.limit - c.buf.Len(); len(p) > room {
		c.buf.Write(p[:max(room, 0)])
		c.over = true
		return len(p), nil
	}
	return c.buf.Write(p)
}

// Run checks the tool against each case, in one subtest for each case.
func Run(t *testing.T, tool Tool) {
	t.Helper()
	for _, name := range CaseNames() {
		t.Run(name, func(t *testing.T) {
			r := runCase(name, tool, t.TempDir())
			for _, f := range r.failures {
				t.Error(f)
			}
			// A failure found before the reason to skip still fails the case.
			if r.skip != "" && len(r.failures) == 0 {
				t.Skip(r.skip)
			}
		})
	}
}

// result is the outcome of one case. A test of the harness reads the
// failures of a bad tool without a failed test.
type result struct {
	failures []string
	skip     string
}

func (r *result) fail(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

func runCase(name string, tool Tool, tmp string) result {
	var r result
	if !filepath.IsAbs(tool.Binary) {
		r.fail("Tool.Binary %s is not an absolute path", tool.Binary)
		return r
	}
	switch name {
	case CaseVersion:
		checkVersion(&r, tool, tmp)
	case CaseStatus:
		checkStatus(&r, tool, tmp)
	case CaseSetup:
		checkSetup(&r, tool, tmp)
	case CaseSystem:
		checkSystem(&r, tool, tmp)
	default:
		r.fail("no case %s", name)
	}
	return r
}

// output is the result of one command of the tool.
type output struct {
	stdout, stderr []byte
	code           int
}

func (o output) String() string {
	return fmt.Sprintf("exit code %d, stderr: %s", o.code, bytes.TrimSpace(o.stderr))
}

// run runs the tool with args, in the environment env and with the prefix
// argv of a sandbox, such as the network denial. An error means that the
// command could not run or did not end in time.
func run(tool Tool, prefix []string, env []string, args ...string) (output, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	argv := append(slices.Clone(prefix), tool.Binary)
	argv = append(argv, args...)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = env
	cmd.Dir = "/"
	if runtime.GOOS == "windows" {
		cmd.Dir = ""
	}
	cmd.WaitDelay = waitDelay
	stopGroupOnCancel(cmd)
	stdout, stderr := &capped{limit: toolcontract.MaxOutputSize}, &capped{limit: maxStderr}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	out := output{stdout: stdout.buf.Bytes(), stderr: stderr.buf.Bytes()}
	// The tool ended, so the deadline does not stop the group. The child
	// that holds the output must not outlive the case, whatever else the
	// command did wrong.
	// Go reports a held pipe as ErrWaitDelay only after an exit with 0. A
	// tool that exits with another code reports an ExitError, and its child
	// can hold the pipe too.
	var stopErr error
	var exitErr *exec.ExitError
	if errors.Is(err, exec.ErrWaitDelay) || errors.As(err, &exitErr) {
		stopErr = stopGroup(cmd)
	}
	name := strings.Join(args, " ")
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		err = fmt.Errorf("%s did not end in %s", name, commandTimeout)
	case stdout.over:
		err = fmt.Errorf("%s wrote more than %d bytes to stdout", name, toolcontract.MaxOutputSize)
	case stderr.over:
		err = fmt.Errorf("%s wrote more than %d bytes to stderr", name, maxStderr)
	case errors.Is(err, exec.ErrWaitDelay):
		err = fmt.Errorf("%s left a process that holds stdout or stderr open", name)
	case errors.As(err, &exit):
		out.code, err = exit.ExitCode(), nil
	case err != nil:
		err = fmt.Errorf("cannot run %s: %w", name, err)
	}
	return out, errors.Join(err, stopErr)
}

// userEnv is the environment of a command of the user, with a home folder
// of its own.
type userEnv struct {
	home, state, cache, config, roaming, local string
	// macCaches and macSupport are the folders that os.UserCacheDir and
	// os.UserConfigDir give on macOS, where no XDG variable moves them.
	macCaches, macSupport string
}

func newUserEnv(tmp string) (userEnv, error) {
	u := userEnv{home: filepath.Join(tmp, "home")}
	u.state = filepath.Join(u.home, ".local", "state")
	u.cache = filepath.Join(u.home, ".cache")
	u.config = filepath.Join(u.home, ".config")
	u.roaming = filepath.Join(u.home, "AppData", "Roaming")
	u.local = filepath.Join(u.home, "AppData", "Local")
	u.macCaches = filepath.Join(u.home, "Library", "Caches")
	u.macSupport = filepath.Join(u.home, "Library", "Application Support")
	// A real home has the folders of each OS already, so a tool that writes
	// into one creates no parent folder outside it.
	for _, d := range []string{u.state, u.cache, u.config, u.roaming, u.local, u.macCaches, u.macSupport} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return u, err
		}
	}
	return u, nil
}

// stateAndCache are the folders where the status command may write. A tool
// finds its state and its cache folder through XDG on Linux, through
// os.UserCacheDir and os.UserConfigDir on macOS, and through LOCALAPPDATA on
// Windows. Each OS gets the same list, so a test on Linux covers the folders
// of macOS too.
func (u userEnv) stateAndCache() []string {
	return []string{u.state, u.cache, u.local, u.macCaches, u.macSupport}
}

func (u userEnv) environ() []string {
	env := []string{
		"HOME=" + u.home,
		"USERPROFILE=" + u.home,
		"XDG_CONFIG_HOME=" + u.config,
		"XDG_STATE_HOME=" + u.state,
		"XDG_CACHE_HOME=" + u.cache,
		"APPDATA=" + u.roaming,
		"LOCALAPPDATA=" + u.local,
		"PATH=" + os.Getenv("PATH"),
	}
	for _, k := range []string{"SYSTEMROOT", "TMPDIR", "TEMP", "TMP"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func checkVersion(r *result, tool Tool, tmp string) {
	u, err := newUserEnv(tmp)
	if err != nil {
		r.fail("%v", err)
		return
	}
	out, err := run(tool, nil, u.environ(), "version", "-o", "json")
	if err != nil {
		r.fail("%v", err)
		return
	}
	if out.code != toolcontract.ExitOK {
		r.fail("version -o json: want exit code 0, got %s", out)
	}
	v, err := toolcontract.DecodeVersion(out.stdout)
	if err != nil {
		r.fail("version -o json: %v", err)
		return
	}
	if v.Tool != tool.Name {
		r.fail("version -o json: want tool %q, got %q", tool.Name, v.Tool)
	}
	c, err := toolcontract.ParseContract(v.Contract)
	switch {
	case err != nil:
		r.fail("version -o json: %v", err)
	case c.Legacy():
		r.fail("version -o json names no contract, so the CLI treats the binary as legacy")
	case !c.Supported():
		r.fail("version -o json: the contract %s is not a major that the CLI supports", c)
	}
}

func checkStatus(r *result, tool Tool, tmp string) {
	deny, why := denyNetwork()
	if deny == nil {
		cannotRun(r, why)
		return
	}
	u, err := newUserEnv(tmp)
	if err != nil {
		r.fail("%v", err)
		return
	}
	before, err := snapshot(u.home)
	if err != nil {
		r.fail("%v", err)
		return
	}
	out, err := run(tool, deny, u.environ(), "status", "-o", "json")
	if err != nil {
		r.fail("%v", err)
		return
	}
	rep, ok := decodeReport(r, "status -o json", tool, out)
	switch {
	case !ok:
	case rep.State == "":
		r.fail("status -o json: the report has no state")
	case out.code != rep.State.ExitCode():
		r.fail("status -o json: the state %s wants exit code %d, got %d", rep.State, rep.State.ExitCode(), out.code)
	}
	after, err := snapshot(u.home)
	if err != nil {
		r.fail("%v", err)
		return
	}
	for _, p := range changedPaths(before, after) {
		if !slices.ContainsFunc(u.stateAndCache(), func(root string) bool { return within(root, p) }) {
			r.fail("status -o json wrote %s, outside the state and the cache folders", p)
		}
	}
}

func checkSetup(r *result, tool Tool, tmp string) {
	u, err := newUserEnv(tmp)
	if err != nil {
		r.fail("%v", err)
		return
	}
	installTwiceThenRemove(r, tool, nil, u.environ(), toolcontract.ScopeUser)
}

// installTwiceThenRemove runs setup install twice and setup remove, with
// extra arguments such as --system. Each command must report ok. Only the
// first install may report not_supported instead: the tool has no such
// action here, so the case skips.
func installTwiceThenRemove(r *result, tool Tool, prefix, env []string, scope toolcontract.Scope, extra ...string) {
	args := func(verb string) []string {
		return append(append([]string{"setup", verb}, extra...), "-o", "json")
	}
	name := func(verb string) string { return strings.Join(args(verb), " ") }

	out, err := run(tool, prefix, env, args("install")...)
	if err != nil {
		r.fail("%v", err)
		return
	}
	first, ok := decodeSetup(r, name("install"), tool, out, toolcontract.ResultOK, toolcontract.ResultNotSupported)
	if !ok {
		return
	}
	if first.Result == toolcontract.ResultNotSupported {
		notSupported(r, name("install"), first)
		return
	}
	files := ownedFiles(r, name("install"), first, scope)
	stamps := stampAll(files)
	for _, f := range files {
		if stamps[f] == missing {
			r.fail("%s names %s in wrote, but it does not exist", name("install"), f)
		}
	}

	out, err = run(tool, prefix, env, args("install")...)
	if err != nil {
		r.fail("%v", err)
		return
	}
	second, ok := decodeSetup(r, name("install")+" (second run)", tool, out, toolcontract.ResultOK)
	if !ok {
		return
	}
	if second.Changed != nil && *second.Changed {
		r.fail("%s (second run): want changed false, got true. A second run with no change must not write", name("install"))
	}
	if again := ownedFiles(r, name("install")+" (second run)", second, scope); !sameSet(files, again) {
		r.fail("%s (second run) names %v in wrote, and the first run names %v. A second run with no change names the same entries",
			name("install"), again, files)
	}
	for _, f := range files {
		if now := stamp(f); now != stamps[f] {
			r.fail("%s (second run) touched %s: %s before, %s after", name("install"), f, stamps[f], now)
		}
	}

	out, err = run(tool, prefix, env, args("remove")...)
	if err != nil {
		r.fail("%v", err)
		return
	}
	if _, ok := decodeSetup(r, name("remove"), tool, out, toolcontract.ResultOK); !ok {
		return
	}
	for _, f := range files {
		if _, err := os.Lstat(f); !errors.Is(err, fs.ErrNotExist) {
			r.fail("%s left %s, which %s wrote", name("remove"), f, name("install"))
		}
	}
}

// decodeReport checks that stdout is one report of the tool.
func decodeReport(r *result, name string, tool Tool, out output) (toolcontract.Report, bool) {
	rep, err := toolcontract.DecodeReport(out.stdout)
	if err != nil {
		r.fail("%s: stdout is not one report: %v (%s)", name, err, out)
		return rep, false
	}
	if rep.Tool != tool.Name {
		r.fail("%s: want tool %q, got %q", name, tool.Name, rep.Tool)
	}
	return rep, true
}

// decodeSetup checks a setup report, its exit code and that its result is
// one of want. A setup in a new home has no reason to fail, so a tool that
// always reports invalid_input or failed must not pass.
func decodeSetup(r *result, name string, tool Tool, out output, want ...toolcontract.Result) (toolcontract.Report, bool) {
	rep, ok := decodeReport(r, name, tool, out)
	if !ok {
		return rep, false
	}
	if rep.Result == "" {
		r.fail("%s: the report has no result", name)
		return rep, false
	}
	if code := rep.Result.ExitCode(); out.code != code {
		r.fail("%s: the result %s wants exit code %d, got %d", name, rep.Result, code, out.code)
	}
	if !slices.Contains(want, rep.Result) {
		r.fail("%s: want the result %s, got %s with the issues %v (%s)", name, joinResults(want), rep.Result, rep.Issues, out)
		return rep, false
	}
	return rep, true
}

func joinResults(rs []toolcontract.Result) string {
	s := make([]string, len(rs))
	for i, res := range rs {
		s[i] = string(res)
	}
	return strings.Join(s, " or ")
}

// notSupported skips a case whose first install reports not_supported. That
// result says that the tool changed nothing, so a report that says it
// changed something fails.
func notSupported(r *result, name string, rep toolcontract.Report) {
	if rep.Changed != nil && *rep.Changed {
		r.fail("%s: the result not_supported changed nothing, so want changed false, got true", name)
	}
	r.skip = name + " reports not_supported: the tool has no such action on this OS or in this scope"
}

// ownedFiles returns the paths of the files that a report names in wrote.
// A setup of the user writes only entries of the user, and a system setup
// only system entries.
func ownedFiles(r *result, name string, rep toolcontract.Report, scope toolcontract.Scope) []string {
	var files []string
	for _, w := range rep.Wrote {
		if w.Scope != "" && w.Scope != scope {
			r.fail("%s names %s with the scope %s", name, w.Path+w.Name, w.Scope)
		}
		if w.Path != "" && (w.Kind == toolcontract.WroteFile || w.Kind == toolcontract.WroteDirectory) {
			files = append(files, w.Path)
		}
	}
	return files
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

// missing is the stamp of a path that does not exist.
const missing = "missing"

// stamp is the content digest, the mode and the time of a path, so a second
// run that writes the same bytes still shows.
func stamp(path string) string {
	info, err := os.Lstat(path)
	if err != nil {
		return missing
	}
	s := fmt.Sprintf("%v %d", info.Mode(), info.ModTime().UnixNano())
	if info.Mode().IsRegular() {
		data, err := os.ReadFile(path)
		if err == nil {
			s += fmt.Sprintf(" %x", sha256.Sum256(data))
		}
	}
	return s
}

func stampAll(paths []string) map[string]string {
	m := map[string]string{}
	for _, p := range paths {
		m[p] = stamp(p)
	}
	return m
}

// snapshot stamps each entry under root, folders too, so a new empty
// folder shows.
func snapshot(root string) (map[string]string, error) {
	m := map[string]string{}
	err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		m[p] = stamp(p)
		return nil
	})
	return m, err
}

func changedPaths(before, after map[string]string) []string {
	var out []string
	for p, s := range after {
		if before[p] != s {
			out = append(out, p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
