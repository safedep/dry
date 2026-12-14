package conformance

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// buildFakeTool builds the fake tool with one broken rule, or a good tool
// for an empty bug.
func buildFakeTool(t *testing.T, bug, systemDir string) Tool {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "faketool")
	// Windows starts only a file with an extension of PATHEXT.
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin,
		"-ldflags", "-X 'main.bug="+bug+"' -X 'main.systemDir="+systemDir+"'",
		"github.com/safedep/dry/toolcontract/conformance/internal/faketool")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return Tool{Binary: bin, Name: "faketool"}
}

// A tool that follows the contract passes every case. If it did not, every
// tool would fail its acceptance suite on a bug of the harness.
// The system folder holds a space, as a temp folder can on macOS and Windows.
func TestRunPassesAToolThatFollowsTheContract(t *testing.T) {
	Run(t, buildFakeTool(t, "", filepath.Join(t.TempDir(), "system dir")))
}

// Each rule of the contract has a tool that breaks it, and the case of the
// rule must fail on that tool. A check that never fails lets a broken tool
// into the suite.
func TestEachCaseFailsOnAToolThatBreaksItsRule(t *testing.T) {
	tests := []struct {
		bug, kase, want string
		root            bool
	}{
		{bug: "version-name", kase: CaseVersion, want: `want tool "faketool", got "othertool"`},
		{bug: "version-legacy", kase: CaseVersion, want: "names no contract"},
		{bug: "status-two-documents", kase: CaseStatus, want: "stdout is not one report"},
		{bug: "status-no-state", kase: CaseStatus, want: "the report has no state"},
		{bug: "status-writes-home", kase: CaseStatus, want: "outside the state and the cache folders"},
		{bug: "status-exit-code", kase: CaseStatus, want: "the state degraded wants exit code 10, got 0"},
		{bug: "status-creates-folder", kase: CaseStatus, want: "outside the state and the cache folders"},
		{bug: "status-floods-stdout", kase: CaseStatus, want: "wrote more than 4194304 bytes to stdout"},
		{bug: "status-floods-stderr", kase: CaseStatus, want: "wrote more than 1048576 bytes to stderr"},
		{bug: "setup-rewrites", kase: CaseSetup, want: "(second run) touched"},
		{bug: "setup-exit-code", kase: CaseSetup, want: "the result partial wants exit code 10, got 0"},
		{bug: "remove-leaves-file", kase: CaseSetup, want: "setup remove -o json left"},
		{bug: "setup-second-wrote-differs", kase: CaseSetup, want: "(second run) names [] in wrote"},
		{bug: "setup-wrote-missing", kase: CaseSetup, want: ".missing in wrote, but it does not exist"},
		{bug: "setup-invalid-input", kase: CaseSetup, want: "want the result ok or not_supported, got invalid_input"},
		{bug: "setup-failed", kase: CaseSetup, want: "want the result ok or not_supported, got failed"},
		{bug: "status-writes-under:AppData/Roaming", kase: CaseStatus, want: "outside the state and the cache folders"},
		{bug: "status-writes-under:Library/Preferences", kase: CaseStatus, want: "outside the state and the cache folders"},
		{bug: "system-path-helper", kase: CaseSystem, want: "/id from PATH", root: true},
		{bug: "setup-rewrites", kase: CaseSystem, want: "(second run) touched", root: true},
		{bug: "setup-invalid-input", kase: CaseSystem, want: "want the result ok or not_supported, got invalid_input", root: true},
	}
	for _, tc := range tests {
		t.Run(tc.bug+"/"+tc.kase, func(t *testing.T) {
			if tc.root && os.Geteuid() != 0 {
				t.Skip("the system case runs as root")
			}
			tool := buildFakeTool(t, tc.bug, t.TempDir())
			r := runCase(tc.kase, tool, t.TempDir())
			if r.skip != "" {
				t.Skip(r.skip)
			}
			require.NotEmpty(t, r.failures)
			assert.Contains(t, strings.Join(r.failures, "\n"), tc.want)
		})
	}
}

