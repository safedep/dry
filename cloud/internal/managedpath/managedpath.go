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

// UnresolvedSource names the managed source when the machine folder cannot
// be found. Only Windows can fail to find it, so the name is the Windows
// path.
const UnresolvedSource = `%ProgramData%\safedep\cloud.yml`

// machineDir is a variable so that tests can make the lookup fail.
var machineDir = dir

// Dir returns the machine folder of SafeDep:
//   - Linux: /etc/safedep
//   - macOS: /Library/Application Support/safedep
//   - Windows: %ProgramData%\safedep, with the folder from the shell and
//     not from the variable
//
// On Windows it returns an error when the shell does not give the
// ProgramData folder. A guess at the folder can check a path that a user
// controls, so the caller must not guess.
func Dir() (string, error) {
	return machineDir()
}

// Sources returns the paths whose presence makes a managed endpoint, in the
// order of the check. On macOS the profile comes first, because it wins
// over the file. It returns the error of Dir.
func Sources() ([]string, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	shared := filepath.Join(dir, sharedManagedFileName)
	if runtime.GOOS == "darwin" {
		return []string{managedProfilePath, shared, unixSharedManagedFile}, nil
	}
	return []string{shared}, nil
}

// Probe finds the managed source of a machine. Each reader of the managed
// sources keeps one Probe in a variable, so that its tests can replace the
// sources and the stat.
type Probe struct {
	Sources func() ([]string, error)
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
// not turn a managed endpoint into a user machine. When the sources cannot
// be found, the machine also counts as managed, with UnresolvedSource as
// the source.
func (p Probe) Find() (string, bool) {
	paths, err := p.Sources()
	if err != nil {
		warnOnce(UnresolvedSource, err)
		return UnresolvedSource, true
	}
	for _, path := range paths {
		_, err := p.Lstat(path)
		if err == nil {
			return path, true
		}
		if !errors.Is(err, fs.ErrNotExist) {
			warnOnce(path, err)
			return path, true
		}
	}
	return "", false
}

func warnOnce(path string, err error) {
	if _, done := warned.LoadOrStore(path, struct{}{}); !done {
		log.Warnf("cloud: cannot check the managed source %s, so the machine counts as managed: %v", path, err)
	}
}
