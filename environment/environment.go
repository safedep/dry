// Package environment detects where a SafeDep tool runs: the host that it
// runs on, such as a CI runner or a Kubernetes Pod, and the AI agent that
// started it, such as Claude Code.
//
// Every SafeDep tool reads the same signals in the same way, so that pmg, vet
// and the other tools on one machine agree on the environment and on the
// endpoint id that it gives. A tool calls Detect once and reads the result:
//
//	env := environment.Detect()
//	if ci, ok := env.CI(); ok {
//		log.Infof("Running in %s for %s", ci.Provider, ci.Repository)
//	}
//
// On a laptop, a desktop or a server that is no known host, Detect finds no
// host, and the endpoint id falls back to the machine id.
//
// A tool can add a host or an agent that dry does not know with
// WithHostDetectors and WithAgentDetectors. The detectors of the tool run
// before the built-in detectors.
//
// The package reads the process environment, the host name and local files,
// and makes no network call. It imports no SafeDep API type:
// cloud/endpointsync maps the result to the messages of the API.
package environment

import "slices"

// HostKind names a kind of host. It is also the source of an endpoint id
// that comes from a host, so a status report can show it. A tool must not
// use a source name of cloud/endpointsync for its host: "tool", "variable",
// "file" or "machine".
type HostKind string

const (
	// HostKindCI is a CI runner.
	HostKindCI HostKind = "ci"
	// HostKindKubernetes is a Kubernetes Pod.
	HostKindKubernetes HostKind = "kubernetes"
)

// Host is a place that a tool runs on, with the endpoint id convention of
// that place.
type Host interface {
	// Kind returns the kind of the host.
	Kind() HostKind

	// EndpointID returns the endpoint id that every tool on the host uses,
	// or empty when the host has no stable name. An empty id lets the next
	// host or the machine id apply.
	EndpointID() string
}

// HostDetector finds a host. It returns nil and false when the process does
// not run on that host.
type HostDetector interface {
	DetectHost() (Host, bool)
}

// AgentName names an AI agent. The values are the agent names of the
// SafeDep API.
type AgentName string

// AgentClaudeCode is Claude Code.
const AgentClaudeCode AgentName = "claude-code"

// Agent is the AI agent that started the process.
type Agent struct {
	Name AgentName
	// SessionID is the session of the agent, or empty when the agent does
	// not expose it.
	SessionID string
}

// AgentDetector finds an agent. It returns false when the agent did not
// start the process. Detect skips an agent with no name.
type AgentDetector interface {
	DetectAgent() (Agent, bool)
}

// Environment is the result of Detect. An Environment with no host is a plain
// machine. A nil *Environment is an environment with no host and no agent,
// for a tool that does not detect.
type Environment struct {
	hosts []Host
	agent *Agent
}

// Option configures Detect.
type Option func(*config)

type config struct {
	hostDetectors  []HostDetector
	agentDetectors []AgentDetector
}

// WithHostDetectors adds host detectors that run before the built-in ones.
func WithHostDetectors(d ...HostDetector) Option {
	return func(c *config) {
		c.hostDetectors = append(c.hostDetectors, d...)
	}
}

// WithAgentDetectors adds agent detectors that run before the built-in ones.
func WithAgentDetectors(d ...AgentDetector) Option {
	return func(c *config) {
		c.agentDetectors = append(c.agentDetectors, d...)
	}
}

// Detect runs each host detector and keeps every host that it finds, in this
// order: the detectors of the tool, the CI providers, Kubernetes. A CI job
// can run in a Kubernetes Pod, and both hosts are then in the result.
//
// Detect keeps the first agent that it finds: the detectors of the tool,
// then Claude Code. One process has one agent.
func Detect(opts ...Option) *Environment {
	c := config{}
	for _, opt := range opts {
		opt(&c)
	}

	hostDetectors := append(append([]HostDetector{}, c.hostDetectors...), builtinHostDetectors()...)
	agentDetectors := append(append([]AgentDetector{}, c.agentDetectors...), builtinAgentDetectors()...)

	env := &Environment{}
	for _, d := range hostDetectors {
		if h, ok := d.DetectHost(); ok && h != nil {
			env.hosts = append(env.hosts, h)
		}
	}
	for _, d := range agentDetectors {
		if a, ok := d.DetectAgent(); ok && a.Name != "" {
			env.agent = &a
			break
		}
	}
	return env
}

func builtinHostDetectors() []HostDetector {
	return []HostDetector{ciDetector{}, kubernetesDetector{}}
}

func builtinAgentDetectors() []AgentDetector {
	return []AgentDetector{claudeCodeDetector{}}
}

// Hosts returns a copy of the hosts in the order that Detect found them.
func (e *Environment) Hosts() []Host {
	if e == nil {
		return nil
	}
	return slices.Clone(e.hosts)
}

// CI returns the first CI host. A tool detector can return a CI or a *CI.
func (e *Environment) CI() (CI, bool) {
	return firstHost[CI](e)
}

// Kubernetes returns the first Kubernetes host. A tool detector can return a
// Kubernetes or a *Kubernetes.
func (e *Environment) Kubernetes() (Kubernetes, bool) {
	return firstHost[Kubernetes](e)
}

// Agent returns the agent that started the process.
func (e *Environment) Agent() (Agent, bool) {
	if e == nil || e.agent == nil {
		return Agent{}, false
	}
	return *e.agent, true
}

func firstHost[T Host](e *Environment) (T, bool) {
	for _, h := range e.Hosts() {
		switch v := any(h).(type) {
		case T:
			return v, true
		case *T:
			if v != nil {
				return *v, true
			}
		}
	}
	var zero T
	return zero, false
}
