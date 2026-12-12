package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/testkit/gitorigin"
	"github.com/column/hopper/internal/validate"
	"github.com/column/hopper/internal/worktree"
)

// startRig is a workflow with a real store, a real origin and clone for the
// repo "hopper", and a fake session start that records the tasks it started.
type startRig struct {
	t         *testing.T
	ctx       context.Context
	store     *store.Store
	flow      *Service
	origin    *gitorigin.Origin
	worktrees string
	now       time.Time
	started   []string
	startErr  error
	stopErr   error
	// running holds the session IDs AdoptSession finds a tmux session for.
	running map[string]bool
	adopted []string
	sent    []string
}

func newStartRig(t *testing.T, yaml string) *startRig {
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
	r := &startRig{
		t:         t,
		ctx:       ctx,
		store:     st,
		origin:    gitorigin.New(t),
		worktrees: filepath.Join(t.TempDir(), "worktrees"),
		now:       time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
	}
	cfg, err := config.Parse([]byte(fmt.Sprintf("worktrees_dir: %s\nrepos:\n  hopper: {path: %s}\n%s", r.worktrees, r.origin.Clone, yaml)))
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	r.flow = New(r.deps(cfg))
	return r
}

func (r *startRig) deps(cfg config.Config) Deps {
	return Deps{
		Store: r.store,
		Send: func(_ context.Context, id, msg string) (int, error) {
			r.sent = append(r.sent, id+": "+msg)
			return 1, nil
		},
		StartSession: func(ctx context.Context, taskID string) (*store.Session, error) {
			if r.startErr != nil {
				return nil, r.startErr
			}
			r.started = append(r.started, taskID)
			return r.store.CreateSession(ctx, store.Session{TaskID: taskID, Role: store.SessionRoleMain, Harness: "fake", TmuxName: "tmux-" + taskID})
		},
		StopSession: func(ctx context.Context, sessionID, _ string) error {
			if r.stopErr != nil {
				return r.stopErr
			}
			_, err := r.store.UpdateSession(ctx, sessionID, store.EventSessionEnded, func(s *store.Session) error {
				s.EndedAt = r.now
				return nil
			})
			return err
		},
		AdoptSession: func(_ context.Context, sessionID string) (bool, error) {
			if !r.running[sessionID] {
				return false, nil
			}
			r.adopted = append(r.adopted, sessionID)
			return true, nil
		},
		Config: cfg,
		Now:    func() time.Time { return r.now },
	}
}

// restart replaces the workflow with a new one on the same store and config,
// as a daemon restart does.
func (r *startRig) restart() {
	r.flow = New(r.deps(r.flow.cfg))
}

// reconfigure replaces the config, keeping worktrees_dir.
func (r *startRig) reconfigure(format string, args ...any) {
	r.t.Helper()
	cfg, err := config.Parse([]byte(fmt.Sprintf("worktrees_dir: %s\n", r.worktrees) + fmt.Sprintf(format, args...)))
	if err != nil {
		r.t.Fatalf("config: %v", err)
	}
	r.flow.cfg = cfg
}

func (r *startRig) queue(ticket, title string) *store.Task {
	r.t.Helper()
	t, err := r.flow.CreateTask(r.ctx, NewTask{Title: title, Ticket: ticket, Repo: "hopper"})
	if err != nil {
		r.t.Fatalf("create task %s: %v", ticket, err)
	}
	return t
}

func (r *startRig) poll() {
	r.t.Helper()
	if err := r.flow.PollStarts(r.ctx); err != nil {
		r.t.Logf("poll: %v", err)
	}
}

func (r *startRig) task(id string) *store.Task {
	r.t.Helper()
	t, err := r.store.GetTask(r.ctx, id)
	if err != nil {
		r.t.Fatalf("get task: %v", err)
	}
	return t
}

func (r *startRig) view(id string) TaskView {
	r.t.Helper()
	v, err := r.flow.TaskView(r.ctx, *r.task(id))
	if err != nil {
		r.t.Fatalf("view: %v", err)
	}
	return v
}

func (r *startRig) setStage(id string, stage store.Stage) {
	r.t.Helper()
	if _, err := r.store.UpdateTask(r.ctx, id, func(t *store.Task) error {
		t.Stage = stage
		return nil
	}); err != nil {
		r.t.Fatalf("set stage: %v", err)
	}
}

