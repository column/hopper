package approve

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/column/hopper/internal/run"
)

// Digest binds an approval to exactly what was shown: the site, and for each
// step its composed argument list, where it resolves and what it captures.
// Captured values are filled in later, so the argument lists hold {{name}}.
func Digest(
	r run.Request,
	commands []run.Command,
	resolved []run.Resolved,
) string {
	type step struct {
		Argv    []string          `json:"argv"`
		Target  run.Resolved      `json:"target"`
		Capture map[string]string `json:"capture,omitempty"`
	}
	d := struct {
		Site  run.Site `json:"site"`
		Steps []step   `json:"steps"`
	}{Site: r.Site}
	for i, c := range commands {
		d.Steps = append(d.Steps, step{Argv: c.Argv, Target: resolved[i], Capture: r.Steps[i].Capture})
	}
	// Every field is a string, a string slice or a string map, which encode
	// in one way, so the digest is stable.
	data, _ := json.Marshal(d)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
