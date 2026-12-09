package harness

import (
	"fmt"
	"os/exec"
	"path/filepath"

	"github.com/column/hopper/skills"
)

const Claude = "claude"

// PrepareClaude writes the settings file every hopper Claude Code session is
// launched with and the skills it loads, both under home, so nothing in the
// user's own Claude Code settings changes.
func PrepareClaude(home, hopperBin string) (Launch, error) {
	l := Launch{
		SettingsPath: filepath.Join(home, "claude-settings.json"),
		SkillsRoot:   filepath.Join(home, "claude"),
	}
	if err := WriteClaudeSettings(l.SettingsPath, hopperBin); err != nil {
		return Launch{}, err
	}
	if err := InstallClaudeSkills(l.SkillsRoot, skills.FS); err != nil {
		return Launch{}, err
	}
	return l, nil
}

func TrustClaude(dir string) error {
	path, err := ClaudeConfigPath()
	if err != nil {
		return err
	}
	return TrustClaudeFolder(path, dir)
}

// ClaudeCommand runs Claude Code interactively in bypass-permissions mode (the
// box holds no infrastructure write credentials) with hopper's hooks loaded
// from the settings file. Claude Code loads skills from <dir>/.claude/skills
// for each --add-dir, which is how hopper's skills reach the session without
// touching ~/.claude.
func ClaudeCommand(l Launch) ([]string, error) {
	command := l.Command
	if len(command) == 0 {
		command = []string{Claude}
	}
	bin, err := exec.LookPath(command[0])
	if err != nil {
		return nil, fmt.Errorf("find %s: %w", command[0], err)
	}
	argv := append([]string{bin}, command[1:]...)
	argv = append(argv, "--dangerously-skip-permissions", "--settings", l.SettingsPath, "--add-dir", l.SkillsRoot)
	if l.Model != "" {
		argv = append(argv, "--model", l.Model)
	}
	if l.ResumeID != "" {
		argv = append(argv, "--resume", l.ResumeID)
	}
	return argv, nil
}
