package endpointsync

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/safedep/dry/cloud/internal/managedpath"
	"github.com/safedep/dry/environment"
	"github.com/safedep/dry/log"
	"github.com/safedep/dry/safefile"
	"github.com/safedep/dry/systemtrust"
)

// EndpointIDEnvVar names the variable that names the endpoint for every
// SafeDep tool in a process tree. One runner, VDI or sandbox script sets it
// once, and pmg, vet and the other tools check in as one endpoint.
const EndpointIDEnvVar = "SAFEDEP_ENDPOINT_ID"

// ErrInvalidEndpointID is returned for an endpoint id that is empty, holds
// white space or a control character, is not valid UTF-8, or is longer than
// SafeDep Cloud accepts.
var ErrInvalidEndpointID = errors.New("endpointsync: invalid endpoint id")

// EndpointIDSource says where an endpoint id comes from. A status report and
// a check-in show it, so that a person can find the setting to change. An id
// from a host has the environment.HostKind of the host as its source, also
// for a host that a tool detects.
type EndpointIDSource string

const (
	// EndpointIDSourceTool is the tool's own id: a flag, a tool variable or
	// a tool config key.
	EndpointIDSourceTool EndpointIDSource = "tool"
	// EndpointIDSourceVariable is SAFEDEP_ENDPOINT_ID.
	EndpointIDSourceVariable EndpointIDSource = "variable"
	// EndpointIDSourceCI is a CI host, such as "gh:<repository>" on a hosted
	// GitHub runner.
	EndpointIDSourceCI = EndpointIDSource(environment.HostKindCI)
	// EndpointIDSourceKubernetes is a Kubernetes host, with the id
	// "k8s:<cluster>/<namespace>/<workload>".
	EndpointIDSourceKubernetes = EndpointIDSource(environment.HostKindKubernetes)
	// EndpointIDSourceFile is the endpoint id file of a managed endpoint.
	EndpointIDSourceFile EndpointIDSource = "file"
	// EndpointIDSourceMachine is the machine id of the host. It is the
	// environment.Machine host, which is the last host of every environment.
	EndpointIDSourceMachine = EndpointIDSource(environment.HostKindMachine)
)

// ResolvedEndpointID is the endpoint id of a process and its source. With
// the source EndpointIDSourceMachine, ID is empty: the endpoint is the host,
// and WithEndpointID("") keeps the host name and the machine id.
type ResolvedEndpointID struct {
	ID     string
	Source EndpointIDSource
}

// maxEndpointIDLength is the max_len of EndpointIdentity.identifier in the
// SafeDep API. A longer id fails each sync and check-in.
const maxEndpointIDLength = 200

// maxManagedEndpointIDFileSize limits the read of the endpoint id file.
const maxManagedEndpointIDFileSize = 4096

// ValidateEndpointID returns an error that wraps ErrInvalidEndpointID when
// id is empty, holds white space, a control character or a format character
// (Unicode category Cf, such as a byte order mark or a zero width space), is
// not valid UTF-8, or is longer than 200 characters. A value with a trailing
// new line, a space or an invisible character usually comes from a script or
// an editor. Each such value would name a different endpoint from the one
// that the operator meant, and a person cannot see the difference.
func ValidateEndpointID(id string) error {
	switch {
	case id == "":
		return fmt.Errorf("%w: it is empty", ErrInvalidEndpointID)
	case !utf8.ValidString(id):
		return fmt.Errorf("%w: it is not valid UTF-8", ErrInvalidEndpointID)
	case utf8.RuneCountInString(id) > maxEndpointIDLength:
		return fmt.Errorf("%w: it is longer than %d characters", ErrInvalidEndpointID, maxEndpointIDLength)
	case strings.IndexFunc(id, invisibleRune) >= 0:
		return fmt.Errorf("%w: %q holds white space, a control character or a format character", ErrInvalidEndpointID, id)
	}
	return nil
}

func invisibleRune(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
}

