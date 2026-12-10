package cloud

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	gokeyring "github.com/zalando/go-keyring"
)

// TestMain points every user folder at a temporary folder. The keychain
// resolver and store read the user cloud file, so a cloud.yml in the
// config folder of the developer would change the result of a test.
//
// It also puts the OS keychain in memory. On macOS the security tool finds
// no login keychain under the temporary HOME and waits for input, so a save
// hangs until the test times out. On a desktop the tests would also write to
// the keychain of the developer. The keychain package tests the real OS
// keychain. On Linux with no D-Bus session bus, dry/keychain still finds no
// keychain and uses the file.
func TestMain(m *testing.M) {
	os.Exit(runIsolated(m))
}

func runIsolated(m *testing.M) int {
	root, err := os.MkdirTemp("", "dry-cloud-test-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "cloud tests: create the user folder: %v\n", err)
		return 1
	}
	defer func() {
		if err := os.RemoveAll(root); err != nil {
			fmt.Fprintf(os.Stderr, "cloud tests: remove the user folder: %v\n", err)
		}
	}()

	for name, dir := range map[string]string{
		"HOME":            "home",
		"XDG_CONFIG_HOME": "config",
		"APPDATA":         "appdata",
		"XDG_STATE_HOME":  "state",
		"LOCALAPPDATA":    "localappdata",
	} {
		if err := os.Setenv(name, filepath.Join(root, dir)); err != nil {
			fmt.Fprintf(os.Stderr, "cloud tests: set %s: %v\n", name, err)
			return 1
		}
	}
	// A shared managed file on the machine of the developer would make
	// ReadKeyStorage ignore the user cloud file.
	managedProbe.Sources = func() ([]string, error) { return []string{filepath.Join(root, "managed", "cloud.yml")}, nil }
	gokeyring.MockInit()
	return m.Run()
}
