//go:build safedep_testseam

package managedpath

import "os"

// testSeamDirEnv names the folder that replaces the folder of the shared
// managed file. Only a binary built with the tag safedep_testseam reads it.
const testSeamDirEnv = "SAFEDEP_TEST_MANAGED_DIR"

// testSeamDir returns the folder of testSeamDirEnv when it is set. A test
// binary uses it to read a fake shared managed file. See
// docs/cloud-managed.md.
func testSeamDir() (string, bool) {
	dir := os.Getenv(testSeamDirEnv)
	return dir, dir != ""
}
