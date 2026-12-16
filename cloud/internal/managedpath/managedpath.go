// Package managedpath names the machine files of SafeDep: the managed
// sources and the endpoint id file. The cloud package, cloud/managed and
// cloud/endpointsync read the paths from here, so that every tool checks
// the same files. The package imports no other cloud package, so each of
// them can import it.
//
// A machine file governs every account of the machine. The package trusts
// such a file only when a system account controls it, as
// systemtrust.RequireManagedFile checks. On Windows,
// any standard user can create a file in %ProgramData%, so presence alone
// does not make a managed endpoint.
package managedpath

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"

	"github.com/safedep/dry/log"
	"github.com/safedep/dry/systemtrust"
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

// ErrUntrustedSource is the error for a managed source that is present but
// fails systemtrust.RequireManagedFile. cloud/managed exports it.
var ErrUntrustedSource = errors.New("cloud: the managed source does not apply")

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

// Sources returns the paths of the managed sources, in the order of the
// check. On macOS the profile comes first, because it wins over the file.
// It returns the error of Dir.
//
// A binary built with the tag safedep_testseam can replace the sources with
// one file, cloud.yml in the folder of SAFEDEP_TEST_MANAGED_DIR. A release
// build has no such seam.
func Sources() ([]string, error) {
	if dir, ok := testSeamDir(); ok {
		return []string{filepath.Join(dir, sharedManagedFileName)}, nil
	}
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
// sources, the stat and the check.
type Probe struct {
	Sources                 func() ([]string, error)
	Lstat                   func(path string) (fs.FileInfo, error)
	RequireSystemControlled func(path string) error
}

// DefaultProbe returns the probe of this OS.
func DefaultProbe() Probe {
	return Probe{Sources: Sources, Lstat: os.Lstat, RequireSystemControlled: requireManagedFile}
}

// requireManagedFile is systemtrust.RequireManagedFile, except for the file
// of the test seam. The account that sets the variable of the seam controls
// the test, so a check of the owner adds nothing there. A test cannot pass
// the check without root, because the check wants root to own each folder
// from /. The seam file must still be a regular file, so a link cannot point
// the test at a file outside the seam folder.
func requireManagedFile(path string) error {
	if dir, ok := testSeamDir(); ok && filepath.Dir(path) == filepath.Clean(dir) {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w: the file of the test seam is not a regular file", systemtrust.ErrNotSystemControlled)
		}
		return nil
	}
	return systemtrust.RequireManagedFile(path)
}

// warned holds the paths whose check failed in this process. A tool can
// check the sources many times in one run, and one warning for each path
// is enough.
var warned sync.Map

// Find returns the first managed source that is present, in the order of
// Sources:
//
//   - No source is present: "" and nil.
//   - The first present source passes RequireSystemControlled: its path and
//     nil.
//   - The first present source fails RequireSystemControlled: its path and
//     an error that wraps ErrUntrustedSource and the error of
//     RequireSystemControlled. The error names the path and the fix. Find
//     does not try the next source, because a file that a user can plant
//     must not decide the mode.
//   - The stat of a source fails with an error other than fs.ErrNotExist:
//     the source counts as present, and Find runs RequireSystemControlled on
//     it as above. A stat that the OS refuses must not turn a managed
//     endpoint into a user machine. It must not make a trusted source
//     either: a user can plant a file with a DACL that refuses the stat to
//     other accounts. RequireSystemControlled then usually fails too, and
//     Find returns its error.
//   - The sources cannot be found: UnresolvedSource and nil. There is no
//     path to check, and a guess at the folder must not decide the mode.
func (p Probe) Find() (string, error) {
	paths, err := p.Sources()
	if err != nil {
		warnOnce(UnresolvedSource, fmt.Sprintf("cloud: cannot find the managed source %s, so the machine counts as managed: %v", UnresolvedSource, err))
		return UnresolvedSource, nil
	}
	for _, path := range paths {
		if _, err := p.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := p.RequireSystemControlled(path); err != nil {
			untrusted := fmt.Errorf("%w: %s: %w. %s", ErrUntrustedSource, path, err, systemtrust.Remedy(path, err))
			warnOnce(path, untrusted.Error())
			return path, untrusted
		}
		return path, nil
	}
	return "", nil
}

// PresentAfter returns the sources after source, in the order of Sources,
// that are present. A source whose stat fails with an error other than
// fs.ErrNotExist counts as present, as in Find. It returns nil when source is
// not a source. A caller reports more than one present source as a conflict:
// the first one applies, and the others do not.
func (p Probe) PresentAfter(source string) []string {
	paths, err := p.Sources()
	if err != nil {
		return nil
	}
	i := slices.Index(paths, source)
	if i < 0 {
		return nil
	}
	var present []string
	for _, path := range paths[i+1:] {
		if _, err := p.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			present = append(present, path)
		}
	}
	return present
}

func warnOnce(path, msg string) {
	if _, done := warned.LoadOrStore(path, struct{}{}); !done {
		log.Warnf("%s", msg)
	}
}
