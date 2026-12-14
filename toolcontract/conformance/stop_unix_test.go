//go:build unix

package conformance

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A tool can end while a child still holds stdout. The case fails, and the
// harness must also stop the child, or each run of the suite leaves a
// process behind. A tool that also floods stdout, or that exits with an
// error, fails on that first, and its child must stop too.
func TestRunStopsTheChildOfAToolThatEndsAndLeavesStdoutOpen(t *testing.T) {
	for _, tc := range []struct{ bug, want string }{
		{bug: "version-exits-child-holds-stdout", want: "left a process that holds stdout or stderr open"},
		{bug: "version-floods-exits-child-holds-stdout", want: "wrote more than 4194304 bytes to stdout"},
		{bug: "version-fails-child-holds-stdout", want: "want exit code 0, got exit code 1"},
	} {
		t.Run(tc.bug, func(t *testing.T) {
			tool := buildFakeTool(t, tc.bug, t.TempDir())
			tmp := t.TempDir()

			r := runCase(CaseVersion, tool, tmp)

			require.NotEmpty(t, r.failures)
			assert.Contains(t, r.failures[0], tc.want)
			data, err := os.ReadFile(filepath.Join(tmp, "home", ".local", "state", "child.pid"))
			require.NoError(t, err)
			pid, err := strconv.Atoi(string(data))
			require.NoError(t, err)
			assert.Eventually(t, func() bool { return processGone(pid) }, 5*time.Second, 100*time.Millisecond,
				"the child of the tool still runs")
		})
	}
}

// processGone reports whether pid has ended. A zombie has ended too: its
// parent, the tool, is gone, and only init reaps it.
func processGone(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return true
	}
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}
