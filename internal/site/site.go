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
	Exec(ctx context.Context, cmd run.Command, out run.Output) (run.ExecResult, error)
}
