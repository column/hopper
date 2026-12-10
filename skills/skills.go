package skills

import "embed"

// FS holds the skills hopper installs into every session.
//
//go:embed */SKILL.md */references/*.md
var FS embed.FS
