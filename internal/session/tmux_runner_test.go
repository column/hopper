package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/harness"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/testkit/fakeagent"
	"github.com/column/hopper/internal/testkit/tmuxtest"
	"github.com/column/hopper/internal/tmux"
	"github.com/column/hopper/internal/workflow"
)

var hopperBin, fakeAgentBin string

func TestMain(m *testing.M) {
	cleanupTmux, err := tmuxtest.Isolate()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	dir, err := os.MkdirTemp("", "hopper-bin")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	hopperBin = filepath.Join(dir, "hopper")
	if out, err := exec.Command("go", "build", "-o", hopperBin, "github.com/column/hopper/cmd/hopper").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build hopper: %s: %v\n", out, err)
		os.Exit(1)
	}
	if fakeAgentBin, err = fakeagent.Build(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	cleanupTmux()
	os.RemoveAll(dir)
	os.Exit(code)
}

// rig is a daemon in miniature: a real store, the socket API, the session
// service, the outbox and a tmux runner on its own tmux server, with the fake
// agent in place of Claude Code. The fake agent fires hooks from the settings
// file hopper writes, which run the real `hopper hook` binary.
type rig struct {
	home   string
	store  *store.Store
	tmux   *tmux.Tmux
	runner *TmuxRunner
	svc    *Service
	flow   *workflow.Service
	task   *store.Task
	log    string

	mu      sync.Mutex
	trusted []string
}

