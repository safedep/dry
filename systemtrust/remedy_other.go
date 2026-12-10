//go:build !windows

package systemtrust

import (
	"fmt"
	"strings"
)

func systemControlRemedy(path string) string {
	return fmt.Sprintf("Make root the owner of %s and of each directory above it, and remove group and other write. "+
		"For the path that the error names, run `sudo chown root <path>` and `sudo chmod go-w <path>`", shellQuote(path))
}

func readAccessRemedy(path string) string {
	return fmt.Sprintf("Let every account read %s and search each directory above it. "+
		"For example, run `sudo chmod go+r` on the file and `sudo chmod go+x` on each directory", shellQuote(path))
}

// shellQuote quotes path for a POSIX shell, so that a user can copy it into
// a command.
func shellQuote(path string) string {
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}
