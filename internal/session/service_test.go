package session

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/harness"
	"github.com/column/hopper/internal/store"
)

type recordingRunner struct {
	started  []Spec
	observed []harness.SignalKind
	watched  []Ref
	stopped  []Ref
	events   chan Event
	// screens is what each session's terminal shows, by tmux name.
	screens map[string]string
}

func (f *recordingRunner) Screen(_ context.Context, ref Ref) (string, error) {
	return f.screens[ref.TmuxName], nil
}

func (f *recordingRunner) CreateWorkspace(_ context.Context, spec WorkspaceSpec) (Workspace, error) {
	return Workspace(spec), nil
}

func (f *recordingRunner) StartSession(_ context.Context, spec Spec) (Ref, error) {
	f.started = append(f.started, spec)
	return Ref{ID: spec.ID, TmuxName: "tmux-" + spec.ID}, nil
}

func (f *recordingRunner) Watch(ref Ref, _ Adopted) { f.watched = append(f.watched, ref) }

func (f *recordingRunner) Observe(ev Event) { f.observed = append(f.observed, ev.Signal.Kind) }

func (f *recordingRunner) Send(context.Context, Ref, string) (int, error) { return 1, nil }

func (f *recordingRunner) Events() <-chan Event { return f.events }

func (f *recordingRunner) Stop(_ context.Context, ref Ref) error {
	f.stopped = append(f.stopped, ref)
	return nil
}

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
	svc := NewService(st, runner, nil)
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
		if _, err := svc.Hook(ctx, sess.ID, event, []byte(payload)); err != nil {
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

	if _, err := svc.Hook(ctx, sess.ID, "PreToolUse", nil); !errors.Is(err, harness.ErrUnknownHook) {
		t.Errorf("unknown hook: got %v, want ErrUnknownHook", err)
	}
	if _, err := svc.Hook(ctx, "s-missing", "Stop", nil); !errors.Is(err, store.ErrNotFound) {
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

type fakeGate struct {
	blocks []string
	before int
	after  int
}

func (g *fakeGate) AfterTurnStart(context.Context, string) error { return nil }

func (g *fakeGate) BeforeTurnEnd(context.Context, string) (string, error) {
	g.before++
	if len(g.blocks) == 0 {
		return "", nil
	}
	block := g.blocks[0]
	g.blocks = g.blocks[1:]
	return block, nil
}

func (g *fakeGate) AfterTurnEnd(context.Context, string) error {
	g.after++
	return nil
}

func TestABlockedStopKeepsTheTurnRunning(t *testing.T) {
	ctx := context.Background()
	svc, runner, sess := newTestService(t)
	gate := &fakeGate{blocks: []string{"rewrite the brief"}}
	svc.gate = gate
	hook := func(event string) string {
		t.Helper()
		block, err := svc.Hook(ctx, sess.ID, event, []byte(`{"session_id":"n-1"}`))
		if err != nil {
			t.Fatalf("hook %s: %v", event, err)
		}
		return block
	}

	hook("UserPromptSubmit")
	if block := hook("Stop"); block != `{"decision":"block","reason":"rewrite the brief"}` {
		t.Fatalf("first stop: got %q, want Claude's block decision", block)
	}
	if s, err := svc.store.GetSession(ctx, sess.ID); err != nil || s.TurnState != store.TurnRunning {
		t.Errorf("after a blocked stop: %+v, %v; want still running", s, err)
	}
	if slices.Contains(runner.observed, harness.SignalTurnEnded) || gate.after != 0 {
		t.Errorf("a blocked stop reached the runner (%v) or the after-check (%d)", runner.observed, gate.after)
	}

	if block := hook("Stop"); block != "" {
		t.Fatalf("second stop: block %q", block)
	}
	hook("UserPromptSubmit")
	hook("StopFailure")
	if gate.before != 2 || gate.after != 2 {
		t.Errorf("gate asked before %d and after %d times; want 2 and 2 (a StopFailure cannot be blocked)", gate.before, gate.after)
	}
	if n := countOf(runner.observed, harness.SignalTurnEnded); n != 2 {
		t.Errorf("runner saw %d turn ends, want 2", n)
	}
}

func TestStartCarriesRoleHarnessModelAndResume(t *testing.T) {
	ctx := context.Background()
	svc, runner, main := newTestService(t)
	if _, err := svc.Hook(ctx, main.ID, "SessionStart", []byte(`{"session_id":"n-main"}`)); err != nil {
		t.Fatalf("hook: %v", err)
	}
	if got := runner.started[0]; got.Harness != harness.Claude || got.Model != "" || got.ResumeID != "" || main.Role != store.SessionRoleMain {
		t.Errorf("StartForTask started %+v as %s, want a fresh main Claude session", got, main.Role)
	}

	dir := t.TempDir()
	resumed, err := svc.Start(ctx, Start{
		TaskID:   main.TaskID,
		Role:     store.SessionRoleReview,
		Harness:  harness.Claude,
		Model:    "opus",
		Dir:      dir,
		ResumeID: "n-main",
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	want := Spec{ID: resumed.ID, Dir: dir, Harness: harness.Claude, Model: "opus", ResumeID: "n-main"}
	if got := runner.started[1]; got != want {
		t.Errorf("runner started %+v, want %+v", got, want)
	}
	if resumed.Role != store.SessionRoleReview || resumed.Model != "opus" || resumed.ResumedFrom != main.ID || resumed.TmuxName != "tmux-"+resumed.ID {
		t.Errorf("session = %+v, want a review session on opus resumed from %s", resumed, main.ID)
	}

	if _, err := svc.Start(ctx, Start{TaskID: main.TaskID, Harness: "gemini", Dir: dir}); !errors.Is(err, harness.ErrUnknownHarness) {
		t.Errorf("unknown harness: got %v, want ErrUnknownHarness", err)
	}
	if len(runner.started) != 2 {
		t.Errorf("an unknown harness reached the runner: %+v", runner.started)
	}
	sessions, err := svc.store.ListSessions(ctx, store.SessionFilter{TaskID: main.TaskID, IncludeEnded: true})
	if err != nil || len(sessions) != 2 {
		t.Errorf("sessions = %d, %v; want 2 (no row for the refused start)", len(sessions), err)
	}
}

func TestStartForTaskRunsTheCodersHarnessAndModel(t *testing.T) {
	ctx := context.Background()
	svc, runner, _ := newTestService(t)
	task, err := svc.store.CreateTask(ctx, store.Task{Title: "codex task", Worktree: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.store.SetAgentsIfAbsent(ctx, []store.Agent{
		{TaskID: task.ID, Role: store.SessionRoleMain, Harness: harness.Codex, Model: "gpt-5"},
		{TaskID: task.ID, Role: store.SessionRoleReview, Harness: harness.Claude},
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.StartForTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	got := runner.started[len(runner.started)-1]
	if got.Harness != harness.Codex || got.Model != "gpt-5" || sess.Harness != harness.Codex || sess.Model != "gpt-5" || sess.Role != store.SessionRoleMain {
		t.Errorf("started %+v as %+v, want the main session on Codex gpt-5", got, sess)
	}
}

// TestACodexContinuationIsNeverBlocked: Codex marks the Stop of a turn a
// block continued with stop_hook_active, and hopper lets that one end even
// when the gate would block again. The gate is still asked, so it can record
// that the turn ended unblocked.
func TestACodexContinuationIsNeverBlocked(t *testing.T) {
	ctx := context.Background()
	svc, runner, _ := newTestService(t)
	task, err := svc.store.CreateTask(ctx, store.Task{Title: "codex task", Worktree: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.Start(ctx, Start{TaskID: task.ID, Harness: harness.Codex, Dir: task.Worktree})
	if err != nil {
		t.Fatal(err)
	}
	gate := &fakeGate{blocks: []string{"rewrite the brief", "rewrite the brief", "rewrite the brief"}}
	svc.gate = gate
	hook := func(event, payload string) string {
		t.Helper()
		out, err := svc.Hook(ctx, sess.ID, event, []byte(payload))
		if err != nil {
			t.Fatalf("hook %s: %v", event, err)
		}
		return out
	}

	hook("SessionStart", `{"session_id":"019a-thread","source":"startup"}`)
	hook("UserPromptSubmit", `{"session_id":"019a-thread","prompt":"go","turn_id":"t-1"}`)
	if out := hook("Stop", `{"session_id":"019a-thread","stop_hook_active":false,"turn_id":"t-1","last_assistant_message":"Shall I?"}`); out != `{"decision":"block","reason":"rewrite the brief"}` {
		t.Fatalf("first stop: got %q, want the block decision", out)
	}
	if out := hook("Stop", `{"session_id":"019a-thread","stop_hook_active":true,"turn_id":"t-1"}`); out != "" {
		t.Fatalf("the continuation's stop: got %q, want no block", out)
	}
	got, err := svc.store.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.NativeID != "019a-thread" || got.Turn != 1 || got.TurnState != store.TurnIdle {
		t.Errorf("session = %+v, want native 019a-thread, turn 1 idle", got)
	}
	if gate.before != 2 || gate.after != 1 || countOf(runner.observed, harness.SignalTurnEnded) != 1 {
		t.Errorf("gate before %d after %d, runner turn ends %d; want 2, 1, 1", gate.before, gate.after, countOf(runner.observed, harness.SignalTurnEnded))
	}

	hook("UserPromptSubmit", `{"session_id":"019a-thread","prompt":"explore","agent_id":"a-1"}`)
	if got, err := svc.store.GetSession(ctx, sess.ID); err != nil || got.Turn != 1 || got.TurnState != store.TurnIdle {
		t.Errorf("a subagent's prompt changed the session: %+v, %v", got, err)
	}
}

func TestStopKillsTheSessionAndEndsIt(t *testing.T) {
	ctx := context.Background()
	svc, runner, sess := newTestService(t)
	if err := svc.Stop(ctx, sess.ID, "spare retired"); err != nil {
		t.Fatal(err)
	}
	if want := []Ref{{ID: sess.ID, TmuxName: "tmux-" + sess.ID}}; !slices.Equal(runner.stopped, want) {
		t.Errorf("stopped %+v, want %+v", runner.stopped, want)
	}
	got, err := svc.store.GetSession(ctx, sess.ID)
	if err != nil || !got.Ended() {
		t.Errorf("session = %+v, %v; want ended", got, err)
	}
	if err := svc.Stop(ctx, sess.ID, "again"); err != nil || len(runner.stopped) != 1 {
		t.Errorf("stopping an ended session: %v, stopped %+v", err, runner.stopped)
	}
}

func TestStopTaskStopsAndEndsItsLiveSessions(t *testing.T) {
	ctx := context.Background()
	svc, runner, sess := newTestService(t)
	reviewer, err := svc.StartReviewer(ctx, sess.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.StopTask(ctx, sess.TaskID); err != nil {
		t.Fatal(err)
	}
	if len(runner.stopped) != 2 || runner.stopped[0].ID != sess.ID || runner.stopped[1].ID != reviewer.ID {
		t.Errorf("stopped %+v", runner.stopped)
	}
	live, err := svc.store.ListSessions(ctx, store.SessionFilter{TaskID: sess.TaskID})
	if err != nil || len(live) != 0 {
		t.Errorf("live sessions after the stop = %+v, %v", live, err)
	}
	if err := svc.StopTask(ctx, sess.TaskID); err != nil || len(runner.stopped) != 2 {
		t.Errorf("a second stop = %v, stopped %d", err, len(runner.stopped))
	}
}

type keptReplies []string

func (k *keptReplies) KeepReply(_ context.Context, _ string, reply func() (string, error)) error {
	text, err := reply()
	if err != nil {
		return err
	}
	*k = append(*k, text)
	return nil
}

// TestATurnEndHandsOnItsReply: a Claude turn end's reply is read from its
// transcript under the projects directory; a transcript elsewhere is not read.
func TestATurnEndHandsOnItsReply(t *testing.T) {
	ctx := context.Background()
	svc, _, sess := newTestService(t)
	kept := &keptReplies{}
	svc.WithReplies(kept)
	projects := t.TempDir()
	svc.claudeProjects = func() (string, error) { return projects, nil }
	transcript := filepath.Join(projects, "p", "n-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	lines := `{"type":"user","message":{"role":"user","content":"why?"}}` + "\n" +
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Because."}]}}` + "\n"
	if err := os.WriteFile(transcript, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, payload := range []string{
		`{"session_id":"n-1","transcript_path":"` + transcript + `"}`,
		`{"session_id":"n-1","transcript_path":"/etc/passwd"}`,
	} {
		if _, err := svc.Hook(ctx, sess.ID, "SessionStart", []byte(`{"session_id":"n-1"}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Hook(ctx, sess.ID, "Stop", []byte(payload)); err != nil {
			t.Fatalf("a turn end whose reply can't be read still ends: %v", err)
		}
	}
	if !slices.Equal(*kept, []string{"Because."}) {
		t.Errorf("kept %q, want only the transcript's reply", *kept)
	}
}

func TestSessionStartPutsTheHopperSkillInContext(t *testing.T) {
	ctx := context.Background()
	svc, _, sess := newTestService(t)
	for _, source := range []string{"startup", "compact"} {
		out, err := svc.Hook(ctx, sess.ID, "SessionStart", []byte(`{"session_id":"n-1","source":"`+source+`"}`))
		if err != nil {
			t.Fatalf("hook: %v", err)
		}
		var got struct {
			HookSpecificOutput struct {
				HookEventName     string `json:"hookEventName"`
				AdditionalContext string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("%s: decode %q: %v", source, out, err)
		}
		if got.HookSpecificOutput.HookEventName != "SessionStart" || !strings.Contains(got.HookSpecificOutput.AdditionalContext, "hopper ask") {
			t.Errorf("%s: output = %.200q, want the hopper skill as SessionStart context", source, out)
		}
	}
	out, err := svc.Hook(ctx, sess.ID, "UserPromptSubmit", []byte(`{"session_id":"n-1","prompt":"hi"}`))
	if err != nil || out != "" {
		t.Errorf("turn start printed %q, %v; want nothing", out, err)
	}
}
