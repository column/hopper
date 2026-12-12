package session

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/store"
)

type replacingCall struct {
	taskID             string
	role               store.SessionRole
	fresh, interrupted bool
}

// fakeSupervision counts failures in the store, as the workflow does, and
// records what it was asked.
type fakeSupervision struct {
	st        *store.Store
	limit     int
	stuck     bool
	replacing []replacingCall
	failures  []string
	blocked   []string
}

func (f *fakeSupervision) Replacing(_ context.Context, taskID string, role store.SessionRole, fresh, interrupted bool) error {
	f.replacing = append(f.replacing, replacingCall{taskID, role, fresh, interrupted})
	return nil
}

func (f *fakeSupervision) SessionFailed(ctx context.Context, taskID string, role store.SessionRole, what, _ string) (bool, error) {
	f.failures = append(f.failures, what)
	a, err := f.st.UpdateAgent(ctx, taskID, role, func(a *store.Agent) error {
		a.FailCount++
		return nil
	})
	if err != nil {
		return false, err
	}
	return a.FailCount >= f.limit, nil
}

func (f *fakeSupervision) SessionBlocked(ctx context.Context, taskID string, role store.SessionRole, what, _ string) (bool, error) {
	f.blocked = append(f.blocked, what)
	_, err := f.st.UpdateAgent(ctx, taskID, role, func(a *store.Agent) error {
		a.FailCount = f.limit
		return nil
	})
	return err == nil, err
}

func (f *fakeSupervision) Stuck(context.Context, string, store.SessionRole) (bool, error) {
	return f.stuck, nil
}

type failingRunner struct {
	*recordingRunner
	fail error
}

func (f *failingRunner) StartSession(ctx context.Context, spec Spec) (Ref, error) {
	if f.fail != nil {
		f.started = append(f.started, spec)
		return Ref{}, f.fail
	}
	return f.recordingRunner.StartSession(ctx, spec)
}

type superviseRig struct {
	t      *testing.T
	ctx    context.Context
	st     *store.Store
	svc    *Service
	runner *failingRunner
	sup    *fakeSupervision
	clock  time.Time
	slept  []time.Duration
}

func newSuperviseRig(t *testing.T) *superviseRig {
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
	r := &superviseRig{t: t, ctx: ctx, st: st, clock: time.Now()}
	r.runner = &failingRunner{recordingRunner: &recordingRunner{events: make(chan Event)}}
	r.sup = &fakeSupervision{st: st, limit: 3}
	r.svc = NewService(st, r.runner, nil).WithSupervision(r.sup, config.Supervisor{MaxFailures: 3, StartStagger: 5 * time.Second})
	r.svc.now = func() time.Time { return r.clock }
	r.svc.sleep = func(_ context.Context, d time.Duration) error {
		r.slept = append(r.slept, d)
		r.clock = r.clock.Add(d)
		return nil
	}
	return r
}

// task is a task in coding with a coder row.
func (r *superviseRig) task(stage store.Stage) *store.Task {
	r.t.Helper()
	task, err := r.st.CreateTask(r.ctx, store.Task{Title: "t", Stage: stage, Worktree: r.t.TempDir()})
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.st.SetAgentsIfAbsent(r.ctx, []store.Agent{{TaskID: task.ID, Role: store.SessionRoleMain, Harness: "claude", Model: "opus"}}); err != nil {
		r.t.Fatal(err)
	}
	return task
}

// session starts the task's coder, reported started with native ID native
// when it is not empty.
func (r *superviseRig) session(taskID, native string) *store.Session {
	r.t.Helper()
	sess, err := r.svc.Start(r.ctx, Start{TaskID: taskID, Harness: "claude", Model: "opus"})
	if err != nil {
		r.t.Fatal(err)
	}
	if native != "" {
		if _, err := r.svc.Hook(r.ctx, sess.ID, "SessionStart", []byte(`{"session_id":"`+native+`"}`)); err != nil {
			r.t.Fatal(err)
		}
	}
	return sess
}

