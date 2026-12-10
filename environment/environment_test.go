package environment

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clearEnv clears each variable that Detect reads, so that the values of a
// CI runner, a Pod or an agent that runs the test do not leak in.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"GITHUB_ACTIONS", "GITHUB_RUN_ID", "GITHUB_REPOSITORY", "RUNNER_ENVIRONMENT",
		"GITHUB_HEAD_REF", "GITHUB_REF_NAME", "GITHUB_REF", "GITHUB_SHA", "GITHUB_ACTOR",
		"GITHUB_WORKFLOW", "GITHUB_JOB", "GITHUB_RUN_ATTEMPT", "GITHUB_RUN_NUMBER",
		"GITHUB_EVENT_NAME", "GITHUB_SERVER_URL",
		"KUBERNETES_SERVICE_HOST", "KUBE_NAMESPACE", "KUBE_POD_NAME",
		"KUBE_WORKLOAD_NAME", "KUBE_CLUSTER_NAME", "KUBE_WORKLOAD_KIND", "KUBE_POD_UID",
		"CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CURSOR_AGENT", "CODEX_SESSION_ID", "CODEX_THREAD_ID",
		"GEMINI_CLI", "GEMINI_SESSION_ID", "OPENCODE", "OPENCODE_SESSION_ID", "KILO_PID",
		"PI_CODING_AGENT", "PI_SESSION_ID", "OPENCLAW_SHELL", "COMMANDCODE_SCRATCHPAD",
		"COMMANDCODE_SESSION_ID", "AI_AGENT",
	} {
		t.Setenv(key, "")
	}
	setKubernetesNamespaceFile(t, false, "")
	setHostname(t, "", nil)
}

// setKubernetesNamespaceFile points the detector at a temp namespace file,
// or at an absent path when present is false, so that the test does not
// depend on the service account mount of the host.
func setKubernetesNamespaceFile(t *testing.T, present bool, content string) {
	t.Helper()
	orig := kubernetesNamespacePath
	t.Cleanup(func() { kubernetesNamespacePath = orig })
	if !present {
		kubernetesNamespacePath = filepath.Join(t.TempDir(), "absent")
		return
	}
	path := filepath.Join(t.TempDir(), "namespace")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	kubernetesNamespacePath = path
}

func setHostname(t *testing.T, name string, err error) {
	t.Helper()
	orig := hostname
	t.Cleanup(func() { hostname = orig })
	hostname = func() (string, error) { return name, err }
}

func setEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for key, value := range env {
		t.Setenv(key, value)
	}
}

var hostedRunnerEnv = map[string]string{
	"GITHUB_ACTIONS":     "true",
	"GITHUB_RUN_ID":      "12345",
	"GITHUB_REPOSITORY":  "safedep/pmg",
	"RUNNER_ENVIRONMENT": "github-hosted",
}

type fixedHost struct {
	kind HostKind
	id   string
}

func (h fixedHost) Kind() HostKind     { return h.kind }
func (h fixedHost) EndpointID() string { return h.id }

type hostDetectorFunc func() (Host, bool)

func (f hostDetectorFunc) DetectHost() (Host, bool) { return f() }

type agentDetectorFunc func() (Agent, bool)

func (f agentDetectorFunc) DetectAgent() (Agent, bool) { return f() }

// A CI job can run in a Pod. A tool reads both hosts, and the endpoint id
// takes the first host in a fixed order, so every tool must see the same
// order: the tool's detectors, then CI, then Kubernetes, then the machine.
func TestDetectKeepsEveryHostInAFixedOrder(t *testing.T) {
	clearEnv(t)
	setEnv(t, hostedRunnerEnv)
	setEnv(t, map[string]string{"KUBE_NAMESPACE": "runners", "KUBE_WORKLOAD_NAME": "arc"})
	tool := fixedHost{kind: "vdi", id: "vdi:pool-7"}

	env := Detect(WithHostDetectors(
		hostDetectorFunc(func() (Host, bool) { return tool, true }),
		hostDetectorFunc(func() (Host, bool) { return nil, false }),
	))

	hosts := env.Hosts()
	require.Len(t, hosts, 4)
	assert.Equal(t, tool, hosts[0])
	assert.Equal(t, HostKindCI, hosts[1].Kind())
	assert.Equal(t, HostKindKubernetes, hosts[2].Kind())
	assert.Equal(t, HostKindMachine, hosts[3].Kind())
	assert.Equal(t, tool, env.Host())

	ci, ok := env.CI()
	require.True(t, ok)
	assert.Equal(t, "gh:safedep/pmg", ci.EndpointID())
	k, ok := env.Kubernetes()
	require.True(t, ok)
	assert.Equal(t, "k8s:runners/arc", k.EndpointID())
}

