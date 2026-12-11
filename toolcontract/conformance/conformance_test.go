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
		{bug: "system-path-helper", kase: CaseSystem, want: "/id from PATH", root: true},
		{bug: "setup-rewrites", kase: CaseSystem, want: "(second run) touched", root: true},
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

// A tool CI that must run every case sets the strict variable. A case that
// cannot deny the network then fails, so a broken sandbox does not pass in
// silence.
func TestStrictTurnsAMissingNetworkDenialIntoAFailure(t *testing.T) {
	t.Setenv(StrictEnv, "")
	var r result
	noNetworkDenial(&r, "cannot deny the network on plan9")
	assert.Equal(t, "cannot deny the network on plan9", r.skip)
	assert.Empty(t, r.failures)

	t.Setenv(StrictEnv, "1")
	r = result{}
	noNetworkDenial(&r, "cannot deny the network on plan9")
	assert.Empty(t, r.skip)
	require.Len(t, r.failures, 1)
	assert.Contains(t, r.failures[0], StrictEnv+"=1")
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