func (r *superviseRig) turn(id string) {
	r.t.Helper()
	if _, err := r.svc.Hook(r.ctx, id, "UserPromptSubmit", []byte(`{"prompt":"go"}`)); err != nil {
		r.t.Fatal(err)
	}
}

// die ends the session the way the runner reports a tmux session that went
// away, after it lived for lived.
func (r *superviseRig) die(id string, lived time.Duration) {
	r.t.Helper()
	sess, err := r.st.GetSession(r.ctx, id)
	if err != nil {
		r.t.Fatal(err)
	}
	r.clock = sess.CreatedAt.Add(lived)
	if err := r.svc.end(r.ctx, id, "tmux session gone"); err != nil {
		r.t.Fatal(err)
	}
}

func (r *superviseRig) supervise() {
	r.t.Helper()
	if err := r.svc.Supervise(r.ctx); err != nil {
		r.t.Fatalf("supervise: %v", err)
	}
}

func (r *superviseRig) agent(taskID string) *store.Agent {
	r.t.Helper()
	a, err := r.st.GetAgent(r.ctx, taskID, store.SessionRoleMain)
	if err != nil {
		r.t.Fatal(err)
	}
	return a
}

func (r *superviseRig) newest(taskID string) store.Session {
	r.t.Helper()
	sessions, err := r.st.ListSessions(r.ctx, store.SessionFilter{TaskID: taskID, IncludeEnded: true})
	if err != nil {
		r.t.Fatal(err)
	}
	return sessions[len(sessions)-1]
}

func TestADeadSessionIsResumedAndToldItWasInterrupted(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageCoding)
	sess := r.session(task.ID, "n-1")
	r.turn(sess.ID)
	r.die(sess.ID, 10*time.Minute)

	r.supervise()

	if len(r.runner.started) != 2 {
		t.Fatalf("starts = %+v, want the first and a replacement", r.runner.started)
	}
	got := r.runner.started[1]
	if got.ResumeID != "n-1" || got.Harness != "claude" || got.Model != "opus" || got.Dir != task.Worktree {
		t.Errorf("replacement = %+v, want claude opus resuming n-1 in the worktree", got)
	}
	if want := (replacingCall{task.ID, store.SessionRoleMain, false, true}); len(r.sup.replacing) != 1 || r.sup.replacing[0] != want {
		t.Errorf("replacing = %+v, want %+v", r.sup.replacing, want)
	}
	if replacement := r.newest(task.ID); replacement.ResumedFrom != sess.ID || replacement.Ended() {
		t.Errorf("replacement session = %+v, want live and resumed from %s", replacement, sess.ID)
	}
	if len(r.sup.failures) != 0 {
		t.Errorf("a death ten minutes in counted as a failure: %q", r.sup.failures)
	}

	r.supervise()
	if len(r.runner.started) != 2 {
		t.Errorf("a second pass started %+v; the replacement is alive", r.runner.started[2:])
	}
}

func TestADeadSessionWithNoConversationStartsFresh(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageReview)
	sess := r.session(task.ID, "")
	r.die(sess.ID, 2*time.Minute)

	r.supervise()

	if len(r.runner.started) != 2 || r.runner.started[1].ResumeID != "" {
		t.Fatalf("starts = %+v, want a fresh replacement", r.runner.started)
	}
	if want := (replacingCall{task.ID, store.SessionRoleMain, true, false}); len(r.sup.replacing) != 1 || r.sup.replacing[0] != want {
		t.Errorf("replacing = %+v, want %+v", r.sup.replacing, want)
	}
}

