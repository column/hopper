package session

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/column/hopper/internal/harness"
	"github.com/column/hopper/internal/store"
)

type recordingRunner struct {
	observed []harness.SignalKind
	watched  []Ref
	events   chan Event
}

func (f *recordingRunner) CreateWorkspace(_ context.Context, spec WorkspaceSpec) (Workspace, error) {
	return Workspace(spec), nil
}

func (f *recordingRunner) StartSession(_ context.Context, spec Spec) (Ref, error) {
	return Ref{ID: spec.ID, TmuxName: "tmux-" + spec.ID}, nil
}

func (f *recordingRunner) Watch(ref Ref, _ bool) { f.watched = append(f.watched, ref) }

func (f *recordingRunner) Observe(ev Event) { f.observed = append(f.observed, ev.Signal.Kind) }

func (f *recordingRunner) Send(context.Context, Ref, string) (int, error) { return 1, nil }

func (f *recordingRunner) Events() <-chan Event { return f.events }

func (f *recordingRunner) Stop(context.Context, Ref) error { return nil }

func newTestService(t *testing.T) (*Service, *recordingRunner, *store.Session) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "hopper.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	runner := &recordingRunner{events: make(chan Event)}
	svc := NewService(st, runner)
	svc.now = func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) }
	task, err := st.CreateTask(ctx, store.Task{Title: "t", Worktree: t.TempDir()})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	sess, err := svc.StartForTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	return svc, runner, sess
}

func TestHookRules(t *testing.T) {
	ctx := context.Background()
	svc, runner, sess := newTestService(t)
	hook := func(event, payload string) {
		t.Helper()
		if err := svc.Hook(ctx, sess.ID, event, []byte(payload)); err != nil {
			t.Fatalf("hook %s: %v", event, err)
		}
	}

	hook("SessionStart", `{"session_id":"n-1"}`)
	hook("UserPromptSubmit", `{"session_id":"n-1","prompt":"hi"}`)
	hook("PermissionRequest", `{"session_id":"n-1"}`)
	hook("SessionEnd", `{"session_id":"n-1","reason":"clear"}`)
	hook("SessionStart", `{"session_id":"n-2","source":"clear"}`)
	got, err := svc.store.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Ended() || got.NativeID != "n-2" || got.Turn != 1 || got.TurnState != store.TurnRunning {
		t.Errorf("after /clear: %+v, want live, native n-2, turn 1 running", got)
	}

	hook("SessionEnd", `{"session_id":"n-2","reason":"other"}`)
	hook("Stop", `{"session_id":"n-2"}`)
	got, err = svc.store.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Ended() || got.TurnState != store.TurnIdle {
		t.Errorf("after end: %+v, want ended and idle", got)
	}

	wantObserved := []harness.SignalKind{
		harness.SignalSessionStarted, harness.SignalTurnStarted, harness.SignalPermissionRequested,
		harness.SignalSessionStarted, harness.SignalSessionEnded,
	}
	if !slices.Equal(runner.observed, wantObserved) {
		t.Errorf("runner observed %v, want %v (no /clear end, nothing after the end)", runner.observed, wantObserved)
	}

	if err := svc.Hook(ctx, sess.ID, "PreToolUse", nil); !errors.Is(err, harness.ErrUnknownHook) {
		t.Errorf("unknown hook: got %v, want ErrUnknownHook", err)
	}
	if err := svc.Hook(ctx, "s-missing", "Stop", nil); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown session: got %v, want ErrNotFound", err)
	}
}

func TestRunAdoptsLiveSessionsAndRecordsRunnerEnds(t *testing.T) {
	svc, runner, sess := newTestService(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()

	runner.events <- Event{SessionID: sess.ID, Signal: harness.Signal{Kind: harness.SignalSessionEnded, Reason: "gone"}}
	runner.events <- Event{SessionID: sess.ID, Signal: harness.Signal{Kind: harness.SignalSessionEnded, Reason: "gone again"}}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("run: %v", err)
	}

	if !slices.Equal(runner.watched, []Ref{{ID: sess.ID, TmuxName: "tmux-" + sess.ID}}) {
		t.Errorf("watched = %v, want the live session", runner.watched)
	}
	got, err := svc.store.GetSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Ended() {
		t.Errorf("session %+v not ended", got)
	}
	events, err := svc.store.EventsAfter(context.Background(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	ended := 0
	for _, e := range events {
		if e.Type == store.EventSessionEnded {
			ended++
		}
	}
	if ended != 1 {
		t.Errorf("got %d session.ended events, want 1", ended)
	}
}
