package harness

import (
	"fmt"
	"os/exec"
)

const Claude = "claude"

// ClaudeCommand runs Claude Code interactively in bypass-permissions mode (the
// box holds no infrastructure write credentials) with hopper's hooks loaded
// from settingsPath, so nothing in the user's own settings changes. Claude Code
// loads skills from <dir>/.claude/skills for each --add-dir, which is how
// hopper's skills reach the session without touching ~/.claude.
func ClaudeCommand(settingsPath, skillsRoot string) ([]string, error) {
	bin, err := exec.LookPath("claude")
	if err != nil {
		return nil, fmt.Errorf("find claude on PATH: %w", err)
	}
	return []string{bin, "--dangerously-skip-permissions", "--settings", settingsPath, "--add-dir", skillsRoot}, nil
}