func (r *startRig) openRequests(taskID string) []store.Request {
	r.t.Helper()
	open, err := r.store.ListRequests(r.ctx, store.RequestFilter{TaskID: taskID})
	if err != nil {
		r.t.Fatalf("list requests: %v", err)
	}
	return open
}

func checkVerdict(t *testing.T, v TaskView, state task.State, reason string) {
	t.Helper()
	if v.State != state || v.Reason != reason {
		t.Errorf("%s: %s %q, want %s %q", v.ID, v.State, v.Reason, state, reason)
	}
}

func TestAQueuedTaskGetsAWorktreeAndASession(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	latest := r.origin.Commit("main", "landed after the clone", nil)
	q := r.queue("ENG-1", "Fix the thing")
	if q.Stage != store.StageQueued || q.Worktree != "" {
		t.Fatalf("queued task: %+v", q)
	}
	checkVerdict(t, r.view(q.ID), task.Working, "Starting")

	r.poll()

	got := r.task(q.ID)
	wantDir := filepath.Join(r.worktrees, "hopper", "ENG-1")
	if got.Stage != store.StageCoding || got.Worktree != wantDir || got.Branch != "eng-1-fix-the-thing" || got.Repo != "hopper" {
		t.Errorf("started task: %+v", got)
	}
	if !slices.Equal(r.started, []string{q.ID}) {
		t.Errorf("sessions started for %v", r.started)
	}
	if branch := r.origin.Git(wantDir, "rev-parse", "--abbrev-ref", "HEAD"); branch != "eng-1-fix-the-thing" {
		t.Errorf("worktree on %s", branch)
	}
	if head := r.origin.Head(wantDir, "HEAD"); head != latest {
		t.Errorf("worktree at %s, want origin/HEAD %s", head, latest)
	}

	r.poll()
	if len(r.started) != 1 {
		t.Errorf("a started task started again: %v", r.started)
	}
}

func TestATaskClosedWhileItStartsLeavesNoWorktree(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	q := r.queue("ENG-1", "Fix the thing")
	if _, err := r.store.UpdateTask(r.ctx, q.ID, func(t *store.Task) error {
		t.Stage = store.StageClosed
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.flow.start(r.ctx, *q); !errors.Is(err, errNotQueued) {
		t.Fatalf("start of a closed task = %v", err)
	}
	dir := filepath.Join(r.worktrees, "hopper", "ENG-1")
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the worktree is left: %v", err)
	}
	if out := r.origin.Git(r.origin.Clone, "branch", "--list", "eng-1-fix-the-thing"); out != "" {
		t.Errorf("the branch is left: %q", out)
	}
	if len(r.started) != 0 {
		t.Errorf("sessions started for %v", r.started)
	}
}

func TestAGivenBranchIsUsed(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	q, err := r.flow.CreateTask(r.ctx, NewTask{Title: "x", Ticket: "ENG-2", Repo: "hopper", Branch: "bendoyle/eng-2-x"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	r.poll()
	got := r.task(q.ID)
	if got.Branch != "bendoyle/eng-2-x" || got.Stage != store.StageCoding {
		t.Errorf("task: %+v", got)
	}
	if branch := r.origin.Git(got.Worktree, "rev-parse", "--abbrev-ref", "HEAD"); branch != "bendoyle/eng-2-x" {
		t.Errorf("worktree on %s", branch)
	}
}

func TestBenNamesTheRepoEvenWithADefault(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	if _, err := r.flow.CreateTask(r.ctx, NewTask{Title: "x", Ticket: "ENG-3"}); !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "pick a repo") {
		t.Errorf("a task with no repo: %v", err)
	}
	if _, err := r.flow.NewChat(r.ctx, " "); !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "pick a repo: one of [hopper]") {
		t.Errorf("a chat with no repo: %v", err)
	}
	q, err := r.flow.CreateTask(r.ctx, NewTask{Title: "x", Ticket: "ENG-3", Repo: "hopper"})
	if err != nil || q.Repo != "hopper" {
		t.Errorf("create in hopper = %+v, %v", q, err)
	}
}

func TestTheCapHoldsTasksInLine(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "concurrency: 1\n")
	first := r.queue("ENG-1", "first")
	second := r.queue("ENG-2", "second")
	checkVerdict(t, r.view(first.ID), task.Working, "Starting")
	checkVerdict(t, r.view(second.ID), task.Waiting, "In line to start")

	r.poll()
	if !slices.Equal(r.started, []string{first.ID}) {
		t.Fatalf("started %v, want only the first", r.started)
	}
	checkVerdict(t, r.view(second.ID), task.Waiting, "In line to start")

	r.setStage(first.ID, store.StageReview)
	r.poll()
	if len(r.started) != 1 {
		t.Fatalf("a task in review still counts: started %v", r.started)
	}

	r.setStage(first.ID, store.StagePR)
	checkVerdict(t, r.view(second.ID), task.Working, "Starting")
	r.poll()
	if !slices.Equal(r.started, []string{first.ID, second.ID}) {
		t.Fatalf("started %v once the first reached pr", r.started)
	}
}

