package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var ErrClaudeNotSetUp = errors.New("claude would stop at a setup dialog")

func ClaudeSettingsPath() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "settings.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, ".claude", "settings.json"), nil
}

// CheckClaudeSetup reports the one-time dialogs an interactive Claude Code
// would stop at before its prompt: first-run onboarding and the
// bypass-permissions warning. Both are answered once by running claude by hand.
func CheckClaudeSetup(configPath, settingsPath string) error {
	var config struct {
		HasCompletedOnboarding bool `json:"hasCompletedOnboarding"`
	}
	if err := readJSON(configPath, &config); err != nil {
		return err
	}
	var settings struct {
		SkipDangerousModePermissionPrompt bool `json:"skipDangerousModePermissionPrompt"`
	}
	if err := readJSON(settingsPath, &settings); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var missing []string
	if !config.HasCompletedOnboarding {
		missing = append(missing, "onboarding not completed in "+configPath)
	}
	if !settings.SkipDangerousModePermissionPrompt {
		missing = append(missing, "bypass-permissions warning not accepted in "+settingsPath)
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s (run claude --dangerously-skip-permissions once by hand)", ErrClaudeNotSetUp, strings.Join(missing, "; "))
	}
	return nil
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}
