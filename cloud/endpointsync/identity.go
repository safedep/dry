package endpointsync

import (
	"errors"
	"fmt"
	"os"
	"runtime"

	controltowerv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/controltower/v1"
	"github.com/denisbrodbeck/machineid"
	"github.com/safedep/dry/cloud/endpointidentity"
	"github.com/safedep/dry/environment"
	"github.com/safedep/dry/log"
)

// ErrNoMachineID is returned when no endpoint id names the endpoint and the
// host has no machine id, such as a container with no /etc/machine-id. The
// error says to set SAFEDEP_ENDPOINT_ID.
var ErrNoMachineID = errors.New("endpointsync: the host has no machine id")

// protectedMachineID is a variable so that a test can stand in for a host
// with no machine id.
var protectedMachineID = machineid.ProtectedID

// EndpointIdentityResolver resolves the endpoint identity for sync.
type EndpointIdentityResolver interface {
	Resolve() (*controltowerv1.EndpointIdentity, error)
}

// EndpointIdentityOption configures the default identity resolver.
type EndpointIdentityOption func(*defaultEndpointIdentityResolver)

// WithEndpointID sets an operator-provided endpoint identifier.
//
// When set, this value becomes the source of truth for endpoint identity:
// it is used as the human-readable Identifier and the MachineId is derived
// from it via HMAC-SHA256 instead of being read from the host. This yields
// a stable identity across machines, which is required for ephemeral
// environments such as CI/CD runners where the system machine ID changes
// every run.
//
// The provided ID must be unique per logical endpoint unless sharing the
// same backend identity is intentional. If two different hosts or runners
// are configured with the same endpoint ID, they will produce the same
// MachineId and be treated as the same endpoint by the backend.
//
// If not set or empty, the resolver falls back to hostname for the
// Identifier and uses the host's machine ID for MachineId.
func WithEndpointID(id string) EndpointIdentityOption {
	return func(r *defaultEndpointIdentityResolver) {
		r.configuredID = id
	}
}

// NewEndpointIdentityResolver creates a default identity resolver.
func NewEndpointIdentityResolver(opts ...EndpointIdentityOption) EndpointIdentityResolver {
	r := &defaultEndpointIdentityResolver{}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// NewDefaultEndpointIdentityResolver returns the identity resolver of a
// SafeDep tool on an endpoint that has no daemon. Each Resolve resolves the
// endpoint id with ResolveEndpointID(toolID, env), then builds the identity
// with WithEndpointID. Every tool that uses it on one endpoint sends the same
// identity: SAFEDEP_ENDPOINT_ID, a CI job or a Kubernetes Pod names the
// endpoint before the machine id does.
//
// A tool whose config an administrator locks uses ResolveManagedEndpointID
// instead. See ResolveEndpointID.
func NewDefaultEndpointIdentityResolver(toolID string, env *environment.Environment) EndpointIdentityResolver {
	return toolEndpointIdentityResolver{toolID: toolID, env: env}
}

type toolEndpointIdentityResolver struct {
	toolID string
	env    *environment.Environment
}

func (r toolEndpointIdentityResolver) Resolve() (*controltowerv1.EndpointIdentity, error) {
	resolved, err := ResolveEndpointID(r.toolID, r.env)
	if err != nil {
		return nil, err
	}
	return NewEndpointIdentityResolver(WithEndpointID(resolved.ID)).Resolve()
}

type defaultEndpointIdentityResolver struct {
	configuredID string
}

func (r *defaultEndpointIdentityResolver) Resolve() (*controltowerv1.EndpointIdentity, error) {
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "unknown"
	}

	var identifier, machineID string
	if r.configuredID != "" {
		// Operator has taken explicit ownership of identity. Derive a stable
		// MachineId from the configured ID so ephemeral environments (e.g.
		// CI/CD runners) don't churn endpoint records on every run.
		identifier = r.configuredID
		machineID = endpointidentity.MachineID(r.configuredID)
	} else {
		log.Debugf("No endpoint ID configured, using hostname %q", hostname)
		identifier = hostname

		// ProtectedID returns an HMAC-SHA256 hash of the raw machine ID using
		// "safedep" as the app key. Stable per machine, does not expose the
		// raw system UUID.
		mid, err := protectedMachineID(endpointidentity.HMACKey)
		if err != nil {
			return nil, fmt.Errorf("%w (%v). Set %s to the name of the endpoint", ErrNoMachineID, err, EndpointIDEnvVar)
		}
		machineID = mid
	}

	return &controltowerv1.EndpointIdentity{
		Identifier: identifier,
		MachineId:  machineID,
		Metadata: &controltowerv1.EndpointMetadata{
			Hostname: hostname,
			Os:       detectOS(),
			Arch:     detectArch(),
		},
	}, nil
}

func detectOS() controltowerv1.EndpointOS {
	switch runtime.GOOS {
	case "darwin":
		return controltowerv1.EndpointOS_ENDPOINT_OS_DARWIN
	case "linux":
		return controltowerv1.EndpointOS_ENDPOINT_OS_LINUX
	case "windows":
		return controltowerv1.EndpointOS_ENDPOINT_OS_WINDOWS
	default:
		return controltowerv1.EndpointOS_ENDPOINT_OS_UNSPECIFIED
	}
}

func detectArch() controltowerv1.EndpointArch {
	switch runtime.GOARCH {
	case "amd64":
		return controltowerv1.EndpointArch_ENDPOINT_ARCH_AMD64
	case "arm64":
		return controltowerv1.EndpointArch_ENDPOINT_ARCH_ARM64
	case "arm":
		return controltowerv1.EndpointArch_ENDPOINT_ARCH_ARM
	default:
		return controltowerv1.EndpointArch_ENDPOINT_ARCH_UNSPECIFIED
	}
}
