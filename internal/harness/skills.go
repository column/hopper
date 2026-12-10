package harness

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// InstallClaudeSkills copies every skill's files in skills to
// <root>/.claude/skills/<name>/, replacing what an earlier hopper wrote.
func InstallClaudeSkills(root string, skills fs.FS) error {
	return InstallSkills(filepath.Join(root, ".claude", "skills"), skills)
}

// CodexSkillsDir is ~/.agents/skills, where Codex loads the user's skills from.
func CodexSkillsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, ".agents", "skills"), nil
}

// InstallSkills copies every file of every skill in skills to dir/<name>/,
// replacing what an earlier hopper wrote: SKILL.md and its references. Other
// skills in dir are left alone.
func InstallSkills(dir string, skills fs.FS) error {
	var paths []string
	err := fs.WalkDir(skills, ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			paths = append(paths, path)
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("list skills: %w", err)
	}
	for _, path := range paths {
		data, err := fs.ReadFile(skills, path)
		if err != nil {
			return fmt.Errorf("read skill %s: %w", path, err)
		}
		dest := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			return fmt.Errorf("create %s: %w", filepath.Dir(dest), err)
		}
		if err := writeFileAtomic(dest, data, 0o600); err != nil {
			return err
		}
	}
	return nil
}