func TestASwitchedHarnessNeverResumes(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StagePR)
	sess := r.session(task.ID, "n-1")
	r.die(sess.ID, 2*time.Minute)
	if _, err := r.st.UpdateAgent(r.ctx, task.ID, store.SessionRoleMain, func(a *store.Agent) error {
		a.Harness, a.Model = "codex", ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	r.supervise()

	if got := r.runner.started[len(r.runner.started)-1]; got.Harness != "codex" || got.ResumeID != "" {
		t.Errorf("replacement = %+v, want codex from the brief", got)
	}
}

func TestQuickDeathsStopAtTheLimit(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageCoding)
	sess := r.session(task.ID, "n-1")

	for i := range 3 {
		r.die(sess.ID, 5*time.Second)
		r.supervise()
		r.supervise()
		if n := r.agent(task.ID).FailCount; n != i+1 {
			t.Fatalf("after death %d: fail_count %d, want %d (each death counted once)", i+1, n, i+1)
		}
		sess = new(r.newest(task.ID))
	}

	if len(r.runner.started) != 3 {
		t.Errorf("%d starts, want the first and two replacements: the third death gives up", len(r.runner.started))
	}
	if !sess.Ended() {
		t.Errorf("newest session %+v is live; nothing should have started after giving up", sess)
	}
	r.supervise()
	if len(r.runner.started) != 3 || len(r.sup.failures) != 3 {
		t.Errorf("after giving up: %d starts, failures %q", len(r.runner.started), r.sup.failures)
	}

	if _, err := r.st.UpdateAgent(r.ctx, task.ID, store.SessionRoleMain, func(a *store.Agent) error {
		a.FailCount = 0
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r.supervise()
	if len(r.runner.started) != 4 {
		t.Errorf("a retry (fail_count 0) started %d sessions, want one more", len(r.runner.started)-3)
	}
}

func TestAFailedStartCountsOncePerAttempt(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageCoding)
	sess := r.session(task.ID, "n-1")
	r.die(sess.ID, 10*time.Minute)
	r.runner.fail = errors.New("tmux: no server")

	if err := r.svc.Supervise(r.ctx); err == nil {
		t.Fatal("supervise reported no error for a failed start")
	}
	if n := r.agent(task.ID).FailCount; n != 1 {
		t.Errorf("fail_count = %d after one failed start, want 1", n)
	}
	_ = r.svc.Supervise(r.ctx)
	if n := r.agent(task.ID).FailCount; n != 2 {
		t.Errorf("fail_count = %d after two failed starts, want 2: the launch-failed session is not counted again", n)
	}
}

func TestASessionWhoseMessagesGoUnconfirmedIsReplaced(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageCoding)
	sess := r.session(task.ID, "n-1")
	r.sup.stuck = true

	r.supervise()

	if old, _ := r.st.GetSession(r.ctx, sess.ID); !old.Ended() {
		t.Errorf("the stuck session %+v is still live", old)
	}
	if len(r.runner.started) != 2 || r.runner.started[1].ResumeID != "n-1" {
		t.Errorf("starts = %+v, want a replacement resuming n-1", r.runner.started)
	}
	if len(r.sup.failures) != 1 {
		t.Errorf("failures = %q, want the stuck session counted", r.sup.failures)
	}
}

func TestACoderLandingOnMainIsReplaced(t *testing.T) {
	r := newSuperviseRig(t)
	landing, landed := r.task(store.StageLanding), r.task(store.StageLanded)
	r.die(r.session(landing.ID, "n-1").ID, time.Hour)
	r.die(r.session(landed.ID, "n-2").ID, time.Hour)
	starts := len(r.runner.started)

	r.supervise()

	if got := len(r.runner.started) - starts; got != 2 {
		t.Errorf("%d replacements, want the coders of the landing and the landed task", got)
	}
}