// pmg finds its cache with os.UserCacheDir, which is ~/Library/Caches on
// macOS and LOCALAPPDATA on Windows, whatever XDG_CACHE_HOME says. The status
// case must take a write to the state or the cache folder of each OS, or it
// fails a tool that follows the contract.
func TestStatusTakesAWriteToTheStateOrTheCacheFolderOfEachOS(t *testing.T) {
	for _, rel := range []string{".local/state", ".cache", "Library/Caches", "Library/Application Support", "AppData/Local"} {
		t.Run(rel, func(t *testing.T) {
			tool := buildFakeTool(t, "status-writes-under:"+rel, t.TempDir())
			r := runCase(CaseStatus, tool, t.TempDir())
			if r.skip != "" {
				t.Skip(r.skip)
			}
			assert.Empty(t, r.failures)
		})
	}
}

// A tool can have no setup of the user on an OS. It reports not_supported
// and changes nothing. The setup case then skips and says why. It must not
// run the second install and the remove as if the first one was ok.
func TestSetupSkipsAToolThatReportsNotSupported(t *testing.T) {
	tool := buildFakeTool(t, "setup-not-supported", t.TempDir())
	r := runCase(CaseSetup, tool, t.TempDir())
	assert.Empty(t, r.failures)
	assert.Contains(t, r.skip, "setup install -o json reports not_supported")
}

// A tool CI that must run every case sets the strict variable. A case that
// cannot deny the network then fails, so a broken sandbox does not pass in
// silence.
func TestStrictTurnsAMissingNetworkDenialIntoAFailure(t *testing.T) {
	t.Setenv(StrictEnv, "")
	var r result
	cannotRun(&r, "cannot deny the network on plan9")
	assert.Equal(t, "cannot deny the network on plan9", r.skip)
	assert.Empty(t, r.failures)

	t.Setenv(StrictEnv, "1")
	r = result{}
	cannotRun(&r, "cannot deny the network on plan9")
	assert.Empty(t, r.skip)
	require.Len(t, r.failures, 1)
	assert.Contains(t, r.failures[0], StrictEnv+"=1")
}

// A CI job that sets the strict variable must run the system case. If the
// job does not run as root, the case must fail, or the job passes with the
// system setup never checked.
func TestStrictFailsTheSystemCaseAsAnotherAccount(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the system case runs on Linux and macOS")
	}
	orig := geteuid
	t.Cleanup(func() { geteuid = orig })
	geteuid = func() int { return 1000 }
	tool := Tool{Binary: filepath.Join(t.TempDir(), "faketool"), Name: "faketool"}

	for _, tc := range []struct {
		strict   string
		wantSkip bool
	}{{strict: "", wantSkip: true}, {strict: "1", wantSkip: false}} {
		t.Run("strict="+tc.strict, func(t *testing.T) {
			t.Setenv(StrictEnv, tc.strict)
			r := runCase(CaseSystem, tool, t.TempDir())
			if tc.wantSkip {
				assert.Equal(t, "the system case runs as root", r.skip)
				assert.Empty(t, r.failures)
				return
			}
			assert.Empty(t, r.skip)
			require.Len(t, r.failures, 1)
			assert.Contains(t, r.failures[0], "the system case runs as root, and "+StrictEnv+"=1")
		})
	}
}

// A tool can start a child that inherits stdout and then hang. The harness
// must end the case at the deadline, and not wait for the child.
func TestRunEndsACommandWhoseChildHoldsStdout(t *testing.T) {
	tool := buildFakeTool(t, "version-child-holds-stdout", t.TempDir())
	orig := commandTimeout
	t.Cleanup(func() { commandTimeout = orig })
	commandTimeout = time.Second

	// Windows stops only the tool, and the child keeps the file of the tool
	// open until it ends. The folder of the tool can go only after that.
	t.Cleanup(func() {
		deadline := time.Now().Add(30 * time.Second)
		for os.Remove(tool.Binary) != nil && time.Now().Before(deadline) {
			time.Sleep(time.Second)
		}
	})

	start := time.Now()
	r := runCase(CaseVersion, tool, t.TempDir())

	assert.Less(t, time.Since(start), 12*time.Second, "the child sleeps for 15s")
	require.Len(t, r.failures, 1)
	assert.Contains(t, r.failures[0], "did not end in 1s")
}

// Each tool keeps one row of its catalog for each case, so the names are a
// contract with the acceptance suites of the tools.
func TestCaseNamesAreStable(t *testing.T) {
	assert.Equal(t, []string{"version", "status", "setup", "system"}, CaseNames())
}
