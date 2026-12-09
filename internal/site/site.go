// Package site holds the places a run's commands execute. Each composes
// nothing itself: it resolves a composed command's target and runs its
// argument list as given.
package site

import (
	"context"

	"github.com/column/hopper/internal/run"
)

type Status struct {
	Ready  bool   `json:"ready"`
	Detail string `json:"detail,omitempty"`
}

type Site interface {
	Name() run.Site
	// Resolve says where a composed step lands on this site.
	Resolve(ctx context.Context, step run.Step, cmd run.Command) (run.Resolved, error)
	Ready(ctx context.Context) (Status, error)
	// Await returns once the site can run an approved step now. A site that
	// starts on demand holds the step here until it is up.
	Await(ctx context.Context) error
	// Warning is what to tell Ben before he approves the remaining commands
	// of a run, or empty.
	Warning(remaining []run.Command) string
	Exec(ctx context.Context, cmd run.Command, out run.Output) (run.ExecResult, error)
}
