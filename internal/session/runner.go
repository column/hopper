package session

import (
	"context"
	"errors"

	"github.com/column/hopper/internal/harness"
)

var (
	ErrEnded        = errors.New("session has ended")
	ErrNotConfirmed = errors.New("message was not confirmed by the session")
)

type WorkspaceSpec struct {
	Dir string
}

type Workspace struct {
	Dir string
}

type Spec struct {
	ID       string
	Dir      string
	Harness  string
	Model    string
	ResumeID string
}

type Ref struct {
	ID       string
	TmuxName string
}

// Adopted is what the store knows of a session an earlier daemon started.
type Adopted struct {
	Harness string
	// Started is whether the harness reported its start.
	Started bool
	Running bool
}

type Event struct {
	SessionID string
	Signal    harness.Signal
}

// Runner is the seam between the daemon and wherever sessions run.
type Runner interface {
	CreateWorkspace(ctx context.Context, spec WorkspaceSpec) (Workspace, error)
	StartSession(ctx context.Context, spec Spec) (Ref, error)
	// Watch adopts a session started by an earlier daemon.
	Watch(ref Ref, a Adopted)
	// Observe takes a harness signal the daemon received for one of the runner's sessions.
	Observe(ev Event)
	// Send returns once the session confirms the message arrived, with the
	// number of delivery attempts it took.
	Send(ctx context.Context, ref Ref, msg string) (int, error)
	// Events reports sessions the runner saw end on its own.
	Events() <-chan Event
	Stop(ctx context.Context, ref Ref) error
	// Find reports the session StartSession launched for id, if it is still
	// running. A daemon that stopped before recording it left it untracked.
	Find(ctx context.Context, id string) (Ref, bool, error)
	// Screen is what the session's terminal shows.
	Screen(ctx context.Context, ref Ref) (string, error)
}
