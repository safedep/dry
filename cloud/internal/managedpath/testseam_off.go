//go:build !safedep_testseam

package managedpath

// testSeamDir is the test seam of a release build. It never gives a folder,
// and it reads no variable, so nothing can move the managed sources.
func testSeamDir() (string, bool) { return "", false }