func TestADirectoryTaskCountsAgainstTheCap(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "concurrency: 1\n")
	if _, err := r.store.CreateTask(r.ctx, store.Task{Title: "by hand", Stage: store.StageCoding, Worktree: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	q := r.queue("ENG-1", "x")
	checkVerdict(t, r.view(q.ID), task.Waiting, "In line to start")
	r.poll()
	if len(r.started) != 0 {
		t.Errorf("started %v over the cap", r.started)
	}
}

func TestAStartFailureIsRetriedThenAsked(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	r.reconfigure("repos:\n  broken: {path: %s}\n", t.TempDir())
	q, err := r.flow.CreateTask(r.ctx, NewTask{Title: "x", Ticket: "ENG-1", Repo: "broken"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	r.poll()
	got := r.task(q.ID)
	if got.Stage != store.StageQueued || got.StartAttempts != 1 || !strings.HasPrefix(got.StartError, "git fetch: ") {
		t.Fatalf("after one failure: %+v", got)
	}
	checkVerdict(t, r.view(q.ID), task.Working, "Starting")

	r.poll()
	if r.task(q.ID).StartAttempts != 1 {
		t.Fatalf("retried before the backoff: %+v", r.task(q.ID))
	}

	for attempt := 2; attempt <= 3; attempt++ {
		r.now = r.now.Add(time.Duration(attempt) * startBackoff)
		r.poll()
		if got := r.task(q.ID).StartAttempts; got != attempt {
			t.Fatalf("attempt %d recorded as %d", attempt, got)
		}
	}
	open := r.openRequests(q.ID)
	if len(open) != 1 {
		t.Fatalf("open requests after three failures: %+v", open)
	}
	req := open[0]
	var question request.Question
	if err := json.Unmarshal(req.Payload, &question); err != nil {
		t.Fatal(err)
	}
	if req.RaisedBy != store.RaisedByDaemon || req.Type != store.RequestQuestion || req.SessionID != "" ||
		question.Action != request.ActionStartFailed || !slices.Equal(question.Options, []string{"Retry", "Leave it"}) ||
		!strings.HasPrefix(question.Text, "Could not start ENG-1: git fetch: ") {
		t.Errorf("question: %+v %+v", req, question)
	}
	checkVerdict(t, r.view(q.ID), task.NeedsYou, question.Text)

	r.now = r.now.Add(time.Hour)
	r.poll()
	if got := r.task(q.ID).StartAttempts; got != 3 || len(r.openRequests(q.ID)) != 1 {
		t.Errorf("kept trying after asking: attempts %d, requests %d", got, len(r.openRequests(q.ID)))
	}
}

// failThreeTimes queues a task whose session start fails until the third
// failure raises the question, and returns the task and the question.
func (r *startRig) failThreeTimes(ticket string) (*store.Task, store.Request) {
	r.t.Helper()
	r.startErr = errors.New("tmux: no server")
	q := r.queue(ticket, "x")
	for range maxStartAttempts {
		r.poll()
		r.now = r.now.Add(time.Hour)
	}
	open := r.openRequests(q.ID)
	if len(open) != 1 {
		r.t.Fatalf("open requests: %+v (task %+v)", open, r.task(q.ID))
	}
	return q, open[0]
}

func TestASessionThatFailsToStartPutsTheTaskBackInLine(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	r.startErr = errors.New("tmux: no server")
	q := r.queue("ENG-1", "x")
	r.poll()
	got := r.task(q.ID)
	if got.Stage != store.StageQueued || got.StartAttempts != 1 || got.StartError != "start the session: tmux: no server" {
		t.Errorf("task: %+v", got)
	}
	if _, err := os.Stat(got.Worktree); err != nil {
		t.Errorf("the worktree made before the failure is gone: %v", err)
	}

	r.startErr = nil
	r.now = r.now.Add(startBackoff)
	r.poll()
	got = r.task(q.ID)
	if got.Stage != store.StageCoding || got.StartAttempts != 0 || got.StartError != "" {
		t.Errorf("after the retry: %+v", got)
	}
}

func TestTheCoderGetsOneKickoffThroughAFailedStart(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	r.startErr = errors.New("tmux: no server")
	q := r.queue("ENG-1", "Fix the thing")
	r.poll()
	r.startErr = nil
	r.now = r.now.Add(startBackoff)
	r.poll()
	if got := r.task(q.ID); got.Stage != store.StageCoding {
		t.Fatalf("not started: %+v", got)
	}

	msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: q.ID})
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	if len(msgs) != 1 || msgs[0].Kind != store.MessageKickoff || msgs[0].Role != store.SessionRoleMain {
		t.Fatalf("messages = %+v, want one kickoff for the coder", msgs)
	}
	body := msgs[0].Body
	if body != "Use the `code` skill for Linear issue ENG-1 (Fix the thing). Follow that skill exactly." {
		t.Errorf("kickoff = %q", body)
	}
}

func TestRetryStartsAgain(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	q, req := r.failThreeTimes("ENG-1")
	r.startErr = nil

	answered, attempts, err := r.flow.Answer(r.ctx, req.ID, request.Answer{Option: 1})
	if err != nil {
		t.Fatalf("answer: %v", err)
	}
	if answered.State != store.RequestAnswered || attempts != 0 || len(r.sent) != 0 {
		t.Errorf("answered %+v, attempts %d, sent %v; want nothing pasted", answered, attempts, r.sent)
	}
	if got := r.task(q.ID); got.StartAttempts != 0 || got.Stage != store.StageQueued {
		t.Errorf("after Retry: %+v", got)
	}
	checkVerdict(t, r.view(q.ID), task.Working, "Starting")

	r.poll()
	if got := r.task(q.ID); got.Stage != store.StageCoding {
		t.Errorf("not started after Retry: %+v", got)
	}
}

func TestLeaveItStopsTrying(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	q, req := r.failThreeTimes("ENG-1")
	r.startErr = nil

	if _, _, err := r.flow.Answer(r.ctx, req.ID, request.Answer{Option: 2}); err != nil {
		t.Fatalf("answer: %v", err)
	}
	r.poll()
	got := r.task(q.ID)
	if got.Stage != store.StageQueued || len(r.started) != 0 || len(r.sent) != 0 {
		t.Errorf("after Leave it: %+v, started %v, sent %v", got, r.started, r.sent)
	}
	checkVerdict(t, r.view(q.ID), task.NeedsYou, "Not started: start the session: tmux: no server")
}

func TestATaskLeftAloneDoesNotHoldALine(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "concurrency: 1\n")
	_, req := r.failThreeTimes("ENG-1")
	r.startErr = nil
	if _, _, err := r.flow.Answer(r.ctx, req.ID, request.Answer{Option: 2}); err != nil {
		t.Fatalf("answer: %v", err)
	}
	next := r.queue("ENG-2", "next")
	checkVerdict(t, r.view(next.ID), task.Working, "Starting")
	r.poll()
	if !slices.Equal(r.started, []string{next.ID}) {
		t.Errorf("started %v", r.started)
	}
}

