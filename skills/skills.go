package skills

import "embed"

// FS holds the skills hopper installs into every session.
//
//go:embed */SKILL.md
var FS embed.FS
