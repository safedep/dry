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
// The last host is always the Machine. On a laptop, a desktop or a server,
// it is the only host, and the endpoint id is the machine id.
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
// that comes from a host, so a status report can show it. A new host type
// of a tool must not use a built-in kind or a source name of
// cloud/endpointsync: "tool", "variable" or "file".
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
// SafeDep API. They are also the agent names of gryph, so that both tools
// send one name for one agent.
type AgentName string

const (
	// AgentClaudeCode is Claude Code.
	AgentClaudeCode AgentName = "claude-code"
	// AgentCursor is the Cursor agent.
	AgentCursor AgentName = "cursor"
	// AgentCodex is OpenAI Codex.
	AgentCodex AgentName = "codex"
	// AgentGemini is Gemini CLI.
	AgentGemini AgentName = "gemini"
	// AgentOpenCode is OpenCode.
	AgentOpenCode AgentName = "opencode"
	// AgentDevin is Devin.
	AgentDevin AgentName = "devin"
	// AgentOpenClaw is OpenClaw.
	AgentOpenClaw AgentName = "openclaw"
	// AgentPiAgent is the pi coding agent.
	AgentPiAgent AgentName = "pi-agent"
	// AgentCommandCode is Command Code.
	AgentCommandCode AgentName = "command-code"
)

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

// Environment is the result of Detect. A nil or zero *Environment, for a
// tool that does not detect, is the Machine alone with no agent.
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
// order: the detectors of the tool, the CI providers, Kubernetes, the
// Machine. A CI job can run in a Kubernetes Pod, and both hosts are then in
// the result. The Machine is always last, so the first host is the most
// specific one. A tool detector must not return a Machine.
//
// Detect keeps the first agent that it finds: the detectors of the tool,
// then the built-in detectors in a fixed order. One process has one agent.
// When an agent starts another agent, the process has the markers of both.
// The built-in order then gives Claude Code first, the other terminal agents
// next and Cursor last (see docs/environment.md).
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
	env.hosts = append(env.hosts, detectMachine())
	for _, d := range agentDetectors {
		if a, ok := d.DetectAgent(); ok && a.Name != "" {
			env.agent = &a
			break
		}
	}
	return env
}

// New returns an environment with the given hosts in order and the Machine
// last, and with no agent. It runs no detector. A test uses it to get the
// same result on a laptop, on a CI runner and in a Kubernetes Pod. New skips
// a nil host. The hosts must not include a Machine.
func New(hosts ...Host) *Environment {
	env := &Environment{}
	for _, h := range hosts {
		if h != nil {
			env.hosts = append(env.hosts, h)
		}
	}
	env.hosts = append(env.hosts, detectMachine())
	return env
}

func builtinHostDetectors() []HostDetector {
	return []HostDetector{ciDetector{}, kubernetesDetector{}}
}

func builtinAgentDetectors() []AgentDetector {
	detectors := make([]AgentDetector, 0, len(builtinAgents))
	for _, a := range builtinAgents {
		detectors = append(detectors, a)
	}
	return detectors
}

// Hosts returns a copy of the hosts in the order that Detect found them. The
// last host is the Machine.
func (e *Environment) Hosts() []Host {
	if e == nil || len(e.hosts) == 0 {
		return []Host{detectMachine()}
	}
	return slices.Clone(e.hosts)
}

// Host returns the most specific host: the first host that Detect found, or
// the Machine when Detect found no other host. It never returns nil.
func (e *Environment) Host() Host {
	return e.Hosts()[0]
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