func newRig(t *testing.T, rules ...fakeagent.Rule) *rig {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	home, err := os.MkdirTemp("", "hopper")
	if err != nil {
		t.Fatalf("make home: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	// Codex's hooks and skills go to scratch directories, not ~/.codex and ~/.agents.
	t.Setenv("HOME", filepath.Join(home, "user"))
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	commands := map[string][]string{}
	for _, dialect := range []fakeagent.Dialect{fakeagent.Claude, fakeagent.Codex} {
		script := fakeagent.Script{Dialect: dialect, Hopper: hopperBin, Log: filepath.Join(home, "fakeagent.log"), Rules: rules}
		scriptPath := filepath.Join(home, "fakeagent-"+string(dialect)+".json")
		if err := script.Write(scriptPath); err != nil {
			t.Fatal(err)
		}
		commands[string(dialect)] = []string{fakeAgentBin, "--script", scriptPath}
	}

	ctx, cancel := context.WithCancel(context.Background())
	st, err := store.Open(ctx, filepath.Join(home, "hopper.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	tm := tmux.New(fmt.Sprintf("hopper-test-%d-%d", os.Getpid(), time.Now().UnixNano()))
	runner := NewTmuxRunner(tm, home, hopperBin).WithCommands(commands)
	runner.confirmTimeout = time.Second
	runner.pollInterval = 100 * time.Millisecond
	var svc *Service
	flow := workflow.New(workflow.Deps{
		Store: st,
		Send:  func(ctx context.Context, id, msg string) (int, error) { return svc.Send(ctx, id, msg) },
	})
	svc = NewService(st, runner, flow)

	sock := filepath.Join(home, "hopper.sock")
	loops := []func(context.Context) error{
		func(ctx context.Context) error { return api.New(st, svc, flow).Serve(ctx, sock) },
		runner.Run,
		svc.Run,
		flow.RunOutbox,
	}
	done := make(chan struct{}, len(loops))
	for _, run := range loops {
		go func() {
			if err := run(ctx); err != nil {
				t.Errorf("daemon loop: %v", err)
			}
			done <- struct{}{}
		}()
	}
	t.Cleanup(func() {
		cancel()
		for range loops {
			<-done
		}
		_ = tm.KillServer(context.Background())
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	waitUntil(t, "socket is up", func() bool {
		_, err := os.Stat(sock)
		return err == nil
	})

	task, err := st.CreateTask(context.Background(), store.Task{Title: "rig", Worktree: t.TempDir()})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	r := &rig{home: home, store: st, tmux: tm, runner: runner, svc: svc, flow: flow, task: task, log: filepath.Join(home, "fakeagent.log")}
	// Claude's trust entries would go to the user's ~/.claude.json, so they
	// are only recorded; Codex's go to the scratch CODEX_HOME.
	runner.trust = func(ctx context.Context, kind harness.Kind, dir string) error {
		r.mu.Lock()
		r.trusted = append(r.trusted, dir)
		r.mu.Unlock()
		if kind.Name == harness.Codex {
			return kind.Trust(ctx, dir)
		}
		return nil
	}
	return r
}

func waitUntil(
	t *testing.T,
	what string,
	cond func() bool,
) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (r *rig) session(t *testing.T, id string) *store.Session {
	t.Helper()
	sess, err := r.store.GetSession(context.Background(), id)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	return sess
}

func (r *rig) eventTypes(t *testing.T) []store.EventType {
	t.Helper()
	events, err := r.store.EventsAfter(context.Background(), 0, 100)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	var types []store.EventType
	for _, e := range events {
		types = append(types, e.Type)
	}
	return types
}

func TestSendRetriesADroppedConfirmationThenConfirms(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, fakeagent.Rule{When: "hello hopper", Drop: true, Times: 1})

	sess, err := r.svc.StartForTask(ctx, r.task.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	attempts, err := r.svc.Send(ctx, sess.ID, "hello hopper")
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	// Paste (confirmation dropped), Enter alone (an empty line the harness ignores), paste again.
	if attempts != 3 {
		t.Errorf("attempts = %d, want 3", attempts)
	}
	pane, err := r.tmux.CapturePane(ctx, sess.TmuxName)
	if err != nil {
		t.Fatalf("capture pane: %v", err)
	}
	if n := strings.Count(pane, "got: hello hopper"); n != 2 {
		t.Errorf("harness received the message %d times, want 2:\n%s", n, pane)
	}

	waitUntil(t, "the turn ends", func() bool {
		s := r.session(t, sess.ID)
		return s.Turn == 1 && s.TurnState == store.TurnIdle
	})
	if got := r.session(t, sess.ID); got.NativeID != "fake-"+sess.ID || got.TmuxName != sess.ID {
		t.Errorf("session = %+v, want native ID fake-%s and tmux name %s", got, sess.ID, sess.ID)
	}
	types := r.eventTypes(t)
	for _, want := range []store.EventType{
		store.EventSessionCreated, store.EventSessionLaunched, store.EventSessionStarted,
		store.EventSessionTurnStarted, store.EventSessionTurnEnded,
	} {
		if !slices.Contains(types, want) {
			t.Errorf("event log %v is missing %s", types, want)
		}
	}
}

func TestSendGivesUpWhenNothingConfirms(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, fakeagent.Rule{When: "line one", Drop: true})
	r.runner.confirmTimeout = 200 * time.Millisecond
	sess, err := r.svc.StartForTask(ctx, r.task.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	_, err = r.svc.Send(ctx, sess.ID, "line one\nline two")
	if !errors.Is(err, ErrNotConfirmed) {
		t.Fatalf("send: got %v, want ErrNotConfirmed", err)
	}
}

func TestKillingTheTmuxSessionEndsTheSession(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	sess, err := r.svc.StartForTask(ctx, r.task.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	waitUntil(t, "the harness reports SessionStart", func() bool { return r.session(t, sess.ID).NativeID != "" })

	if err := r.tmux.KillSession(ctx, sess.TmuxName); err != nil {
		t.Fatalf("kill: %v", err)
	}
	waitUntil(t, "the session is marked ended", func() bool { return r.session(t, sess.ID).Ended() })

	if _, err := r.svc.Send(ctx, sess.ID, "anyone there?"); !errors.Is(err, ErrEnded) {
		t.Errorf("send to ended session: got %v, want ErrEnded", err)
	}
	if n := countOf(r.eventTypes(t), store.EventSessionEnded); n != 1 {
		t.Errorf("got %d session.ended events, want 1", n)
	}
}

func TestConcurrentStartsAllLaunch(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	const n = 8
	errs := make(chan error, n)
	for range n {
		go func() {
			_, err := r.svc.StartForTask(ctx, r.task.ID)
			errs <- err
		}()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Errorf("start: %v", err)
		}
	}
	live, err := r.store.ListSessions(ctx, store.SessionFilter{})
	if err != nil || len(live) != n {
		t.Errorf("live sessions = %d, %v; want %d", len(live), err, n)
	}
}

func TestPollIgnoresASessionStillLaunching(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	ref := Ref{ID: "s-launching", TmuxName: "s-launching"}
	r.runner.track(ref, false, false, false)

	if err := r.runner.Poll(ctx); err != nil {
		t.Fatalf("poll: %v", err)
	}
	select {
	case ev := <-r.runner.Events():
		t.Fatalf("poll reported %+v for a session that has not been created yet", ev)
	default:
	}
	r.runner.mu.Lock()
	_, tracked := r.runner.live[ref.ID]
	r.runner.mu.Unlock()
	if !tracked {
		t.Error("poll forgot a session that is still launching")
	}
}

var (
	askRule   = fakeagent.Rule{When: "ask ", Steps: []fakeagent.Step{{Hopper: []string{"ask", "{{rest}}", "-o", "yes", "-o", "no"}}}}
	briefRule = fakeagent.Rule{When: "brief ", Steps: []fakeagent.Step{{Hopper: []string{"brief", "set", "--goal", "fake goal", "--status", "{{rest}}"}}}}
)

func countOf[T comparable](items []T, want T) int {
	n := 0
	for _, item := range items {
		if item == want {
			n++
		}
	}
	return n
}

// TestAskAnswerAndTheBriefThroughTheHooks drives the real hopper binary: the
// fake harness runs hopper ask and hopper brief set, and its Stop hook is
// blocked by the daemon until the brief is written.
func TestAskAnswerAndTheBriefThroughTheHooks(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, askRule, briefRule)
	sess, err := r.svc.StartForTask(ctx, r.task.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	r.mu.Lock()
	trusted := slices.Clone(r.trusted)
	r.mu.Unlock()
	skillsRoot := filepath.Join(r.home, "claude")
	if !slices.Equal(trusted, []string{skillsRoot}) {
		t.Errorf("trusted %q, want only the skills root: the worktree is in no configured repo", trusted)
	}
	if _, err := os.Stat(filepath.Join(skillsRoot, ".claude", "skills", "hopper", "SKILL.md")); err != nil {
		t.Errorf("hopper skill not installed: %v", err)
	}
	waitForTurn := func(turn int) {
		t.Helper()
		waitUntil(t, fmt.Sprintf("turn %d ends", turn), func() bool {
			s := r.session(t, sess.ID)
			return s.Turn == turn && s.TurnState == store.TurnIdle
		})
	}
	open := func() []store.Request {
		t.Helper()
		requests, err := r.store.ListRequests(ctx, store.RequestFilter{TaskID: r.task.ID})
		if err != nil {
			t.Fatal(err)
		}
		return requests
	}
	view := func() workflow.TaskView {
		t.Helper()
		v, err := r.flow.TaskView(ctx, *r.task)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	if _, err := r.svc.Send(ctx, sess.ID, "ask Tabs or spaces?"); err != nil {
		t.Fatalf("send: %v", err)
	}
	waitForTurn(1)
	asked := open()
	if len(asked) != 1 || asked[0].Type != store.RequestQuestion || asked[0].RaisedBy != store.RaisedByAgent {
		t.Fatalf("open after asking = %+v, want the agent's question only", asked)
	}
	if v := view(); v.State != task.NeedsYou || v.Reason != "Tabs or spaces?" || !v.BriefStale {
		t.Errorf("after asking without a brief: %+v", v)
	}
	pane, err := r.tmux.CapturePane(ctx, sess.TmuxName)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pane, `blocked: {"decision":"block","reason":"Do not end your turn`) {
		t.Errorf("the Stop hook did not print Claude's block decision:\n%s", pane)
	}

	if _, _, err := r.flow.Answer(ctx, asked[0].ID, request.Answer{Option: 1}); err != nil {
		t.Fatalf("answer: %v", err)
	}
	waitForTurn(2)
	waitUntil(t, "the daemon raises a review", func() bool { return len(open()) > 0 })
	reviews := open()
	if len(reviews) != 1 || reviews[0].Type != store.RequestReview || reviews[0].RaisedBy != store.RaisedByDaemon {
		t.Fatalf("open after the answered turn = %+v, want one daemon review", reviews)
	}

	if _, err := r.svc.Send(ctx, sess.ID, "brief all good"); err != nil {
		t.Fatalf("send: %v", err)
	}
	waitForTurn(3)
	b, err := r.store.GetBrief(ctx, r.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if b.Stale || b.Status != "all good" || !b.WrittenIn(sess.ID, 3) {
		t.Errorf("brief after writing it = %+v", b)
	}
	// Ben's message held the review; it comes back once the coder is idle.
	waitUntil(t, "just the earlier review is open again", func() bool { return len(open()) == 1 })
	types := r.eventTypes(t)
	if blocks, stale := countOf(types, store.EventBriefStopBlocked), countOf(types, store.EventBriefStale); blocks != 2 || stale != 2 {
		t.Errorf("%d stop blocks and %d stale marks, want 2 of each (turns 1 and 2)", blocks, stale)
	}
}

func (r *rig) agentLog(t *testing.T) []fakeagent.Entry {
	t.Helper()
	entries, err := fakeagent.ReadLog(r.log)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func (r *rig) queue(t *testing.T, role store.SessionRole, body string) {
	t.Helper()
	err := r.store.InTx(context.Background(), func(tx store.Tx) error {
		return r.flow.Queue(context.Background(), tx, store.Message{TaskID: r.task.ID, Role: role, Kind: store.MessageKickoff, Body: body})
	})
	if err != nil {
		t.Fatalf("queue: %v", err)
	}
}

func (r *rig) messages(t *testing.T) []store.Message {
	t.Helper()
	messages, err := r.store.ListMessages(context.Background(), store.MessageFilter{TaskID: r.task.ID})
	if err != nil {
		t.Fatal(err)
	}
	return messages
}

func TestStartLaunchesTheHarnessWithItsModelAndResumePoint(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	first, err := r.svc.StartForTask(ctx, r.task.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	waitUntil(t, "the first session starts", func() bool { return r.session(t, first.ID).NativeID != "" })
	native := r.session(t, first.ID).NativeID

	second, err := r.svc.Start(ctx, Start{
		TaskID:   r.task.ID,
		Role:     store.SessionRoleMain,
		Harness:  harness.Claude,
		Model:    "opus",
		Dir:      r.task.Worktree,
		ResumeID: native,
	})
	if err != nil {
		t.Fatalf("start resumed: %v", err)
	}
	waitUntil(t, "the resumed session starts", func() bool { return r.session(t, second.ID).NativeID != "" })
	if got := r.session(t, second.ID); got.NativeID != native || got.ResumedFrom != first.ID || got.Model != "opus" {
		t.Errorf("resumed session = %+v, want native ID %s resumed from %s on opus", got, native, first.ID)
	}

	var starts []fakeagent.Entry
	for _, e := range r.agentLog(t) {
		if e.Event == "start" {
			starts = append(starts, e)
		}
	}
	if len(starts) != 2 {
		t.Fatalf("agent started %d times, want 2", len(starts))
	}
	if starts[0].Model != "" || starts[0].Resume != "" {
		t.Errorf("first launch = %+v, want no model and no resume", starts[0])
	}
	if starts[1].Model != "opus" || starts[1].Resume != native {
		t.Errorf("second launch = %+v, want --model opus --resume %s", starts[1], native)
	}
	argv := strings.Join(starts[1].Argv, " ")
	if !strings.Contains(argv, "--settings "+filepath.Join(r.home, "claude-settings.json")) {
		t.Errorf("argv %q does not load hopper's settings", argv)
	}
}

// TestACodexSessionResumesItsRecordedThread: the thread ID Codex reports on
// SessionStart, which it runs with the first turn, is the session's native
// ID, and a start that resumes it launches `codex resume <id>` with hopper's
// hooks from $CODEX_HOME.
func TestACodexSessionResumesItsRecordedThread(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	first, err := r.svc.Start(ctx, Start{TaskID: r.task.ID, Harness: harness.Codex, Model: "gpt-5", Dir: r.task.Worktree})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := r.svc.Send(ctx, first.ID, "hello"); err != nil {
		t.Fatalf("send: %v", err)
	}
	waitUntil(t, "the first session starts", func() bool { return r.session(t, first.ID).NativeID != "" })
	native := r.session(t, first.ID).NativeID
	if native != "fake-"+first.ID {
		t.Errorf("native ID = %q, want the thread ID from SessionStart", native)
	}

	second, err := r.svc.Start(ctx, Start{TaskID: r.task.ID, Harness: harness.Codex, Dir: r.task.Worktree, ResumeID: native})
	if err != nil {
		t.Fatalf("start resumed: %v", err)
	}
	if _, err := r.svc.Send(ctx, second.ID, "hello again"); err != nil {
		t.Fatalf("send to the resumed session: %v", err)
	}
	waitUntil(t, "the resumed session starts", func() bool { return r.session(t, second.ID).NativeID != "" })
	if got := r.session(t, second.ID); got.NativeID != native || got.ResumedFrom != first.ID || got.Harness != harness.Codex {
		t.Errorf("resumed session = %+v, want Codex on thread %s resumed from %s", got, native, first.ID)
	}

	var starts []fakeagent.Entry
	for _, e := range r.agentLog(t) {
		if e.Event == "start" {
			starts = append(starts, e)
		}
	}
	if len(starts) != 2 {
		t.Fatalf("agent started %d times, want 2", len(starts))
	}
	hooks := filepath.Join(os.Getenv("CODEX_HOME"), "hooks.json")
	if starts[0].Model != "gpt-5" || starts[0].Resume != "" || starts[0].HooksFrom != hooks {
		t.Errorf("first launch = %+v, want gpt-5, no resume, hooks from %s", starts[0], hooks)
	}
	if starts[1].Resume != native || starts[1].Argv[0] != "resume" || starts[1].Argv[1] != native || starts[1].HooksFrom != hooks {
		t.Errorf("second launch = %+v, want `resume %s` first and hooks from %s", starts[1], native, hooks)
	}
}

// TestAQueuedMessageReachesTheIdleSession queues the first message before the
// session exists: the outbox holds it until the harness has started and is
// idle, then delivers it with the verified send.
func TestAQueuedMessageReachesTheIdleSession(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, askRule)
	r.queue(t, store.SessionRoleMain, "ask Which database?")
	r.queue(t, store.SessionRoleReview, "for a reviewer that is not running")
	if err := r.flow.Deliver(ctx); err != nil {
		t.Fatalf("deliver with no session: %v", err)
	}
	if m := r.messages(t); m[0].State != store.MessagePending || m[0].Attempts != 0 {
		t.Fatalf("with no session the message is %+v, want pending and untried", m[0])
	}

	sess, err := r.svc.StartForTask(ctx, r.task.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	waitUntil(t, "the message is delivered", func() bool { return r.messages(t)[0].State == store.MessageDelivered })
	waitUntil(t, "the question is raised", func() bool {
		open, err := r.store.ListRequests(ctx, store.RequestFilter{TaskID: r.task.ID})
		return err == nil && len(open) == 1 && open[0].Type == store.RequestQuestion
	})
	messages := r.messages(t)
	if messages[0].Attempts != 1 || messages[0].DeliveredAt.IsZero() {
		t.Errorf("delivered message = %+v, want one attempt and a delivery time", messages[0])
	}
	if messages[1].State != store.MessagePending || messages[1].Attempts != 0 {
		t.Errorf("the reviewer's message = %+v, want it still pending", messages[1])
	}
	if got := r.session(t, sess.ID); got.Turn != 1 {
		t.Errorf("session turn = %d, want 1", got.Turn)
	}
	types := r.eventTypes(t)
	if countOf(types, store.EventMessageQueued) != 2 || countOf(types, store.EventMessageDelivered) != 1 {
		t.Errorf("event log %v, want two queued and one delivered", types)
	}
}

// TestACodexReviewerGetsItsKickoffWithoutSessionStart: Codex runs its
// SessionStart hook only with the first turn, so a reviewer on Codex reports
// nothing until it is sent something. Its kickoff is delivered once its input
// box is on screen, and confirmed by the turn it starts.
func TestACodexReviewerGetsItsKickoffWithoutSessionStart(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, askRule)
	if _, err := r.store.SetAgentsIfAbsent(ctx, []store.Agent{{TaskID: r.task.ID, Role: store.SessionRoleReview, Harness: harness.Codex}}); err != nil {
		t.Fatal(err)
	}
	sess, err := r.svc.StartReviewer(ctx, r.task.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	waitUntil(t, "Codex shows its input box", func() bool {
		screen, err := r.runner.Screen(ctx, Ref{ID: sess.ID, TmuxName: sess.TmuxName})
		return err == nil && harness.CodexReady(screen)
	})
	if got := r.session(t, sess.ID); got.NativeID != "" || slices.Contains(r.eventTypes(t), store.EventSessionStarted) {
		t.Fatalf("session = %+v; Codex reported its start before any turn", got)
	}

	r.queue(t, store.SessionRoleReview, "ask Approve round 1?")
	waitUntil(t, "the kickoff is delivered", func() bool { return r.messages(t)[0].State == store.MessageDelivered })
	if m := r.messages(t)[0]; m.Attempts != 1 {
		t.Errorf("kickoff = %+v, want delivered on the first attempt", m)
	}
	got := r.session(t, sess.ID)
	if got.Turn != 1 || got.NativeID != "fake-"+sess.ID {
		t.Errorf("session = %+v, want turn 1 and the thread ID SessionStart reported with it", got)
	}
	types := r.eventTypes(t)
	started, turn := slices.Index(types, store.EventSessionStarted), slices.Index(types, store.EventSessionTurnStarted)
	if started < 0 || turn < started {
		t.Errorf("event log %v, want session.started then the kickoff's turn", types)
	}
}

// TestAnAdoptedCodexSessionWaitsForItsInputBox: a new daemon adopting a
// Codex session that has taken no turn does not take it for started; the
// kickoff waits for the input box on its screen.
func TestAnAdoptedCodexSessionWaitsForItsInputBox(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, askRule)
	if _, err := r.store.SetAgentsIfAbsent(ctx, []store.Agent{{TaskID: r.task.ID, Role: store.SessionRoleReview, Harness: harness.Codex}}); err != nil {
		t.Fatal(err)
	}
	sess, err := r.svc.StartReviewer(ctx, r.task.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	ref := Ref{ID: sess.ID, TmuxName: sess.TmuxName}
	r.runner.mu.Lock()
	delete(r.runner.live, sess.ID)
	r.runner.mu.Unlock()
	r.runner.Watch(ref, adopted(*r.session(t, sess.ID)))
	r.runner.Watch(Ref{ID: "s-claude", TmuxName: "s-claude"}, Adopted{Harness: harness.Claude})
	r.runner.mu.Lock()
	codexStarted, claudeStarted := r.runner.live[sess.ID].started, r.runner.live["s-claude"].started
	delete(r.runner.live, "s-claude")
	r.runner.mu.Unlock()
	if codexStarted || !claudeStarted {
		t.Fatalf("adopted Codex started=%v, Claude started=%v; want only Claude taken for started", codexStarted, claudeStarted)
	}

	r.queue(t, store.SessionRoleReview, "ask Approve round 1?")
	waitUntil(t, "the kickoff is delivered", func() bool { return r.messages(t)[0].State == store.MessageDelivered })
	if got := r.session(t, sess.ID); got.Turn != 1 || got.NativeID == "" {
		t.Errorf("session = %+v, want the kickoff's turn and the thread ID", got)
	}
}

func TestUnconfirmedSendsLeaveTheMessagePending(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, fakeagent.Rule{When: "never heard", Drop: true})
	r.runner.confirmTimeout = 100 * time.Millisecond
	sess, err := r.svc.StartForTask(ctx, r.task.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	waitUntil(t, "the session starts", func() bool { return r.session(t, sess.ID).NativeID != "" })
	r.queue(t, store.SessionRoleMain, "never heard")

	waitUntil(t, "three sends fail", func() bool { return r.messages(t)[0].Attempts == 3 })
	if err := r.flow.Deliver(ctx); err != nil {
		t.Fatalf("deliver after three failures: %v", err)
	}
	m := r.messages(t)[0]
	if m.State != store.MessagePending || m.Attempts != 3 || !strings.Contains(m.LastError, "not confirmed") {
		t.Errorf("message = %+v, want pending after 3 unconfirmed sends", m)
	}
	if n := countOf(r.eventTypes(t), store.EventMessageSendFailed); n != 3 {
		t.Errorf("%d send failures recorded, want 3", n)
	}
	if v, err := r.flow.TaskView(ctx, *r.task); err != nil || len(v.Requests) != 0 {
		t.Errorf("view = %+v, %v; want nothing raised", v, err)
	}
}