// TestACheckerIsTheStartLoopsToStart: a ticket reopened to run a later
// check does not get back the coder its close stopped; the checker the
// start loop starts is replaced like any coder once it dies.
func TestACheckerIsTheStartLoopsToStart(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageLanded)
	r.die(r.session(task.ID, "n-1").ID, time.Hour)
	if _, err := r.st.UpdateTask(r.ctx, task.ID, func(t *store.Task) error {
		t.Stage = store.StageChecking
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	starts := len(r.runner.started)

	r.supervise()
	if len(r.runner.started) != starts {
		t.Fatalf("started %+v: the coder the close stopped came back", r.runner.started[starts:])
	}

	r.die(r.session(task.ID, "n-2").ID, time.Hour)
	starts = len(r.runner.started)
	r.supervise()
	if got := len(r.runner.started) - starts; got != 1 || r.runner.started[starts].ResumeID != "n-2" {
		t.Errorf("starts after the checker died = %+v, want it resumed", r.runner.started[starts:])
	}
}

// TestASecondCheckerIsRefused: a checker's start, from the start loop,
// while the supervisor's replacement runs is refused, not a second agent in
// the worktree.
func TestASecondCheckerIsRefused(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageChecking)
	r.session(task.ID, "n-1")
	if _, err := r.svc.StartForTask(r.ctx, task.ID); !errors.Is(err, store.ErrSessionLive) {
		t.Errorf("a second checker's start = %v, want ErrSessionLive", err)
	}
}

