package approve

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/column/hopper/internal/run"
)

// Digest binds an approval to exactly what was shown: the site, and for each
// step its composed argument list, where it resolves, what it captures, the
// files a script runs beside and an http step's body.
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
		Files   map[string]string `json:"files,omitempty"`
		Body    string            `json:"body,omitempty"`
	}
	d := struct {
		Site  run.Site `json:"site"`
		Steps []step   `json:"steps"`
	}{Site: r.Site}
	for i, c := range commands {
		st := step{Argv: c.Argv, Target: resolved[i], Capture: r.Steps[i].Capture, Files: fileDigests(c.Files)}
		if c.HTTP != nil {
			st.Body = c.HTTP.Body
		}
		d.Steps = append(d.Steps, st)
	}
	// Every field is a string, a string slice or a string map, which encode
	// in one way, so the digest is stable.
	data, _ := json.Marshal(d)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func fileDigests(files map[string][]byte) map[string]string {
	if len(files) == 0 {
		return nil
	}
	sums := make(map[string]string, len(files))
	for name, data := range files {
		sum := sha256.Sum256(data)
		sums[name] = hex.EncodeToString(sum[:])
	}
	return sums
}

// GrantDigest binds a grant approval to the request as Ben was shown it: its
// scope, length, run cap and reason.
func GrantDigest(g run.Grant) string {
	g.MaxRuns = g.Runs()
	data, _ := json.Marshal(g)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
