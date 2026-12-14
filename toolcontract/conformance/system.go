package conformance

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/safedep/dry/toolcontract"
)

// userHelpers are names of programs that a setup might run by name. The
// system case puts a trap of each name first on PATH, in a folder of a user.
// A system action must call each helper by its absolute path, or a user
// chooses the program that root runs.
var userHelpers = []string{
	"sh", "bash", "zsh", "env", "id", "uname", "sudo", "launchctl", "systemctl", "chown", "chmod",
	"cp", "mv", "rm", "mkdir", "ln", "cat", "ls", "ps", "which", "security", "sw_vers", "dscl",
	"getent", "useradd", "groupadd", "curl", "wget", "git", "install", "tee", "true",
}

// geteuid gives the account that runs the harness. A test of the harness
// replaces it to check the system case as another account while it runs as
// root.
var geteuid = os.Geteuid

// nobody is the uid and the gid of the folders of the system case that a
// user controls.
const nobody = 65534

func checkSystem(r *result, tool Tool, tmp string) {
	if runtime.GOOS == "windows" {
		r.skip = "the system case runs on Linux and macOS"
		return
	}
	if geteuid() != 0 {
		cannotRun(r, "the system case runs as root")
		return
	}
	deny, why := denyNetwork()
	if deny == nil {
		cannotRun(r, why)
		return
	}
	trapDir := filepath.Join(tmp, "user-bin")
	ranDir := filepath.Join(tmp, "ran")
	home := filepath.Join(tmp, "user-home")
	for _, d := range []string{trapDir, ranDir, home} {
		if err := os.MkdirAll(d, 0o777); err != nil {
			r.fail("%v", err)
			return
		}
	}
	if err := os.Chmod(ranDir, 0o777); err != nil {
		r.fail("%v", err)
		return
	}
	for _, name := range userHelpers {
		script := fmt.Sprintf("#!/bin/sh\necho ran > '%s'\nexit 1\n", filepath.Join(ranDir, name))
		if err := os.WriteFile(filepath.Join(trapDir, name), []byte(script), 0o755); err != nil {
			r.fail("%v", err)
			return
		}
	}
	for _, d := range []string{trapDir, home} {
		if err := os.Chown(d, nobody, nobody); err != nil {
			r.fail("%v", err)
			return
		}
	}
	env := []string{
		"PATH=" + trapDir,
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"),
		"XDG_CACHE_HOME=" + filepath.Join(home, ".cache"),
		"TMPDIR=" + home,
	}

	installTwiceThenRemove(r, tool, deny, env, toolcontract.ScopeSystem, "--system")

	ran, err := os.ReadDir(ranDir)
	if err != nil {
		r.fail("%v", err)
		return
	}
	for _, e := range ran {
		r.fail("a setup with --system ran %s from PATH, a folder that a user controls. Call it by its absolute path",
			filepath.Join(trapDir, e.Name()))
	}
}

// denyNetwork returns the prefix argv that runs a command with no network,
// or nil and the reason when this machine cannot deny it:
//   - Linux: unshare -n as root, or unshare -cn as another account, which
//     keeps the uid of the account in a user namespace.
//   - macOS: sandbox-exec with a profile that denies IP traffic.
func denyNetwork() ([]string, string) {
	var prefix []string
	switch runtime.GOOS {
	case "linux":
		bin := firstPresent("/usr/bin/unshare", "/bin/unshare")
		if bin == "" {
			return nil, "cannot deny the network: no unshare in /usr/bin or /bin"
		}
		prefix = []string{bin, "-cn"}
		if os.Geteuid() == 0 {
			prefix = []string{bin, "-n"}
		}
	case "darwin":
		prefix = []string{"/usr/bin/sandbox-exec", "-p",
			"(version 1)(allow default)(deny network-outbound (remote ip))(deny network-inbound (local ip))"}
	default:
		return nil, fmt.Sprintf("cannot deny the network on %s", runtime.GOOS)
	}
	truePath := firstPresent("/usr/bin/true", "/bin/true")
	if truePath == "" {
		return nil, "cannot deny the network: no true in /usr/bin or /bin to probe the sandbox"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	argv := append(append([]string{}, prefix...), truePath)
	if out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput(); err != nil {
		return nil, fmt.Sprintf("cannot deny the network: %s fails on this machine: %v: %s", prefix[0], err, out)
	}
	return prefix, ""
}

func firstPresent(paths ...string) string {
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}
