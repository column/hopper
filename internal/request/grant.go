package request

import "github.com/column/hopper/internal/run"

// Grant is an agent's request for a grant. Like a run, it is decided on the
// laptop, which keeps the grant; the daemon cannot answer it.
type Grant struct {
	run.Grant
}

func (g *Grant) Title() string { return g.Reason }

func (g *Grant) Choices() []string { return []string{} }
