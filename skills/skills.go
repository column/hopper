package skills

import (
	"embed"
	"fmt"
	"io/fs"
	"strings"
)

// FS holds the skills hopper installs into every session.
//
//go:embed */SKILL.md */references/*.md
var FS embed.FS

// Primer is what a session is told as it starts: the hopper skill's body,
// so it works through hopper from its first turn without having to think of
// loading the skill.
func Primer() (string, error) {
	data, err := fs.ReadFile(FS, "hopper/SKILL.md")
	if err != nil {
		return "", fmt.Errorf("read hopper skill: %w", err)
	}
	body := string(data)
	if rest, ok := strings.CutPrefix(body, "---\n"); ok {
		if _, after, found := strings.Cut(rest, "\n---\n"); found {
			body = after
		}
	}
	return "This is a hopper session: Ben reaches you only through hopper. " +
		"The hopper skill follows; it holds for the whole session. Its references/ " +
		"files are beside the hopper skill's SKILL.md: load the skill to read them.\n\n" +
		strings.TrimSpace(body) + "\n", nil
}