func TestADaemonActionTakesOnlyAnOption(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	_, req := r.failThreeTimes("ENG-1")
	_, _, err := r.flow.Answer(r.ctx, req.ID, request.Answer{Text: "try harder"})
	if !errors.Is(err, validate.ErrInvalid) {
		t.Fatalf("text answer: %v", err)
	}
	if open := r.openRequests(req.TaskID); len(open) != 1 {
		t.Errorf("the question closed: %+v", open)
	}
}

func TestAnAgentCannotSetAnAction(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, err := h.flow.Ask(h.ctx, h.sess.ID, request.Question{Text: "q?", Options: []string{"a", "b"}, Action: request.ActionStartFailed})
	if !errors.Is(err, validate.ErrInvalid) {
		t.Fatalf("ask with an action: %v", err)
	}
}

func TestCreateTaskRefuses(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	r.queue("ENG-1", "taken")
	tests := []struct {
		name string
		in   NewTask
		want string
	}{
		{"a ticket that is not an ID", NewTask{Title: "x", Ticket: "../etc", Repo: "hopper"}, `ticket "../etc" is not a ticket ID`},
		{"a lower-case ticket", NewTask{Title: "x", Ticket: "eng-5", Repo: "hopper"}, "is not a ticket ID"},
		{"a repo not in the config", NewTask{Title: "x", Ticket: "ENG-5", Repo: "nope"}, `repo "nope" is not in the daemon's config (repos: [hopper])`},
		{"no repo", NewTask{Title: "x", Ticket: "ENG-5"}, "pick a repo"},
		{"a bad branch", NewTask{Title: "x", Ticket: "ENG-5", Repo: "hopper", Branch: "has space"}, "is not a valid branch name"},
		{"a ticket with a task", NewTask{Title: "x", Ticket: "ENG-1", Repo: "hopper"}, "ENG-1 already has task task_"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := r.flow.CreateTask(r.ctx, tt.in)
			if !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want an invalid-input error containing %q", err, tt.want)
			}
		})
	}
}

