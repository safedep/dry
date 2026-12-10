package environment

import (
	"os"
	"strings"
)

// claudeCodeDetector finds Claude Code. Claude Code sets CLAUDECODE=1 in the
// environment of each command that it runs.
type claudeCodeDetector struct{}

func (claudeCodeDetector) DetectAgent() (Agent, bool) {
	if os.Getenv("CLAUDECODE") != "1" {
		return Agent{}, false
	}
	return Agent{
		Name:      AgentClaudeCode,
		SessionID: strings.TrimSpace(os.Getenv("CLAUDE_CODE_SESSION_ID")),
	}, true
}