// utf8BOM is the byte order mark that some Windows tools write at the start
// of a UTF-8 file, such as Set-Content -Encoding UTF8 of PowerShell 5.1.
const utf8BOM = "\ufeff"

// ResolveEndpointID returns the endpoint id of a SafeDep tool on an endpoint
// that has no daemon: in user mode, with no cloud link, and in a container
// image. Every tool on one endpoint must send the same id, so each tool calls
// this function with the result of environment.Detect. The order is:
//
//  1. toolID, the tool's own id from its flag, variable or config key.
//  2. SAFEDEP_ENDPOINT_ID.
//  3. the first host of env whose EndpointID is not empty, such as
//     "gh:<repository>" on a GitHub-hosted runner, or
//     "k8s:<cluster>/<namespace>/<workload>" in a Kubernetes Pod.
//  4. the machine id of the host, with an empty ID. The last host of env is
//     always the environment.Machine, whose EndpointID is empty.
//
// A nil env is the Machine alone.
//
// Under a workload credential, SafeDep Cloud replaces the endpoint of each
// request with the endpoint of the credential. A tool resolves its id the
// same way, and needs no rule for the workload.
//
// toolID is used as given, because a tool already stores its endpoints under
// that value.
//
// An empty SAFEDEP_ENDPOINT_ID is the same as an unset one, and the next
// step applies. A CI file such as "SAFEDEP_ENDPOINT_ID: ${{ vars.X }}" sets
// it to empty when the CI variable has no value, and that must not stop the
// check-in of every tool. A value that is not empty must pass
// ValidateEndpointID. An invalid value is an error and not a skip. A fall
// back to the machine id would merge the machines of a pool that share a
// cloned machine id, which is the case that the variable is for.
//
// A host id that fails ValidateEndpointID is an error for the same reason. A
// long KUBE_CLUSTER_NAME, namespace and workload name can make a Kubernetes
// id longer than SafeDep Cloud accepts.
//
// WithoutEndpointIDVariable skips step 2.
func ResolveEndpointID(toolID string, env *environment.Environment, opts ...ResolveEndpointIDOption) (ResolvedEndpointID, error) {
	var cfg resolveEndpointIDConfig
	for _, opt := range opts {
		opt(&cfg)
	}

	if toolID != "" {
		return ResolvedEndpointID{ID: toolID, Source: EndpointIDSourceTool}, nil
	}

	if !cfg.withoutVariable {
		id, set := os.LookupEnv(EndpointIDEnvVar)
		if set && id == "" {
			log.Debugf("endpointsync: %s is empty, so the next source applies", EndpointIDEnvVar)
		}
		if id != "" {
			if err := ValidateEndpointID(id); err != nil {
				return ResolvedEndpointID{}, fmt.Errorf("%s: %w. Set it to the name of the endpoint, or unset it", EndpointIDEnvVar, err)
			}
			return ResolvedEndpointID{ID: id, Source: EndpointIDSourceVariable}, nil
		}
	}

	for _, host := range env.Hosts() {
		id := host.EndpointID()
		if id == "" {
			continue
		}
		if err := ValidateEndpointID(id); err != nil {
			return ResolvedEndpointID{}, fmt.Errorf("%s endpoint id %q: %w. Set %s to the name of the endpoint",
				host.Kind(), id, err, EndpointIDEnvVar)
		}
		return ResolvedEndpointID{ID: id, Source: EndpointIDSource(host.Kind())}, nil
	}

	return ResolvedEndpointID{Source: EndpointIDSourceMachine}, nil
}

// ResolveEndpointIDOption changes how ResolveEndpointID finds the id.
type ResolveEndpointIDOption func(*resolveEndpointIDConfig)

type resolveEndpointIDConfig struct {
	withoutVariable bool
}

// WithoutEndpointIDVariable makes ResolveEndpointID skip SAFEDEP_ENDPOINT_ID,
// also when its value is invalid. The hosts of the environment and the
// machine id apply as before. A tool sets it when an administrator locks
// its config: the user sets the variable, and a user value must not move
// the endpoint.
func WithoutEndpointIDVariable() ResolveEndpointIDOption {
	return func(c *resolveEndpointIDConfig) {
		c.withoutVariable = true
	}
}