func TestATaskWithoutATicketIsNamedByItsID(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	q, err := r.flow.CreateTask(r.ctx, NewTask{Title: "Quick look", Repo: "hopper"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	r.poll()
	got := r.task(q.ID)
	if got.Worktree != filepath.Join(r.worktrees, "hopper", q.ID) || got.Branch != "quick-look-"+q.ID {
		t.Errorf("task: %+v", got)
	}
}

func TestVendorRunsForAVendoredRepo(t *testing.T) {
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	r := newStartRig(t, "")
	r.origin.Commit("main", "a module", map[string]string{
		"go.mod":     "module example.com/app\n\ngo 1.22\n\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => ./dep\n",
		"main.go":    "package main\n\nimport \"example.com/dep\"\n\nfunc main() { dep.Hello() }\n",
		"dep/go.mod": "module example.com/dep\n\ngo 1.22\n",
		"dep/dep.go": "package dep\n\nfunc Hello() {}\n",
	})
	r.reconfigure("repos:\n  app: {path: %s, vendor: true}\n", r.origin.Clone)
	q, err := r.flow.CreateTask(r.ctx, NewTask{Title: "x", Ticket: "ENG-1", Repo: "app"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	r.poll()
	got := r.task(q.ID)
	if got.Stage != store.StageCoding {
		t.Fatalf("not started: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(got.Worktree, "vendor", "modules.txt")); err != nil {
		t.Errorf("not vendored: %v", err)
	}
}

func TestRunStartsIsWokenByANewTask(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	ctx, cancel := context.WithCancel(r.ctx)
	done := make(chan error, 1)
	started := make(chan string, 1)
	r.flow.startSession = func(ctx context.Context, taskID string) (*store.Session, error) {
		started <- taskID
		return &store.Session{TaskID: taskID}, nil
	}
	// With no timer to fall back on, only the wake can start the task, however
	// slowly its worktree is made.
	r.flow.startEvery = time.Hour
	go func() { done <- r.flow.RunStarts(ctx) }()
	q := r.queue("ENG-1", "x")
	select {
	case id := <-started:
		if id != q.ID {
			t.Errorf("started %s", id)
		}
	case <-time.After(time.Minute):
		t.Error("a new task waited for the timer")
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("run: %v", err)
	}
}

func TestAStartInterruptedByShutdownIsRecovered(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "concurrency: 1\n")
	q := r.queue("ENG-1", "x")
	ctx, cancel := context.WithCancel(r.ctx)
	// The daemon is told to stop while the session is starting: the start
	// fails with the cancelled context, and so does recording the failure.
	r.flow.startSession = func(ctx context.Context, _ string) (*store.Session, error) {
		cancel()
		return nil, ctx.Err()
	}
	if err := r.flow.PollStarts(ctx); err == nil {
		t.Fatal("poll with the daemon stopping: no error")
	}
	stuck := r.task(q.ID)
	if stuck.Stage != store.StageCoding || stuck.Worktree == "" {
		t.Fatalf("the interrupted task should be left in coding: %+v", stuck)
	}
	next := r.queue("ENG-2", "next")
	checkVerdict(t, r.view(next.ID), task.Waiting, "In line to start")

	r.restart()
	if err := r.flow.RecoverStarts(r.ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	got := r.task(q.ID)
	if got.Stage != store.StageQueued || got.StartAttempts != 0 || got.StartError != errInterrupted.Error() {
		t.Fatalf("after recovery: %+v", got)
	}
	checkVerdict(t, r.view(q.ID), task.Working, "Starting")
	r.poll()
	if !slices.Equal(r.started, []string{q.ID}) {
		t.Errorf("started %v, want the recovered task first", r.started)
	}
	if got := r.task(q.ID); got.Stage != store.StageCoding || got.StartError != "" {
		t.Errorf("after the restart's poll: %+v", got)
	}
}

func TestRecoveryLeavesTasksWhoseSessionLaunched(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	launched := r.queue("ENG-1", "x")
	r.poll()
	if _, err := r.store.UpdateSession(r.ctx, r.sessionOf(launched.ID), store.EventSessionEnded, func(s *store.Session) error {
		s.EndedAt = r.now
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	dir, err := r.store.CreateTask(r.ctx, store.Task{Title: "by hand", Stage: store.StageCoding, Worktree: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	r.restart()
	if err := r.flow.RecoverStarts(r.ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	for _, id := range []string{launched.ID, dir.ID} {
		if got := r.task(id); got.Stage != store.StageCoding {
			t.Errorf("%s was put back in line: %+v", id, got)
		}
	}
}

// TestRecoveryCountsOnlyThisStartsSessions: a ticket sent back keeps its old
// coder's ended session, which is not this start's launch. A daemon stopped
// before the new start's session puts it back in line; one stopped after
// leaves it coding.
func TestRecoveryCountsOnlyThisStartsSessions(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	launched := r.queue("ENG-1", "launched")
	interrupted := r.queue("ENG-2", "interrupted")
	r.poll()
	for _, q := range []*store.Task{launched, interrupted} {
		r.sendBack(q.ID)
	}

	ctx, cancel := context.WithCancel(r.ctx)
	r.flow.startSession = func(ctx context.Context, taskID string) (*store.Session, error) {
		if taskID == launched.ID {
			r.started = append(r.started, taskID)
			return r.store.CreateSession(ctx, store.Session{TaskID: taskID, Role: store.SessionRoleMain, Harness: "fake", TmuxName: "tmux-again-" + taskID})
		}
		cancel()
		return nil, ctx.Err()
	}
	if err := r.flow.PollStarts(ctx); err == nil {
		t.Fatal("poll with the daemon stopping: no error")
	}
	for _, q := range []*store.Task{launched, interrupted} {
		if got := r.task(q.ID); got.Stage != store.StageCoding {
			t.Fatalf("%s before the restart: %+v", q.Ticket, got)
		}
	}

	r.restart()
	r.started = nil
	if err := r.flow.RecoverStarts(r.ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if got := r.task(interrupted.ID); got.Stage != store.StageQueued || got.StartError != errInterrupted.Error() {
		t.Errorf("a task whose old coder's session counted as this start's: %+v", got)
	}
	if got := r.task(launched.ID); got.Stage != store.StageCoding {
		t.Errorf("a task whose new coder launched was put back in line: %+v", got)
	}
	r.poll()
	if !slices.Equal(r.started, []string{interrupted.ID}) {
		t.Errorf("started %v, want only the interrupted task", r.started)
	}
}

// TestRecoveryAdoptsTheRunningCoderOfASentBackTicket: a daemon stopped after
// tmux launched the new coder of a ticket sent back, before it recorded the
// launch, adopts that coder. The old coder's session is not this start's.
func TestRecoveryAdoptsTheRunningCoderOfASentBackTicket(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	q := r.queue("ENG-1", "x")
	r.poll()
	r.sendBack(q.ID)
	sess := r.interruptAfterLaunch(q)
	r.running = map[string]bool{sess.ID: true}

	r.restart()
	r.started = nil
	if err := r.flow.RecoverStarts(r.ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if !slices.Equal(r.adopted, []string{sess.ID}) {
		t.Errorf("adopted %v, want the new coder", r.adopted)
	}
	if got := r.task(q.ID); got.Stage != store.StageCoding {
		t.Errorf("a task whose new coder is running was put back in line: %+v", got)
	}
	r.poll()
	if len(r.started) != 0 {
		t.Errorf("a second coder started: %v", r.started)
	}
}

// sendBack ends the task's coder and puts it back in line without its
// worktree, as sending a ticket back from checking does.
func (r *startRig) sendBack(taskID string) {
	r.t.Helper()
	if _, err := r.store.UpdateSession(r.ctx, r.sessionOf(taskID), store.EventSessionEnded, func(s *store.Session) error {
		s.EndedAt = r.now
		return nil
	}); err != nil {
		r.t.Fatal(err)
	}
	w := r.task(taskID).Worktree
	if _, err := r.store.UpdateTask(r.ctx, taskID, func(t *store.Task) error {
		t.Stage, t.Worktree = store.StageQueued, ""
		return nil
	}); err != nil {
		r.t.Fatal(err)
	}
	if err := worktree.Remove(r.ctx, worktree.Worktree{Repo: r.origin.Clone, Dir: w}); err != nil {
		r.t.Fatalf("remove the worktree: %v", err)
	}
}

func (r *startRig) sessionOf(taskID string) string {
	r.t.Helper()
	sessions, err := r.store.ListSessions(r.ctx, store.SessionFilter{TaskID: taskID, IncludeEnded: true})
	if err != nil || len(sessions) != 1 {
		r.t.Fatalf("sessions of %s: %v %v", taskID, sessions, err)
	}
	return sessions[0].ID
}

// interruptAfterLaunch leaves q as a daemon stopped between launching tmux and
// recording it does: in coding, with a session row that has no tmux name.
func (r *startRig) interruptAfterLaunch(q *store.Task) *store.Session {
	r.t.Helper()
	ctx, cancel := context.WithCancel(r.ctx)
	var sess *store.Session
	r.flow.startSession = func(_ context.Context, taskID string) (*store.Session, error) {
		var err error
		sess, err = r.store.CreateSession(r.ctx, store.Session{TaskID: taskID, Role: store.SessionRoleMain, Harness: "fake"})
		if err != nil {
			r.t.Fatalf("create session: %v", err)
		}
		cancel()
		return nil, ctx.Err()
	}
	if err := r.flow.PollStarts(ctx); err == nil {
		r.t.Fatal("poll with the daemon stopping: no error")
	}
	if got := r.task(q.ID); got.Stage != store.StageCoding {
		r.t.Fatalf("the interrupted task should be left in coding: %+v", got)
	}
	return sess
}

func TestRecoveryAdoptsASessionThatLaunched(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	q := r.queue("ENG-1", "x")
	sess := r.interruptAfterLaunch(q)
	r.running = map[string]bool{sess.ID: true}

	r.restart()
	if err := r.flow.RecoverStarts(r.ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if !slices.Equal(r.adopted, []string{sess.ID}) {
		t.Errorf("adopted %v", r.adopted)
	}
	if got := r.task(q.ID); got.Stage != store.StageCoding {
		t.Errorf("a task whose session is running was put back in line: %+v", got)
	}
	r.poll()
	if len(r.started) != 0 {
		t.Errorf("a second session started: %v", r.started)
	}
}

func TestRecoveryRequeuesWhenNoSessionLaunched(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	q := r.queue("ENG-1", "x")
	r.interruptAfterLaunch(q)

	r.restart()
	if err := r.flow.RecoverStarts(r.ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if got := r.task(q.ID); got.Stage != store.StageQueued || got.StartError != errInterrupted.Error() {
		t.Fatalf("after recovery: %+v", got)
	}
	r.poll()
	if !slices.Equal(r.started, []string{q.ID}) {
		t.Errorf("started %v", r.started)
	}
}

func TestASessionThatLaunchedDespiteAnErrorIsAdopted(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	q := r.queue("ENG-1", "x")
	var sess *store.Session
	r.flow.startSession = func(ctx context.Context, taskID string) (*store.Session, error) {
		r.started = append(r.started, taskID)
		var err error
		sess, err = r.store.CreateSession(ctx, store.Session{TaskID: taskID, Role: store.SessionRoleMain, Harness: "fake"})
		if err != nil {
			r.t.Fatalf("create session: %v", err)
		}
		r.running = map[string]bool{sess.ID: true}
		return nil, errors.New("record the launch: database is locked")
	}
	r.poll()
	if !slices.Equal(r.adopted, []string{sess.ID}) {
		t.Errorf("adopted %v", r.adopted)
	}
	got := r.task(q.ID)
	if got.Stage != store.StageCoding || got.StartAttempts != 0 || got.StartError != "" {
		t.Errorf("a task whose session is running was counted as a failed start: %+v", got)
	}
	r.now = r.now.Add(time.Hour)
	r.poll()
	if len(r.started) != 1 {
		t.Errorf("a second session started: %v", r.started)
	}
}

func TestTheQuestionAndTheFailedStateAreOneWrite(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	r.startErr = errors.New("tmux: no server")
	q := r.queue("ENG-1", "x")
	for range maxStartAttempts {
		r.poll()
		r.now = r.now.Add(time.Hour)
	}
	events, err := r.store.EventsAfter(r.ctx, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	raised := slices.IndexFunc(events, func(e store.Event) bool { return e.Type == store.EventRequestRaised })
	if raised < 1 {
		t.Fatalf("no question raised: %+v", events)
	}
	var before store.Task
	if err := json.Unmarshal(events[raised-1].Payload, &before); err != nil {
		t.Fatal(err)
	}
	if events[raised-1].Type != store.EventTaskUpdated || before.ID != q.ID || before.Stage != store.StageQueued || before.StartAttempts != maxStartAttempts {
		t.Errorf("the event before the question is %s %+v; want the task queued with %d attempts", events[raised-1].Type, before, maxStartAttempts)
	}
}

func TestTaskViewsReadTheLineOnce(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "concurrency: 2\n")
	if _, err := r.store.CreateTask(r.ctx, store.Task{Title: "by hand", Stage: store.StageCoding, Worktree: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		r.queue(fmt.Sprintf("ENG-%d", i+1), "x")
	}
	tasks, err := r.store.ListTasks(r.ctx, store.TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	views, err := r.flow.TaskViews(r.ctx, tasks)
	if err != nil {
		t.Fatalf("views: %v", err)
	}
	var got []string
	for _, v := range views[1:] {
		got = append(got, v.Reason)
		single := r.view(v.ID)
		if single.State != v.State || single.Reason != v.Reason {
			t.Errorf("%s: list says %s %q, single view %s %q", v.ID, v.State, v.Reason, single.State, single.Reason)
		}
	}
	if want := []string{"Starting", "In line to start", "In line to start"}; !slices.Equal(got, want) {
		t.Errorf("reasons %v, want %v", got, want)
	}
}

func TestAHoldThatLandsAfterTheQueueWasReadStopsTheStart(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	queued := r.queue("ENG-1", "Held late")
	q, err := r.flow.startQueue(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.line) != 1 {
		t.Fatalf("line = %v", q.line)
	}
	hold := map[store.WaitKind][]store.Wait{store.WaitTicket: {{Key: "Backlog", Reason: "Not in Todo (Backlog)"}}}
	if _, err := r.store.UpdateWaits(r.ctx, queued.ID, hold); err != nil {
		t.Fatal(err)
	}
	started, err := r.flow.maybeStart(r.ctx, q.line[0])
	if started || err != nil {
		t.Fatalf("maybeStart = %t, %v", started, err)
	}
	if got := r.task(queued.ID); got.Stage != store.StageQueued || got.StartAttempts != 0 || r.started != nil {
		t.Errorf("a held task: %+v; sessions started for %v", got, r.started)
	}
}

func TestACommentCardDoesNotStopAStart(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	queued := r.queue("ENG-1", "Commented on")
	card, err := linearCommentRequest(*queued, []store.Note{{ID: "n-1", Author: "Alice", Body: "hi"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.CreateRequest(r.ctx, *card); err != nil {
		t.Fatal(err)
	}
	q, err := r.flow.startQueue(r.ctx)
	if err != nil || len(q.line) != 1 {
		t.Fatalf("line = %v, %v", q.line, err)
	}
	started, err := r.flow.maybeStart(r.ctx, q.line[0])
	if !started || err != nil {
		t.Fatalf("maybeStart = %t, %v", started, err)
	}
	if got := r.task(queued.ID); got.Stage != store.StageCoding {
		t.Errorf("stage = %s, want coding", got.Stage)
	}
}

func TestAStartWhoseRepoChangedWaitsForTheNextLook(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	other := gitorigin.New(t)
	r.reconfigure("repos:\n  hopper: {path: %s}\n  other: {path: %s}\n", r.origin.Clone, other.Clone)
	moving := r.queue("ENG-1", "Moving")
	q, err := r.flow.startQueue(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.UpdateTask(r.ctx, moving.ID, func(t *store.Task) error {
		t.Repo = "other"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	started, err := r.flow.maybeStart(r.ctx, q.line[0])
	if started || err != nil {
		t.Fatalf("maybeStart = %t, %v", started, err)
	}
	got := r.task(moving.ID)
	if got.Stage != store.StageQueued || got.Repo != "other" || got.Worktree != "" || got.StartAttempts != 0 || r.started != nil {
		t.Fatalf("a task whose repo changed: %+v; sessions started for %v", got, r.started)
	}

	r.poll()
	got = r.task(moving.ID)
	if got.Stage != store.StageCoding || got.Repo != "other" || got.Worktree != filepath.Join(r.worktrees, "other", "ENG-1") {
		t.Errorf("the next look: %+v", got)
	}
}