// A tool can add a CI provider that dry does not know. The host is a CI host
// for the tool, but it has no id prefix in dry, so it names no endpoint.
func TestDetectFindsTheCIHostOfATool(t *testing.T) {
	clearEnv(t)
	gitlab := CI{Provider: "gitlab-ci", Hosted: true, Repository: "group/project"}

	env := Detect(WithHostDetectors(hostDetectorFunc(func() (Host, bool) { return gitlab, true })))

	ci, ok := env.CI()
	require.True(t, ok)
	assert.Equal(t, gitlab, ci)
	assert.Empty(t, ci.EndpointID())
}

// A tool that does not detect passes a nil environment. It must read as the
// machine alone, not panic, so that Host never returns nil.
func TestANilEnvironmentIsTheMachineAlone(t *testing.T) {
	setHostname(t, "build-7", nil)
	want := Machine{Hostname: "build-7", OS: runtime.GOOS, Arch: runtime.GOARCH}

	for name, env := range map[string]*Environment{"nil": nil, "zero": {}} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, []Host{want}, env.Hosts())
			assert.Equal(t, want, env.Host())
			_, ok := env.CI()
			assert.False(t, ok)
			_, ok = env.Kubernetes()
			assert.False(t, ok)
			_, ok = env.Agent()
			assert.False(t, ok)
		})
	}
}

// A tool test builds the environment it needs with New. Detection must not
// add a host or an agent of the machine that runs the test, or the test
// gives one result on a laptop and another in a CI job or a Pod.
func TestNewKeepsTheGivenHostsAndDetectsNothing(t *testing.T) {
	setEnv(t, map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_RUN_ID": "1", "GITHUB_REPOSITORY": "safedep/pmg",
		"KUBERNETES_SERVICE_HOST": "10.0.0.1", "KUBE_NAMESPACE": "payments", "KUBE_POD_NAME": "checkout-0",
		"CLAUDECODE": "1", "CLAUDE_CODE_SESSION_ID": "session-1",
	})
	setHostname(t, "build-7", nil)
	vdi := fixedHost{kind: "vdi", id: "vdi:pool-7"}
	selfHosted := CI{Provider: CIProviderGitHubActions}

	env := New(vdi, nil, selfHosted)

	machine := Machine{Hostname: "build-7", OS: runtime.GOOS, Arch: runtime.GOARCH}
	assert.Equal(t, []Host{vdi, selfHosted, machine}, env.Hosts())
	_, ok := env.Kubernetes()
	assert.False(t, ok)
	_, ok = env.Agent()
	assert.False(t, ok)
}

// On a laptop, a desktop or a server, the machine is the only host. A tool
// switches on env.Host().Kind() and must get the machine, with the host
// name, the operating system and the architecture.
func TestDetectFindsOnlyTheMachineOutsideAKnownHost(t *testing.T) {
	clearEnv(t)
	setHostname(t, " dev-laptop\n", nil)

	env := Detect()

	want := Machine{Hostname: "dev-laptop", OS: runtime.GOOS, Arch: runtime.GOARCH}
	assert.Equal(t, []Host{want}, env.Hosts())
	assert.Equal(t, want, env.Host())
	assert.Equal(t, HostKindMachine, env.Host().Kind())
	assert.Empty(t, env.Host().EndpointID())
	_, ok := env.Agent()
	assert.False(t, ok)
}

