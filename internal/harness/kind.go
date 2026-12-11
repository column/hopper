package harness

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
)

var ErrUnknownHarness = errors.New("unknown harness")

// Launch is what one session's command is built from.
type Launch struct {
	// Command is the binary and any fixed flags. Empty means the harness's own binary on PATH.
	Command      []string
	SettingsPath string
	SkillsRoot   string
	Model        string
	// ResumeID is the harness's own conversation ID; empty starts a new conversation.
	ResumeID string
	// Env is set in the session's environment.
	Env map[string]string
}

// Kind is everything that differs between harnesses.
type Kind struct {
	Name string
	// Prepare writes what every session of the harness loads (hooks, settings,
	// skills) under the daemon's home, and returns a Launch that points at it.
	Prepare func(home, hopperBin string) (Launch, error)
	// Trust marks a folder as trusted so a session opened there does not stop at a dialog.
	Trust     func(ctx context.Context, dir string) error
	Command   func(Launch) ([]string, error)
	ParseHook func(event string, payload []byte) (Signal, error)
	// StopBlock is what the hook prints to keep a turn going, with reason as what to do next.
	StopBlock func(reason string) ([]byte, error)
	// StartContext is what the SessionStart hook prints to add text to the
	// conversation's context.
	StartContext func(text string) ([]byte, error)
	// ReadyOnScreen is set for a harness that runs its SessionStart hook only
	// when its first turn starts. Its session counts as started once its
	// screen shows it waiting for input.
	ReadyOnScreen func(screen string) bool
}

// StartsOnFirstTurn reports whether the harness reports its start only with
// its first turn, so a session waits for its first message without it.
func (k Kind) StartsOnFirstTurn() bool {
	return k.ReadyOnScreen != nil
}

var kinds = map[string]Kind{
	Claude: {
		Name:         Claude,
		Prepare:      PrepareClaude,
		Trust:        TrustClaude,
		Command:      ClaudeCommand,
		ParseHook:    ParseClaudeHook,
		StopBlock:    ClaudeStopBlock,
		StartContext: SessionStartContext,
	},
	Codex: {
		Name:          Codex,
		Prepare:       PrepareCodex,
		Trust:         TrustCodex,
		Command:       CodexCommand,
		ParseHook:     ParseCodexHook,
		StopBlock:     CodexStopBlock,
		StartContext:  SessionStartContext,
		ReadyOnScreen: CodexReady,
	},
}

func Lookup(name string) (Kind, error) {
	kind, ok := kinds[name]
	if !ok {
		return Kind{}, fmt.Errorf("%w %q (known: %v)", ErrUnknownHarness, name, Names())
	}
	return kind, nil
}

func Names() []string {
	return slices.Sorted(maps.Keys(kinds))
}
