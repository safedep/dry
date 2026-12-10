package environment

import (
	"os"
	"strings"
)

// envAgent finds an agent from the variables that the agent sets in the
// environment of each command that it runs. docs/environment.md gives the
// source of each marker.
type envAgent struct {
	name AgentName
	// marked reports whether the agent set its marker.
	marked func() bool
	// sessionVars name the variables that hold the session id, in order. The
	// first variable that is not empty gives the id.
	sessionVars []string
}

func (d envAgent) DetectAgent() (Agent, bool) {
	if !d.marked() {
		return Agent{}, false
	}
	a := Agent{Name: d.name}
	for _, key := range d.sessionVars {
		if id := strings.TrimSpace(os.Getenv(key)); id != "" {
			a.SessionID = id
			break
		}
	}
	return a, true
}

// builtinAgents is the order of the built-in agent detectors. The
// environment does not show which agent started the other, so the order
// decides when two markers are present:
//   - Claude Code is first. SafeDep Cloud already stores claude-code for a
//     Claude Code run, and a marker that the run inherits must not change it.
//   - The agents that run in a terminal come next.
//   - Cursor is last. The Cursor agent starts terminal agents in its agent
//     shell, but a terminal agent does not start the Cursor editor.
var builtinAgents = []envAgent{
	{name: AgentClaudeCode, marked: isValue("CLAUDECODE", "1"), sessionVars: []string{"CLAUDE_CODE_SESSION_ID"}},
	// Codex sets both variables for each shell command. CODEX_SESSION_ID is
	// the root session, which is the root thread. Older releases set only
	// CODEX_THREAD_ID.
	{
		name:        AgentCodex,
		marked:      anySet("CODEX_SESSION_ID", "CODEX_THREAD_ID"),
		sessionVars: []string{"CODEX_SESSION_ID", "CODEX_THREAD_ID"},
	},
	// Gemini CLI gives GEMINI_SESSION_ID only to hooks, not to shell commands.
	{name: AgentGemini, marked: isValue("GEMINI_CLI", "1"), sessionVars: []string{"GEMINI_SESSION_ID"}},
	{name: AgentOpenCode, marked: isOpenCode, sessionVars: []string{"OPENCODE_SESSION_ID"}},
	// pi sets PI_CODING_AGENT on its own process, so a command that a person
	// types in pi also has it. Only the shell tools of the agent get
	// PI_SESSION_ID.
	{
		name:        AgentPiAgent,
		marked:      allOf(isValue("PI_CODING_AGENT", "true"), anySet("PI_SESSION_ID")),
		sessionVars: []string{"PI_SESSION_ID"},
	},
	// OpenClaw sets other values for commands that a person types, such as
	// tui-local. Only exec is the agent.
	{name: AgentOpenClaw, marked: isValue("OPENCLAW_SHELL", "exec")},
	// Command Code exports its scratchpad to shell commands. A session with
	// the scratchpad turned off has no marker. Only hooks get the session id.
	{name: AgentCommandCode, marked: anySet("COMMANDCODE_SCRATCHPAD"), sessionVars: []string{"COMMANDCODE_SESSION_ID"}},
	// Devin sets AI_AGENT=devin_<version>_agent only when no other agent set
	// AI_AGENT before it.
	{name: AgentDevin, marked: isDevin},
	{name: AgentCursor, marked: anySet("CURSOR_AGENT")},
}

func isValue(key, value string) func() bool {
	return func() bool { return os.Getenv(key) == value }
}

func allOf(checks ...func() bool) func() bool {
	return func() bool {
		for _, check := range checks {
			if !check() {
				return false
			}
		}
		return true
	}
}

func anySet(keys ...string) func() bool {
	return func() bool {
		for _, key := range keys {
			if strings.TrimSpace(os.Getenv(key)) != "" {
				return true
			}
		}
		return false
	}
}

// isOpenCode needs the session id with the marker. Some releases set
// OPENCODE=1 on the whole process, and the app terminal of a person then has
// it too. Only the shell tool of the agent gets OPENCODE_SESSION_ID. Kilo
// Code is a fork of OpenCode that also sets OPENCODE=1, and KILO_PID tells
// it apart.
func isOpenCode() bool {
	return os.Getenv("OPENCODE") == "1" &&
		strings.TrimSpace(os.Getenv("OPENCODE_SESSION_ID")) != "" &&
		os.Getenv("KILO_PID") == ""
}

func isDevin() bool {
	v := os.Getenv("AI_AGENT")
	return strings.HasPrefix(v, "devin_") && strings.HasSuffix(v, "_agent")
}