// A machine with no host name is still a machine. The host name is only a
// label, and an error from the operating system must not drop the host.
func TestDetectKeepsTheMachineWhenTheHostNameFails(t *testing.T) {
	clearEnv(t)
	setHostname(t, "", errors.New("no host name"))

	assert.Equal(t, Machine{OS: runtime.GOOS, Arch: runtime.GOARCH}, Detect().Host())
}

// SafeDep Cloud shows the run, the commit and the pull request of each CI
// event. The values must match what pmg sends today, or two tools in one job
// report two different runs.
func TestDetectReadsAGitHubActionsJob(t *testing.T) {
	clearEnv(t)
	setEnv(t, hostedRunnerEnv)
	setEnv(t, map[string]string{
		"GITHUB_HEAD_REF":    "feature",
		"GITHUB_REF_NAME":    "42/merge",
		"GITHUB_REF":         "refs/pull/42/merge",
		"GITHUB_SHA":         "abc123",
		"GITHUB_ACTOR":       "octocat",
		"GITHUB_WORKFLOW":    "CI",
		"GITHUB_JOB":         "test",
		"GITHUB_RUN_ATTEMPT": "2",
	})
	setHostname(t, "runner-3", nil)

	ci, ok := Detect().CI()

	require.True(t, ok)
	assert.Equal(t, CI{
		Provider:   CIProviderGitHubActions,
		Hosted:     true,
		RunID:      "12345",
		Repository: "safedep/pmg",
		Branch:     "feature",
		CommitSHA:  "abc123",
		Actor:      "octocat",
		PRNumber:   "42",
		Metadata: map[string]string{
			"workflow":           "CI",
			"job":                "test",
			"run_attempt":        "2",
			"runner_environment": "github-hosted",
			"hostname":           "runner-3",
		},
	}, ci)
}

func TestDetectReadsTheBranchOfAPush(t *testing.T) {
	clearEnv(t)
	setEnv(t, hostedRunnerEnv)
	setEnv(t, map[string]string{"GITHUB_REF_NAME": "main", "GITHUB_REF": "refs/heads/main"})

	ci, ok := Detect().CI()

	require.True(t, ok)
	assert.Equal(t, "main", ci.Branch)
	assert.Empty(t, ci.PRNumber)
}

// The machine id of a hosted runner changes on each job. Only a hosted
// runner with a repository gets a CI endpoint id. A self-hosted runner is a
// persistent machine that builds many repositories, and keeps its machine id.
func TestCIEndpointID(t *testing.T) {
	cases := []struct {
		name  string
		extra map[string]string
		found bool
		want  string
	}{
		{name: "a hosted runner names the repository", found: true, want: "gh:safedep/pmg"},
		{name: "the runner environment ignores case", extra: map[string]string{"RUNNER_ENVIRONMENT": "GitHub-Hosted"}, found: true, want: "gh:safedep/pmg"},
		{name: "a self-hosted runner names no endpoint", extra: map[string]string{"RUNNER_ENVIRONMENT": "self-hosted"}, found: true},
		{name: "a hosted runner with no repository names no endpoint", extra: map[string]string{"GITHUB_REPOSITORY": ""}, found: true},
		{name: "GitHub Actions with no run id is not CI", extra: map[string]string{"GITHUB_RUN_ID": ""}},
		{name: "a run id with no GITHUB_ACTIONS is not CI", extra: map[string]string{"GITHUB_ACTIONS": ""}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			setEnv(t, hostedRunnerEnv)
			setEnv(t, tc.extra)

			ci, ok := Detect().CI()

			require.Equal(t, tc.found, ok)
			assert.Equal(t, tc.want, ci.EndpointID())
		})
	}
}

