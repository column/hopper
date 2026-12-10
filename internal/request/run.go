package request

import "github.com/column/hopper/internal/run"

// Run is an agent's request to run commands. Its answer comes from the laptop,
// which approves the exact commands; the daemon cannot answer it.
type Run struct {
	run.Request
}

func (r *Run) Title() string { return r.Overview() }

func (r *Run) Choices() []string { return []string{} }
