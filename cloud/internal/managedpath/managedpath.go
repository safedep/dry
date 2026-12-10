// Package managedpath names the machine files of SafeDep: the managed
// sources and the endpoint id file. The cloud package, cloud/managed and
// cloud/endpointsync read the paths from here, so that every tool checks
// the same files. The package imports no other cloud package, so each of
// them can import it.
//
// The package checks that a file is present. It does not check the owner
// of the file or of its folder. The install must make sure that only an
// administrator can write the folder.
package managedpath

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/safedep/dry/log"
)

const (
	sharedManagedFileName = "cloud.yml"

	// managedProfilePath is the managed preferences domain io.safedep.cloud
	// that an MDM profile installs at device scope on macOS. A per-user
	// folder under Managed Preferences is not a device signal, so no reader
	// checks one.
	managedProfilePath = "/Library/Managed Preferences/io.safedep.cloud.plist"

	// unixSharedManagedFile is the shared managed file of Linux. pmg also
	// treats it as managed on macOS. Every tool must do the same, or one
	// tool follows IT while another tool writes user setup on one machine.
	unixSharedManagedFile = "/etc/safedep/cloud.yml"
)

// Dir returns the machine folder of SafeDep:
//   - Linux: /etc/safedep
//   - macOS: /Library/Application Support/safedep
//   - Windows: %ProgramData%\safedep, with the folder from the shell and
//     not from the variable
func Dir() string {
	return dir()
}

// Sources returns the paths whose presence makes a managed endpoint, in the
// order of the check. On macOS the profile comes first, because it wins
// over the file.
func Sources() []string {
	shared := filepath.Join(Dir(), sharedManagedFileName)
	if runtime.GOOS == "darwin" {
		return []string{managedProfilePath, shared, unixSharedManagedFile}
	}
	return []string{shared}
}

// Probe finds the managed source of a machine. Each reader of the managed
// sources keeps one Probe in a variable, so that its tests can replace the
// sources and the stat.
type Probe struct {
	Sources func() []string
	Lstat   func(path string) (fs.FileInfo, error)
}

// DefaultProbe returns the probe of this OS.
func DefaultProbe() Probe {
	return Probe{Sources: Sources, Lstat: os.Lstat}
}

// warned holds the paths whose check failed in this process. A tool can
// check the sources many times in one run, and one warning for each path
// is enough.
var warned sync.Map

// Find returns the first managed source that is present. A source that the
// process cannot check counts as present: a check that the OS refuses must
// not turn a managed endpoint into a user machine.
func (p Probe) Find() (string, bool) {
	for _, path := range p.Sources() {
		_, err := p.Lstat(path)
		if err == nil {
			return path, true
		}
		if !errors.Is(err, fs.ErrNotExist) {
			if _, done := warned.LoadOrStore(path, struct{}{}); !done {
				log.Warnf("cloud: cannot check the managed source %s, so the machine counts as managed: %v", path, err)
			}
			return path, true
		}
	}
	return "", false
}