// ResolveManagedEndpointID returns the endpoint id of a managed endpoint,
// for the daemon, which is the only process that checks in there. It reads
// the endpoint id file, then falls back to the machine id. It reads no
// variable and takes no tool id, so a user cannot move the endpoint or merge
// it with another.
//
// The resolver removes one leading UTF-8 byte order mark and trims white
// space from the value of the file. The value must then pass
// ValidateEndpointID. A file that exists but is invalid or cannot be read is
// an error, not a fall back to the machine id. The file names a machine of a
// pool whose machines share a cloned machine id, and the machine id would
// merge that pool into one endpoint.
//
// A file that is present must pass systemtrust.RequireManagedFile: a system
// account owns the file and the two folders above it, no other account can
// write the file or its folder, and no other account can replace the folder. Otherwise the resolver returns an error that wraps the
// error of the check and names the fix, and never an id. On Windows any
// standard user can create %ProgramData%\safedep\endpoint-id, and a planted
// id moves the endpoint of every account of the machine.
//
// On Windows, a ProgramData folder that the shell does not give is an error
// too. A guess at the folder can read a file that a user controls.
func ResolveManagedEndpointID() (ResolvedEndpointID, error) {
	path, err := managedEndpointIDPath()
	if err != nil {
		return ResolvedEndpointID{}, fmt.Errorf("endpointsync: failed to find the endpoint id file: %w", err)
	}

	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return ResolvedEndpointID{Source: EndpointIDSourceMachine}, nil
	}
	if err := requireManagedFile(path); err != nil {
		return ResolvedEndpointID{}, fmt.Errorf("endpointsync: the endpoint id file %s does not apply: %w. %s",
			path, err, systemtrust.Remedy(path, err))
	}

	data, err := readManagedEndpointIDFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ResolvedEndpointID{Source: EndpointIDSourceMachine}, nil
	}
	if err != nil {
		return ResolvedEndpointID{}, fmt.Errorf("endpointsync: failed to read %s: %w", path, err)
	}

	id := strings.TrimSpace(strings.TrimPrefix(string(data), utf8BOM))
	if err := ValidateEndpointID(id); err != nil {
		return ResolvedEndpointID{}, fmt.Errorf("%s: %w", path, err)
	}
	return ResolvedEndpointID{ID: id, Source: EndpointIDSourceFile}, nil
}

// ManagedEndpointIDFilePath returns the path of the endpoint id file of a
// managed endpoint, next to the shared managed file:
//   - Linux: /etc/safedep/endpoint-id
//   - macOS: /Library/Application Support/safedep/endpoint-id
//   - Windows: %ProgramData%\safedep\endpoint-id, from the shell and not
//     from the variable
//
// It returns an empty path when the shell does not give the ProgramData
// folder on Windows.
func ManagedEndpointIDFilePath() string {
	path, err := managedEndpointIDPath()
	if err != nil {
		log.Warnf("endpointsync: %v", err)
		return ""
	}
	return path
}

// requireManagedFile is a variable so that tests can accept a file that the
// test owns.
var requireManagedFile = systemtrust.RequireManagedFile

// managedEndpointIDPath is a variable so that tests can use a temp file.
var managedEndpointIDPath = func() (string, error) {
	dir, err := managedpath.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "endpoint-id"), nil
}

// readManagedEndpointIDFile reads a regular file and refuses a symlink, as
// the other root-owned files of dry do.
func readManagedEndpointIDFile(path string) ([]byte, error) {
	f, _, err := safefile.OpenRegular(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxManagedEndpointIDFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxManagedEndpointIDFileSize {
		return nil, fmt.Errorf("%w: the file is larger than %d bytes", ErrInvalidEndpointID, maxManagedEndpointIDFileSize)
	}
	return data, nil
}
