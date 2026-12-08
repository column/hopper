package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func ClaudeConfigPath() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, ".claude.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, ".claude.json"), nil
}

// TrustClaudeFolder marks dir as trusted in Claude Code's config so a session
// launched there does not stop at the folder trust dialog. Other keys in the
// file and in the folder's entry are kept.
func TrustClaudeFolder(configPath, dir string) error {
	lock, err := os.OpenFile(configPath+".hopper-lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open lock for %s: %w", configPath, err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock %s: %w", configPath, err)
	}

	config := map[string]json.RawMessage{}
	perm := os.FileMode(0o600)
	data, err := os.ReadFile(configPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return fmt.Errorf("read %s: %w", configPath, err)
	case len(data) > 0:
		if err := json.Unmarshal(data, &config); err != nil {
			return fmt.Errorf("parse %s: %w", configPath, err)
		}
		if info, err := os.Stat(configPath); err == nil {
			perm = info.Mode().Perm()
		}
	}

	projects := map[string]map[string]any{}
	if raw, ok := config["projects"]; ok {
		if err := json.Unmarshal(raw, &projects); err != nil {
			return fmt.Errorf("parse projects in %s: %w", configPath, err)
		}
	}
	entry := projects[dir]
	if accepted, _ := entry["hasTrustDialogAccepted"].(bool); accepted {
		return nil
	}
	if entry == nil {
		entry = map[string]any{}
	}
	entry["hasTrustDialogAccepted"] = true
	entry["hasCompletedProjectOnboarding"] = true
	projects[dir] = entry

	if config["projects"], err = json.Marshal(projects); err != nil {
		return fmt.Errorf("encode projects: %w", err)
	}
	out, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", configPath, err)
	}
	return writeFileAtomic(configPath, out, perm)
}