// SafeDep Cloud links the events of one agent session. Each agent sets a
// marker in the environment of the commands that it runs, and some also set
// the session id. A wrong marker records a run by a person as an agent run.
func TestDetectFindsEachAgent(t *testing.T) {
	cases := []struct {
		name  string
		env   map[string]string
		found bool
		want  Agent
	}{
		{
			name:  "Claude Code",
			env:   map[string]string{"CLAUDECODE": "1", "CLAUDE_CODE_SESSION_ID": " 5f0c-11 "},
			found: true,
			want:  Agent{Name: AgentClaudeCode, SessionID: "5f0c-11"},
		},
		{
			name:  "Claude Code with no session",
			env:   map[string]string{"CLAUDECODE": "1"},
			found: true,
			want:  Agent{Name: AgentClaudeCode},
		},
		{
			name:  "Cursor",
			env:   map[string]string{"CURSOR_AGENT": "1"},
			found: true,
			want:  Agent{Name: AgentCursor},
		},
		{
			name:  "Codex",
			env:   map[string]string{"CODEX_SESSION_ID": "019a-root", "CODEX_THREAD_ID": "019a-thread"},
			found: true,
			want:  Agent{Name: AgentCodex, SessionID: "019a-root"},
		},
		{
			name:  "Codex with only the thread",
			env:   map[string]string{"CODEX_THREAD_ID": "019a-thread"},
			found: true,
			want:  Agent{Name: AgentCodex, SessionID: "019a-thread"},
		},
		{
			name:  "Gemini CLI",
			env:   map[string]string{"GEMINI_CLI": "1", "GEMINI_SESSION_ID": "g-7"},
			found: true,
			want:  Agent{Name: AgentGemini, SessionID: "g-7"},
		},
		{
			name:  "OpenCode",
			env:   map[string]string{"OPENCODE": "1", "OPENCODE_SESSION_ID": "ses_1"},
			found: true,
			want:  Agent{Name: AgentOpenCode, SessionID: "ses_1"},
		},
		{
			name:  "pi",
			env:   map[string]string{"PI_CODING_AGENT": "true", "PI_SESSION_ID": "pi-3"},
			found: true,
			want:  Agent{Name: AgentPiAgent, SessionID: "pi-3"},
		},
		{
			name:  "OpenClaw",
			env:   map[string]string{"OPENCLAW_SHELL": "exec"},
			found: true,
			want:  Agent{Name: AgentOpenClaw},
		},
		{
			name:  "Command Code",
			env:   map[string]string{"COMMANDCODE_SCRATCHPAD": "/tmp/commandcode-501/app/s-9/scratchpad", "COMMANDCODE_SESSION_ID": "s-9"},
			found: true,
			want:  Agent{Name: AgentCommandCode, SessionID: "s-9"},
		},
		{
			name:  "Devin",
			env:   map[string]string{"AI_AGENT": "devin_2026.11.4_agent"},
			found: true,
			want:  Agent{Name: AgentDevin},
		},
		{name: "no marker"},
		{name: "a session alone is not Claude Code", env: map[string]string{"CLAUDE_CODE_SESSION_ID": "5f0c-11"}},
		{name: "another value is not Claude Code", env: map[string]string{"CLAUDECODE": "0"}},
		{name: "a session alone is not OpenCode", env: map[string]string{"OPENCODE_SESSION_ID": "ses_1"}},
		{
			name:  "Codex with only the session",
			env:   map[string]string{"CODEX_SESSION_ID": "019a-root"},
			found: true,
			want:  Agent{Name: AgentCodex, SessionID: "019a-root"},
		},
		{name: "Kilo Code is not OpenCode", env: map[string]string{"OPENCODE": "1", "OPENCODE_SESSION_ID": "ses_1", "KILO_PID": "4242"}},
		{name: "the OpenCode marker with no session is a terminal of a person", env: map[string]string{"OPENCODE": "1"}},
		{name: "the pi marker with no session is a command that a person types", env: map[string]string{"PI_CODING_AGENT": "true"}},
		{name: "a session alone is not pi", env: map[string]string{"PI_SESSION_ID": "pi-3"}},
		{name: "a Devin value with no agent suffix is not Devin", env: map[string]string{"AI_AGENT": "devin_desktop"}},
		{name: "a command that a person types in OpenClaw", env: map[string]string{"OPENCLAW_SHELL": "tui-local"}},
		{name: "another agent in AI_AGENT is not Devin", env: map[string]string{"AI_AGENT": "amp"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			setEnv(t, tc.env)

			agent, ok := Detect().Agent()

			assert.Equal(t, tc.found, ok)
			assert.Equal(t, tc.want, agent)
		})
	}
}