func TestRolesThatNeedNoReplacementAreLeft(t *testing.T) {
	r := newSuperviseRig(t)
	queued := r.task(store.StageQueued)
	r.die(r.session(queued.ID, "n-1").ID, time.Hour)
	closed := r.task(store.StageClosed)
	r.die(r.session(closed.ID, "n-2").ID, time.Hour)
	r.task(store.StageCoding)
	neverLaunched := r.task(store.StageCoding)
	unlaunched, err := r.st.CreateSession(r.ctx, store.Session{TaskID: neverLaunched.ID, Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	r.die(unlaunched.ID, time.Second)
	alive := r.task(store.StageCoding)
	r.session(alive.ID, "n-3")
	sentBack := r.task(store.StageCoding)
	r.die(r.session(sentBack.ID, "n-4").ID, time.Hour)
	for _, stage := range []store.Stage{store.StageQueued, store.StageCoding} {
		if _, err := r.st.UpdateTask(r.ctx, sentBack.ID, func(t *store.Task) error { t.Stage = stage; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	starts := len(r.runner.started)

	r.supervise()

	if len(r.runner.started) != starts {
		t.Errorf("started %+v: queued, closed, never launched, live and sent back tasks need no replacement", r.runner.started[starts:])
	}
}

func TestReplacementsAreStaggered(t *testing.T) {
	r := newSuperviseRig(t)
	for range 3 {
		task := r.task(store.StageCoding)
		r.die(r.session(task.ID, "n-"+task.ID).ID, time.Hour)
	}

	r.supervise()

	if len(r.runner.started) != 6 {
		t.Fatalf("%d starts, want three replacements", len(r.runner.started)-3)
	}
	if len(r.slept) != 2 || r.slept[0] != 5*time.Second || r.slept[1] != 5*time.Second {
		t.Errorf("waited %v between replacements, want 5s twice", r.slept)
	}
}

func TestReplaceStopsTheRoleAndStartsFromTheBrief(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageCoding)
	old := r.session(task.ID, "n-1")

	sess, err := r.svc.Replace(r.ctx, task.ID, store.SessionRoleMain, "switched")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := r.st.GetSession(r.ctx, old.ID); !got.Ended() {
		t.Errorf("old session %+v still live", got)
	}
	if sess == nil || r.runner.started[len(r.runner.started)-1].ResumeID != "" {
		t.Errorf("replacement %+v from %+v, want a fresh start", sess, r.runner.started)
	}
	if want := (replacingCall{task.ID, store.SessionRoleMain, true, false}); len(r.sup.replacing) != 1 || r.sup.replacing[0] != want {
		t.Errorf("replacing = %+v, want %+v", r.sup.replacing, want)
	}

	if _, err := r.st.SetAgentsIfAbsent(r.ctx, []store.Agent{{TaskID: task.ID, Role: store.SessionRoleReview, Harness: "codex"}}); err != nil {
		t.Fatal(err)
	}
	sess, err = r.svc.Replace(r.ctx, task.ID, store.SessionRoleReview, "switched")
	if err != nil || sess != nil {
		t.Errorf("a reviewer outside an agent review: %+v, %v; want nothing started", sess, err)
	}
}

func TestAResumeThatNeverLaunchedIsTriedAgain(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageCoding)
	r.die(r.session(task.ID, "n-1").ID, 10*time.Minute)
	r.runner.fail = errors.New("tmux: no server")
	_ = r.svc.Supervise(r.ctx)
	r.runner.fail = nil

	r.supervise()

	if got := r.runner.started[len(r.runner.started)-1]; got.ResumeID != "n-1" {
		t.Errorf("after a failed launch the replacement is %+v, want it to resume n-1 still", got)
	}
}

func TestAReplacementLeftUnlaunchedByAStoppedDaemonIsSettled(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageCoding)
	r.die(r.session(task.ID, "n-1").ID, 10*time.Minute)
	orphan, err := r.st.CreateSession(r.ctx, store.Session{TaskID: task.ID, Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	firstStart := r.task(store.StageCoding)
	unlaunched, err := r.st.CreateSession(r.ctx, store.Session{TaskID: firstStart.ID, Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	// A ticket sent back has its old coder's launched session, but the start
	// after the send-back is the start loop's to recover all the same.
	sentBack := r.task(store.StageCoding)
	r.die(r.session(sentBack.ID, "n-2").ID, time.Hour)
	for _, stage := range []store.Stage{store.StageQueued, store.StageCoding} {
		if _, err := r.st.UpdateTask(r.ctx, sentBack.ID, func(t *store.Task) error { t.Stage = stage; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	restarted, err := r.st.CreateSession(r.ctx, store.Session{TaskID: sentBack.ID, Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}

	if err := r.svc.adoptOrphans(r.ctx, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.st.GetSession(r.ctx, orphan.ID); !got.Ended() {
		t.Errorf("orphaned replacement %+v is still live; its tmux session never ran", got)
	}
	for _, id := range []string{unlaunched.ID, restarted.ID} {
		if got, _ := r.st.GetSession(r.ctx, id); got.Ended() {
			t.Errorf("a start's row %+v was ended; it is the start loop's to recover", got)
		}
	}
	r.supervise()
	if got := r.newest(task.ID); got.Ended() || got.TmuxName == "" {
		t.Errorf("newest session %+v, want a launched replacement", got)
	}
}

func TestAReviewerIsStoppedWhenStuckButNeverReplaced(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageReview)
	if _, err := r.st.SetAgentsIfAbsent(r.ctx, []store.Agent{{TaskID: task.ID, Role: store.SessionRoleReview, Harness: "codex"}}); err != nil {
		t.Fatal(err)
	}
	err := r.st.InTx(r.ctx, func(tx store.Tx) error {
		return tx.SaveLoop(r.ctx, &store.Loop{TaskID: task.ID, Round: 1, Phase: store.LoopPhaseAgent, WaitingOn: store.WaitingOnReviewer})
	})
	if err != nil {
		t.Fatal(err)
	}
	r.session(task.ID, "n-coder")
	reviewer, err := r.svc.Start(r.ctx, Start{TaskID: task.ID, Role: store.SessionRoleReview, Harness: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	starts := len(r.runner.started)

	r.sup.stuck = true
	r.supervise()
	if got, _ := r.st.GetSession(r.ctx, reviewer.ID); !got.Ended() {
		t.Errorf("the stuck reviewer %+v is still live", got)
	}
	r.sup.stuck = false
	r.supervise()
	for _, st := range r.runner.started[starts:] {
		if st.Harness == "codex" {
			t.Errorf("started a reviewer %+v; one that ended is the workflow's to hand to Ben", st)
		}
	}
}

func TestASessionWaitingAtTheTrustDialogRaisesAnErrorAndIsStopped(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageCoding)
	sess := r.session(task.ID, "")
	working := r.task(store.StageCoding)
	busy := r.session(working.ID, "n-2")
	r.turn(busy.ID)
	trust := "> 1. Yes, I trust this folder and its repository\n"
	r.runner.screens = map[string]string{sess.TmuxName: trust, busy.TmuxName: trust}

	r.supervise()

	if len(r.sup.blocked) != 1 || !strings.Contains(r.sup.blocked[0], "Claude Code's folder trust dialog") || !strings.Contains(r.sup.blocked[0], task.Worktree) {
		t.Fatalf("blocked = %q, want one error naming the trust dialog and the worktree", r.sup.blocked)
	}
	if got := r.newest(task.ID); got.ID != sess.ID || !got.Ended() {
		t.Errorf("session = %+v, want %s stopped", got, sess.ID)
	}
	if got := r.newest(working.ID); got.Ended() {
		t.Errorf("a session that has taken a turn was stopped: %+v", got)
	}

	r.supervise()
	if len(r.runner.started) != 2 || len(r.sup.failures) != 0 || len(r.sup.blocked) != 1 {
		t.Errorf("after the error: starts %d, failures %q, blocked %q; want the session left for Ben", len(r.runner.started), r.sup.failures, r.sup.blocked)
	}
}

// gatedRunner holds each launch until the test lets it go.
type gatedRunner struct {
	*recordingRunner
	launching chan struct{}
	release   chan struct{}
}

func (g *gatedRunner) StartSession(ctx context.Context, spec Spec) (Ref, error) {
	g.launching <- struct{}{}
	<-g.release
	return g.recordingRunner.StartSession(ctx, spec)
}

func TestAReplaceWaitsForAFirstStartStillLaunching(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageCoding)
	gate := &gatedRunner{recordingRunner: r.runner.recordingRunner, launching: make(chan struct{}, 2), release: make(chan struct{}, 2)}
	r.svc.runner = gate

	first := make(chan error, 1)
	go func() {
		_, err := r.svc.StartForTask(r.ctx, task.ID)
		first <- err
	}()
	<-gate.launching
	replaced := make(chan error, 1)
	go func() {
		_, err := r.svc.Replace(r.ctx, task.ID, store.SessionRoleMain, "restarted")
		replaced <- err
	}()
	select {
	case <-gate.launching:
		t.Fatal("the replacement launched while the first start was still launching")
	case err := <-replaced:
		t.Fatalf("the replace returned while the first start was still launching: %v", err)
	case <-time.After(200 * time.Millisecond):
	}

	gate.release <- struct{}{}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	<-gate.launching
	gate.release <- struct{}{}
	if err := <-replaced; err != nil {
		t.Fatal(err)
	}
	sessions, err := r.st.ListSessions(r.ctx, store.SessionFilter{TaskID: task.ID, IncludeEnded: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 || !sessions[0].Ended() || sessions[0].TmuxName == "" || sessions[1].Ended() {
		t.Errorf("sessions = %+v, want the first launched then stopped, and its replacement live", sessions)
	}
	if len(r.runner.stopped) != 1 || r.runner.stopped[0].ID != sessions[0].ID {
		t.Errorf("stopped %+v, want the first session's tmux session", r.runner.stopped)
	}
}

func TestATrustDialogOnATaskWithNoAgentRowStillRaisesAnError(t *testing.T) {
	r := newSuperviseRig(t)
	task, err := r.st.CreateTask(r.ctx, store.Task{Title: "made with --dir", Stage: store.StageCoding, Worktree: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	sess := r.session(task.ID, "")
	r.runner.screens = map[string]string{sess.TmuxName: "> 1. Yes, I trust this folder and its repository\n"}

	r.supervise()

	if len(r.sup.blocked) != 1 {
		t.Fatalf("blocked = %q, want one error", r.sup.blocked)
	}
	if got := r.agent(task.ID); got.Harness != "claude" || got.FailCount != 3 {
		t.Errorf("agent = %+v, want the session's claude, given up on", got)
	}
}

func TestAReviewerAtTheTrustDialogIsStoppedWithNoError(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageReview)
	err := r.st.InTx(r.ctx, func(tx store.Tx) error {
		return tx.SaveLoop(r.ctx, &store.Loop{TaskID: task.ID, Round: 1, Phase: store.LoopPhaseAgent, WaitingOn: store.WaitingOnReviewer})
	})
	if err != nil {
		t.Fatal(err)
	}
	coder := r.session(task.ID, "n-coder")
	r.turn(coder.ID)
	reviewer, err := r.svc.Start(r.ctx, Start{TaskID: task.ID, Role: store.SessionRoleReview, Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	r.runner.screens = map[string]string{reviewer.TmuxName: "> 1. Yes, I trust this folder and its repository\n"}

	r.supervise()

	if got, _ := r.st.GetSession(r.ctx, reviewer.ID); !got.Ended() {
		t.Errorf("the reviewer at the dialog %+v is still live", got)
	}
	if len(r.sup.blocked) != 0 {
		t.Errorf("blocked = %q; Retry cannot restart a reviewer, so it raises no error", r.sup.blocked)
	}
}

func TestAReplacementIsDroppedWhenTheTaskMovesOnDuringTheStagger(t *testing.T) {
	r := newSuperviseRig(t)
	first, second := r.task(store.StageCoding), r.task(store.StageCoding)
	r.die(r.session(first.ID, "n-1").ID, time.Hour)
	r.die(r.session(second.ID, "n-2").ID, time.Hour)
	r.svc.sleep = func(context.Context, time.Duration) error {
		for _, id := range []string{first.ID, second.ID} {
			if _, err := r.st.UpdateTask(r.ctx, id, func(t *store.Task) error {
				t.Stage = store.StageClosed
				return nil
			}); err != nil {
				r.t.Fatal(err)
			}
		}
		return nil
	}

	r.supervise()

	if len(r.runner.started) != 3 {
		t.Errorf("%d replacements, want only the one before the wait", len(r.runner.started)-2)
	}
}

func TestACoderThatNeverStartsRaisesAnErrorAndIsStopped(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageCoding)
	sess := r.session(task.ID, "")

	r.clock = r.clock.Add(noStartTimeout - time.Second)
	r.supervise()
	if got := r.newest(task.ID); got.Ended() || len(r.sup.blocked) != 0 {
		t.Fatalf("session %+v, blocked %q; want it left to start for 90s", got, r.sup.blocked)
	}

	r.clock = r.clock.Add(2 * time.Second)
	r.supervise()
	if len(r.sup.blocked) != 1 || !strings.Contains(r.sup.blocked[0], "did not start within 1m30s") || !strings.Contains(r.sup.blocked[0], sess.ID) {
		t.Fatalf("blocked = %q, want one error saying %s did not start", r.sup.blocked, sess.ID)
	}
	if got := r.newest(task.ID); got.ID != sess.ID || !got.Ended() {
		t.Errorf("session = %+v, want %s stopped", got, sess.ID)
	}
	r.supervise()
	if len(r.runner.started) != 1 || len(r.sup.failures) != 0 {
		t.Errorf("after the error: starts %d, failures %q; want the coder left for Ben", len(r.runner.started), r.sup.failures)
	}
}

func TestACodexSessionWaitingForInputHasStarted(t *testing.T) {
	r := newSuperviseRig(t)
	ready, blank := r.task(store.StageCoding), r.task(store.StageCoding)
	waiting, err := r.svc.Start(r.ctx, Start{TaskID: ready.ID, Harness: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	loading, err := r.svc.Start(r.ctx, Start{TaskID: blank.ID, Harness: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	r.runner.screens = map[string]string{
		waiting.TmuxName: ">_ OpenAI Codex (v0.172.0)\n\n› Ask Codex to do anything\n",
		loading.TmuxName: ">_ OpenAI Codex (v0.172.0)\n",
	}
	r.clock = r.clock.Add(10 * time.Minute)

	r.supervise()

	if got, _ := r.st.GetSession(r.ctx, waiting.ID); got.Ended() {
		t.Errorf("the Codex session waiting for input was stopped: %+v", got)
	}
	if got, _ := r.st.GetSession(r.ctx, loading.ID); !got.Ended() {
		t.Errorf("the Codex session with no input box is still live: %+v", got)
	}
	if len(r.sup.blocked) != 1 || !strings.Contains(r.sup.blocked[0], loading.ID) {
		t.Errorf("blocked = %q, want one error for %s", r.sup.blocked, loading.ID)
	}
}

func TestASessionAdoptedByANewDaemonHasNinetySecondsFromItsStart(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageCoding)
	sess := r.session(task.ID, "")
	r.clock = r.clock.Add(time.Hour)
	r.svc.since = r.clock

	r.supervise()
	if got := r.newest(task.ID); got.Ended() {
		t.Fatalf("an adopted session was stopped as the daemon started: %+v", got)
	}
	r.clock = r.clock.Add(noStartTimeout + time.Second)
	r.supervise()
	if got := r.newest(task.ID); got.ID != sess.ID || !got.Ended() {
		t.Errorf("session = %+v, want %s stopped 90s after the daemon started", got, sess.ID)
	}
}

func TestAReviewerThatNeverStartsIsStoppedWithNoError(t *testing.T) {
	r := newSuperviseRig(t)
	task := r.task(store.StageReview)
	err := r.st.InTx(r.ctx, func(tx store.Tx) error {
		return tx.SaveLoop(r.ctx, &store.Loop{TaskID: task.ID, Round: 1, Phase: store.LoopPhaseAgent, WaitingOn: store.WaitingOnReviewer})
	})
	if err != nil {
		t.Fatal(err)
	}
	coder := r.session(task.ID, "n-coder")
	r.turn(coder.ID)
	reviewer, err := r.svc.Start(r.ctx, Start{TaskID: task.ID, Role: store.SessionRoleReview, Harness: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	r.clock = r.clock.Add(noStartTimeout + time.Second)

	r.supervise()

	if got, _ := r.st.GetSession(r.ctx, reviewer.ID); !got.Ended() {
		t.Errorf("the reviewer that never started %+v is still live", got)
	}
	if len(r.sup.blocked) != 0 {
		t.Errorf("blocked = %q; the workflow sends the work to Ben when the reviewer ends", r.sup.blocked)
	}
}

func TestACodexSessionThatShowedItsInputBoxStaysStartedWhileADraftHidesIt(t *testing.T) {
	r := newSuperviseRig(t)
	chat := r.task(store.StageCoding)
	sess, err := r.svc.Start(r.ctx, Start{TaskID: chat.ID, Harness: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	r.runner.screens = map[string]string{sess.TmuxName: "› Ask Codex to do anything\n"}
	r.supervise()

	r.runner.screens[sess.TmuxName] = "› fix the flaky te\n"
	r.clock = r.clock.Add(10 * time.Minute)
	r.supervise()

	if got, _ := r.st.GetSession(r.ctx, sess.ID); got.Ended() || len(r.sup.blocked) != 0 {
		t.Errorf("session %+v, blocked %q; a draft in the input box stopped a session that had started", got, r.sup.blocked)
	}
}
