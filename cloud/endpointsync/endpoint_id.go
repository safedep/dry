package endpointsync

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/safedep/dry/cloud/internal/cachefile"
	"github.com/safedep/dry/log"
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
// a check-in show it, so that a person can find the setting to change.
type EndpointIDSource string

const (
	// EndpointIDSourceWorkload is the id that SafeDep Cloud gives the
	// workload credential of a CI job.
	EndpointIDSourceWorkload EndpointIDSource = "workload"
	// EndpointIDSourceTool is the tool's own id: a flag, a tool variable or
	// a tool config key.
	EndpointIDSourceTool EndpointIDSource = "tool"
	// EndpointIDSourceEnvironment is SAFEDEP_ENDPOINT_ID.
	EndpointIDSourceEnvironment EndpointIDSource = "environment"
	// EndpointIDSourceCI is "gh:<repository>" on a hosted CI runner.
	EndpointIDSourceCI EndpointIDSource = "ci"
	// EndpointIDSourceKubernetes is "k8s:<cluster>/<namespace>/<workload>".
	EndpointIDSourceKubernetes EndpointIDSource = "kubernetes"
	// EndpointIDSourceFile is the endpoint id file of a managed endpoint.
	EndpointIDSourceFile EndpointIDSource = "file"
	// EndpointIDSourceMachine is the machine id of the host.
	EndpointIDSourceMachine EndpointIDSource = "machine"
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

// EndpointIDOption configures ResolveEndpointID.
type EndpointIDOption func(*endpointIDConfig)

type endpointIDConfig struct {
	workload bool
}

// WithWorkloadCredential tells ResolveEndpointID that the process syncs with
// a workload credential. SafeDep Cloud then fixes the endpoint id to
// "gh:<repository>" of the job and refuses each other id, so the tool's own
// id and SAFEDEP_ENDPOINT_ID have no effect.
func WithWorkloadCredential() EndpointIDOption {
	return func(c *endpointIDConfig) { c.workload = true }
}

// ResolveEndpointID returns the endpoint id of a SafeDep tool on an endpoint
// that has no daemon: in user mode, with no cloud link, and in a container
// image. Every tool on one endpoint must send the same id, so each tool calls
// this function. The order is:
//
//  1. the workload id "gh:<repository>", with WithWorkloadCredential only.
//  2. toolID, the tool's own id from its flag, variable or config key.
//  3. SAFEDEP_ENDPOINT_ID.
//  4. "gh:<repository>" on a GitHub-hosted runner.
//  5. "k8s:<cluster>/<namespace>/<workload>" in a Kubernetes Pod.
//  6. the machine id of the host, with an empty ID.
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
// A Kubernetes id that fails ValidateEndpointID is an error for the same
// reason. A long KUBE_CLUSTER_NAME, namespace and workload name can make it
// longer than SafeDep Cloud accepts.
func ResolveEndpointID(toolID string, opts ...EndpointIDOption) (ResolvedEndpointID, error) {
	var cfg endpointIDConfig
	for _, opt := range opts {
		opt(&cfg)
	}

	if cfg.workload {
		return workloadEndpointID(toolID)
	}

	if toolID != "" {
		return ResolvedEndpointID{ID: toolID, Source: EndpointIDSourceTool}, nil
	}

	id, set := os.LookupEnv(EndpointIDEnvVar)
	if set && id == "" {
		log.Debugf("endpointsync: %s is empty, so the next source applies", EndpointIDEnvVar)
	}
	if id != "" {
		if err := ValidateEndpointID(id); err != nil {
			return ResolvedEndpointID{}, fmt.Errorf("%s: %w. Set it to the name of the endpoint, or unset it", EndpointIDEnvVar, err)
		}
		return ResolvedEndpointID{ID: id, Source: EndpointIDSourceEnvironment}, nil
	}

	if id := hostedCIEndpointID(); id != "" {
		return ResolvedEndpointID{ID: id, Source: EndpointIDSourceCI}, nil
	}

	if id := DetectKubernetesContext().EndpointID(); id != "" {
		if err := ValidateEndpointID(id); err != nil {
			return ResolvedEndpointID{}, fmt.Errorf("kubernetes endpoint id %q: %w. "+
				"Change KUBE_CLUSTER_NAME, or set %s", id, err, EndpointIDEnvVar)
		}
		return ResolvedEndpointID{ID: id, Source: EndpointIDSourceKubernetes}, nil
	}

	return ResolvedEndpointID{Source: EndpointIDSourceMachine}, nil
}

// workloadEndpointID returns the id that SafeDep Cloud derives from the job
// of a workload credential. It warns when a configured id differs, because
// the operator expects that id in SafeDep Cloud.
func workloadEndpointID(toolID string) (ResolvedEndpointID, error) {
	repository := os.Getenv("GITHUB_REPOSITORY")
	if repository == "" {
		return ResolvedEndpointID{}, errors.New("endpointsync: GITHUB_REPOSITORY is not set, " +
			"so the endpoint id of the workload credential is not known")
	}
	id := "gh:" + repository

	for _, configured := range []struct{ name, value string }{
		{"the endpoint id of the tool", toolID},
		{EndpointIDEnvVar, os.Getenv(EndpointIDEnvVar)},
	} {
		if configured.value != "" && configured.value != id {
			log.Warnf("endpointsync: the workload credential names the endpoint %s, so %s (%s) has no effect",
				id, configured.name, configured.value)
		}
	}
	return ResolvedEndpointID{ID: id, Source: EndpointIDSourceWorkload}, nil
}

// hostedCIEndpointID returns "gh:<repository>" on a GitHub-hosted runner.
// The machine id of a hosted runner changes on each job, so each job would
// make a new endpoint. A self-hosted runner gets no CI id: it is a
// persistent machine with a stable machine id, and it builds many
// repositories. An ephemeral self-hosted fleet sets SAFEDEP_ENDPOINT_ID.
func hostedCIEndpointID() string {
	if os.Getenv("GITHUB_ACTIONS") == "" || os.Getenv("GITHUB_RUN_ID") == "" {
		return ""
	}
	if !strings.EqualFold(os.Getenv("RUNNER_ENVIRONMENT"), "github-hosted") {
		return ""
	}
	repository := os.Getenv("GITHUB_REPOSITORY")
	if repository == "" {
		return ""
	}
	return "gh:" + repository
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
func ResolveManagedEndpointID() (ResolvedEndpointID, error) {
	path := managedEndpointIDPath()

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
func ManagedEndpointIDFilePath() string {
	return managedEndpointIDPath()
}

// managedEndpointIDPath is a variable so that tests can use a temp file.
var managedEndpointIDPath = managedEndpointIDFile

// readManagedEndpointIDFile reads a regular file and refuses a symlink, as
// the other root-owned files of dry do.
func readManagedEndpointIDFile(path string) ([]byte, error) {
	f, _, err := cachefile.OpenRegular(path)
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