// An agent can start another agent, and the process then has the markers of
// both. The environment does not show the order, so a fixed order decides.
// A Claude Code run keeps the result that it had before the other agents,
// and the Cursor agent, which starts terminal agents, comes last.
func TestDetectPicksOneAgentWhenTwoMarkersArePresent(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want Agent
	}{
		{
			name: "Claude Code in the Cursor agent shell",
			env:  map[string]string{"CURSOR_AGENT": "1", "CLAUDECODE": "1", "CLAUDE_CODE_SESSION_ID": "c-1"},
			want: Agent{Name: AgentClaudeCode, SessionID: "c-1"},
		},
		{
			name: "Codex in the Cursor agent shell",
			env:  map[string]string{"CURSOR_AGENT": "1", "CODEX_THREAD_ID": "019a-thread"},
			want: Agent{Name: AgentCodex, SessionID: "019a-thread"},
		},
		{
			name: "Claude Code and Codex",
			env:  map[string]string{"CODEX_THREAD_ID": "019a-thread", "CLAUDECODE": "1"},
			want: Agent{Name: AgentClaudeCode},
		},
		{
			name: "two terminal agents give the first in the table",
			env:  map[string]string{"GEMINI_CLI": "1", "GEMINI_SESSION_ID": "g-7", "CODEX_THREAD_ID": "019a-thread"},
			want: Agent{Name: AgentCodex, SessionID: "019a-thread"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			setEnv(t, tc.env)

			agent, ok := Detect().Agent()

			require.True(t, ok)
			assert.Equal(t, tc.want, agent)
		})
	}
}

// One process has one agent. An agent can run another agent's tools, and
// the tool knows best which one started it, so its detector wins.
func TestDetectKeepsTheAgentOfTheToolFirst(t *testing.T) {
	clearEnv(t)
	setEnv(t, map[string]string{"CLAUDECODE": "1"})
	cursor := Agent{Name: "cursor", SessionID: "s-1"}

	agent, ok := Detect(WithAgentDetectors(
		agentDetectorFunc(func() (Agent, bool) { return Agent{}, false }),
		agentDetectorFunc(func() (Agent, bool) { return cursor, true }),
	)).Agent()

	require.True(t, ok)
	assert.Equal(t, cursor, agent)
}

// A tool detector can return a pointer. env.CI() must still find it, or the
// CI job of the tool is missing from each event with no error.
func TestDetectFindsAHostThatAToolReturnsAsAPointer(t *testing.T) {
	clearEnv(t)
	gitlab := &CI{Provider: "gitlab-ci", RunID: "7"}
	pod := &Kubernetes{Namespace: "payments", WorkloadName: "checkout"}

	env := Detect(WithHostDetectors(
		hostDetectorFunc(func() (Host, bool) { return gitlab, true }),
		hostDetectorFunc(func() (Host, bool) { return pod, true }),
	))

	ci, ok := env.CI()
	require.True(t, ok)
	assert.Equal(t, *gitlab, ci)
	k, ok := env.Kubernetes()
	require.True(t, ok)
	assert.Equal(t, *pod, k)
}

// The endpoint id takes the first host. A caller that edits the slice that
// Hosts returns must not change that order for the next caller.
func TestHostsReturnsACopy(t *testing.T) {
	clearEnv(t)
	env := Detect(WithHostDetectors(hostDetectorFunc(func() (Host, bool) {
		return fixedHost{kind: "vdi", id: "vdi:pool-7"}, true
	})))

	env.Hosts()[0] = fixedHost{kind: "vdi", id: "vdi:other"}

	assert.Equal(t, "vdi:pool-7", env.Hosts()[0].EndpointID())
}

// An agent with no name would send an agent context that names no agent.
// The next detector applies.
func TestDetectSkipsAnAgentWithNoName(t *testing.T) {
	clearEnv(t)
	setEnv(t, map[string]string{"CLAUDECODE": "1"})

	agent, ok := Detect(WithAgentDetectors(
		agentDetectorFunc(func() (Agent, bool) { return Agent{SessionID: "s-1"}, true }),
	)).Agent()

	require.True(t, ok)
	assert.Equal(t, Agent{Name: AgentClaudeCode}, agent)
}
