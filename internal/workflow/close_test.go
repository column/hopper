package workflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

func TestClosingByHandStopsCancelsRemovesAndMoves(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.deliverAll()
	r.apply(pr.Status{})
	r.apply(pr.Status{})
	question := r.only(store.RequestQuestion)
	worktree := r.task.Worktree

	closed, err := r.flow.CloseTask(r.ctx, r.task.ID, CloseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if closed.Stage != store.StageClosed || closed.ClosedAt.IsZero() {
		t.Errorf("task = %+v, want closed", closed)
	}
	if !slices.Equal(r.stopped, []string{r.task.ID}) {
		t.Errorf("stopped %v", r.stopped)
	}
	if got, err := r.store.GetRequest(r.ctx, question.ID); err != nil || got.State != store.RequestCancelled {
		t.Errorf("question = %+v, %v; want cancelled", got, err)
	}
	if _, err := os.Stat(worktree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree still there: %v", err)
	}
	if out := r.origin.Git(r.origin.Clone, "branch", "--list", r.task.Branch); out != "" {
		t.Errorf("local branch still there: %q", out)
	}
	if got := r.linear.State("ENG-1"); got != "Validation" {
		t.Errorf("ENG-1 is %s", got)
	}
	if posted := r.linear.Posted(); len(posted) != 0 {
		t.Errorf("a close by hand posted %+v", posted)
	}
	if _, err := r.flow.CloseTask(r.ctx, r.task.ID, CloseOptions{}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("closing it again: %v", err)
	}
	if moves := r.linear.Moves(); len(moves) != 1 {
		t.Errorf("moves = %+v", moves)
	}
}

func TestClosingByHandOptionsAndTheTicketGuard(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name      string
		state     string
		o         CloseOptions
		wantState string
		keepsTree bool
	}{
		{"keep the worktree", "In Progress", CloseOptions{WorktreeChoice: WorktreeChoice{KeepWorktree: true}}, "Validation", true},
		{"no linear", "In Progress", CloseOptions{NoLinear: true}, "In Progress", false},
		{"a done ticket stays done", "Done", CloseOptions{}, "Done", false},
		{"a cancelled ticket stays cancelled", "Canceled", CloseOptions{}, "Canceled", false},
		{"a ticket already in validation", "Validation", CloseOptions{}, "Validation", false},
		{"a todo ticket moves forward", "Todo", CloseOptions{}, "Validation", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newPRRig(t, "reviewers: skip")
			r.linear.SetState("ENG-1", tt.state)
			before := len(r.linear.Moves())
			if _, err := r.flow.CloseTask(r.ctx, r.task.ID, tt.o); err != nil {
				t.Fatal(err)
			}
			if got := r.linear.State("ENG-1"); got != tt.wantState {
				t.Errorf("ENG-1 is %s, want %s", got, tt.wantState)
			}
			if tt.state == tt.wantState && len(r.linear.Moves()) != before {
				t.Errorf("moves = %+v, want none", r.linear.Moves())
			}
			_, err := os.Stat(r.task.Worktree)
			if kept := err == nil; kept != tt.keepsTree {
				t.Errorf("worktree kept = %v (%v), want %v", kept, err, tt.keepsTree)
			}
			if r.task0(r.task.ID).Stage != store.StageClosed {
				t.Error("not closed")
			}
		})
	}
}

func TestClosingByHandRefusesAnOpenPR(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(nil))
	if why, err := r.flow.CloseBlocked(r.ctx, *r.task0(r.task.ID)); err != nil || !strings.Contains(why, "has PR #7 open") {
		t.Errorf("close blocked = %q, %v; want PR #7", why, err)
	}
	if _, err := r.flow.CloseTask(r.ctx, r.task.ID, CloseOptions{}); !errors.Is(err, validate.ErrInvalid) {
		t.Fatalf("close with PR #7 open: %v", err)
	}
	if got := r.task0(r.task.ID); got.Stage != store.StagePR || len(r.stopped) != 0 || r.linear.State("ENG-1") != "In Progress" {
		t.Errorf("a refused close did something: stage %s, stopped %v, ENG-1 %s", got.Stage, r.stopped, r.linear.State("ENG-1"))
	}
	r.apply(openPR(func(s *pr.Status) { s.State = pr.Closed }))
	if _, err := r.flow.CloseTask(r.ctx, r.task.ID, CloseOptions{}); err != nil {
		t.Errorf("close once the PR is closed on GitHub: %v", err)
	}
}

func TestClosingADirTaskLeavesBensDirectory(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	dir := t.TempDir()
	task, err := r.store.CreateTask(r.ctx, store.Task{Kind: store.TaskKindTask, Title: "In a directory", Stage: store.StageCoding, Worktree: dir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.flow.CloseTask(r.ctx, task.ID, CloseOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("the task's directory is gone: %v", err)
	}
	if got := r.task0(task.ID); got.Stage != store.StageClosed {
		t.Errorf("stage = %s", got.Stage)
	}
}

func TestClosingByHandAsksGitHubForAnOpenPR(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.gh.list = `[{"number":9,"url":"https://github.com/column/hopper/pull/9","state":"OPEN"}]`
	if _, err := r.flow.CloseTask(r.ctx, r.task.ID, CloseOptions{}); !errors.Is(err, validate.ErrInvalid) {
		t.Fatalf("close with an open PR the watcher has not seen: %v", err)
	}
	r.gh.fail = "pr list"
	if _, err := r.flow.CloseTask(r.ctx, r.task.ID, CloseOptions{}); err == nil {
		t.Fatal("a close went through with GitHub unreachable")
	}
	if len(r.stopped) != 0 || r.linear.State("ENG-1") != "In Progress" {
		t.Errorf("a refused close did something: stopped %v, ENG-1 %s", r.stopped, r.linear.State("ENG-1"))
	}
	r.gh.fail = ""
	r.gh.list = `[{"number":9,"url":"https://github.com/column/hopper/pull/9","state":"MERGED"}]`
	if _, err := r.flow.CloseTask(r.ctx, r.task.ID, CloseOptions{}); err != nil {
		t.Errorf("close after the merge: %v", err)
	}
}

func TestClosingADirTaskInsideWorktreesDirLeavesIt(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	other := r.task.Worktree
	task, err := r.store.CreateTask(r.ctx, store.Task{Kind: store.TaskKindTask, Title: "In another task's worktree", Stage: store.StageCoding, Worktree: other})
	if err != nil {
		t.Fatal(err)
	}
	if state, removes := r.flow.ClosePlan(*task); state != "" || removes {
		t.Errorf("plan = %q, %v; want no move and no removal", state, removes)
	}
	if _, err := r.flow.CloseTask(r.ctx, task.ID, CloseOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("ENG-1's worktree is gone: %v", err)
	}
	if state, removes := r.flow.ClosePlan(*r.task); state != "Validation" || !removes {
		t.Errorf("ENG-1's plan = %q, %v", state, removes)
	}
}

func TestACloseIsRefusedIfAPROpenedMeanwhile(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.setStage(r.task.ID, store.StageCoding)
	step, err := r.flow.closeTask(r.ctx, r.task.ID, closeOptions{CloseOptions: CloseOptions{WorktreeChoice: WorktreeChoice{KeepWorktree: true}, NoLinear: true}})
	if err != nil {
		t.Fatal(err)
	}
	r.setStage(r.task.ID, store.StagePR)
	if err := r.store.InTx(r.ctx, func(tx store.Tx) error { return step(r.ctx, tx) }); !errors.Is(err, validate.ErrInvalid) {
		t.Fatalf("closing a task whose PR opened meanwhile: %v", err)
	}
	if got := r.task0(r.task.ID); got.Stage != store.StagePR {
		t.Errorf("stage = %s", got.Stage)
	}
}

// TestACloseOutlastsTheCoderFinishing closes a task by hand while its coder
// ends its turn and hands it to the agent review: the close still closes it,
// and no reviewer starts in the worktree it removes.
func TestACloseOutlastsTheCoderFinishing(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.setStage(r.task.ID, store.StageCoding)
	var started []string
	r.flow.startReviewer = func(_ context.Context, taskID string) (*store.Session, error) {
		started = append(started, taskID)
		return &store.Session{ID: "s-review"}, nil
	}
	stop := r.flow.stopSessions
	r.flow.stopSessions = func(ctx context.Context, taskID string) error {
		if err := stop(ctx, taskID); err != nil {
			return err
		}
		r.setStage(taskID, store.StageReview)
		if err := r.store.InTx(ctx, func(tx store.Tx) error {
			return tx.SaveLoop(ctx, &store.Loop{TaskID: taskID, Round: 1, Phase: store.LoopPhaseAgent, WaitingOn: store.WaitingOnReviewer})
		}); err != nil {
			return err
		}
		return r.flow.PollReviewers(ctx)
	}
	closed, err := r.flow.CloseTask(r.ctx, r.task.ID, CloseOptions{WorktreeChoice: WorktreeChoice{Discard: true}, NoLinear: true})
	if err != nil {
		t.Fatalf("close as the coder finished: %v", err)
	}
	if closed.Stage != store.StageClosed {
		t.Errorf("stage = %s", closed.Stage)
	}
	if len(started) != 0 {
		t.Errorf("a reviewer started during the close: %v", started)
	}
	if r.flow.isClosing(r.task.ID) {
		t.Error("the task is still marked closing")
	}
}

func TestWithin(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]bool{
		"/w/hopper/ENG-1":    true,
		"/w/../x":            false,
		"/w":                 false,
		"/w/":                false,
		"/work/hopper/ENG-1": false,
		"/x/ENG-1":           false,
	} {
		if got := within("/w", path); got != want {
			t.Errorf("within(/w, %s) = %v, want %v", path, got, want)
		}
	}
	if within("", "/w/x") {
		t.Error("an empty worktrees_dir holds everything")
	}
}

func TestClosingByHandWithUnpushedWorkKeepsOrDiscardsIt(t *testing.T) {
	t.Parallel()
	commit := func(r *prRig) {
		r.origin.Git(r.task.Worktree, "add", "-A")
		r.origin.Git(r.task.Worktree, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "work")
	}
	for _, work := range []struct {
		name string
		do   func(r *prRig)
		want string
	}{
		{"uncommitted changes", func(*prRig) {}, "has 1 uncommitted change, which closing would delete"},
		{"a commit no remote has", commit, "has 1 commit on %s not on any remote"},
	} {
		for _, choice := range []WorktreeChoice{{KeepWorktree: true}, {Discard: true}} {
			t.Run(work.name+" "+choiceName(choice), func(t *testing.T) {
				r := newPRRig(t, "reviewers: skip")
				if err := os.WriteFile(filepath.Join(r.task.Worktree, "work.txt"), []byte("x\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				work.do(r)
				want := work.want
				if strings.Contains(want, "%s") {
					want = fmt.Sprintf(want, r.task.Branch)
				}
				if got, err := r.flow.Unpushed(r.ctx, r.task.ID); err != nil || !strings.Contains(want, got) {
					t.Errorf("unpushed = %q, %v", got, err)
				}
				_, err := r.flow.CloseTask(r.ctx, r.task.ID, CloseOptions{})
				if !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), want) ||
					!strings.Contains(err.Error(), "--discard") || !strings.Contains(err.Error(), "--keep-worktree") {
					t.Fatalf("close = %v, want a refusal naming the work, --discard and --keep-worktree", err)
				}
				if task := r.task0(r.task.ID); task.Stage == store.StageClosed || len(r.stopped) != 0 {
					t.Errorf("task = %s, stopped %v; want it left alone", task.Stage, r.stopped)
				}
				if _, err := os.Stat(filepath.Join(r.task.Worktree, "work.txt")); err != nil {
					t.Errorf("the work is gone: %v", err)
				}

				closed, err := r.flow.CloseTask(r.ctx, r.task.ID, CloseOptions{WorktreeChoice: choice})
				if err != nil || closed.Stage != store.StageClosed {
					t.Fatalf("close = %+v, %v", closed, err)
				}
				_, statErr := os.Stat(filepath.Join(r.task.Worktree, "work.txt"))
				branch := r.origin.Git(r.origin.Clone, "branch", "--list", r.task.Branch)
				if choice.KeepWorktree && (statErr != nil || branch == "") {
					t.Errorf("keeping the worktree lost the work: %v, branch %q", statErr, branch)
				}
				if choice.Discard && (!errors.Is(statErr, os.ErrNotExist) || branch != "") {
					t.Errorf("discarding left the worktree (%v) or branch %q", statErr, branch)
				}
			})
		}
	}
}

func choiceName(c WorktreeChoice) string {
	if c.Discard {
		return "discard"
	}
	return "keep"
}

func TestClosingByHandRefusesBothKeepAndDiscard(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	_, err := r.flow.CloseTask(r.ctx, r.task.ID, CloseOptions{WorktreeChoice: WorktreeChoice{KeepWorktree: true, Discard: true}})
	if !errors.Is(err, validate.ErrInvalid) {
		t.Fatalf("close = %v", err)
	}
}

func TestClosingByHandRemovesPushedWork(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	if err := os.WriteFile(filepath.Join(r.task.Worktree, "work.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.origin.Git(r.task.Worktree, "add", "-A")
	r.origin.Git(r.task.Worktree, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "work")
	r.origin.Git(r.task.Worktree, "push", "-q", "origin", r.task.Branch)
	if got, err := r.flow.Unpushed(r.ctx, r.task.ID); err != nil || got != "" {
		t.Errorf("unpushed = %q, %v", got, err)
	}
	if _, err := r.flow.CloseTask(r.ctx, r.task.ID, CloseOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.task.Worktree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree still there: %v", err)
	}
}

// closeCardOf lands and deploys the harness's task, takes its retro, and
// returns the close card that leaves for Ben.
func closeCardOf(t *testing.T, h *harness) store.Request {
	t.Helper()
	h.landAndDeploy()
	takeRetro(t, h.store, h.flow, h.task.ID, nil)
	i := slices.IndexFunc(h.open(), func(r store.Request) bool { return r.Type == store.RequestClose })
	if i < 0 {
		t.Fatalf("open = %+v, want the close card", h.open())
	}
	return h.open()[i]
}

// TestReadyWaitsWhileBensCloseCardCloses: the coder's hopper ready during
// the close Ben's card started is refused, so the task does not move on
// while its sessions and worktree are torn down.
func TestReadyWaitsWhileBensCloseCardCloses(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	card := closeCardOf(t, h)
	var readyErr error
	h.flow.stopSessions = func(ctx context.Context, _ string) error {
		_, readyErr = h.flow.ReadyFor(ctx, ReadyCall{SessionID: h.sess.ID, Stage: request.StageCoding})
		return nil
	}
	h.flow.linear = nil
	if _, _, err := h.flow.Answer(h.ctx, card.ID, request.Answer{Option: request.OptionClose}); err != nil {
		t.Fatal(err)
	}
	wantInvalid(t, readyErr, "hopper is closing "+h.task.ID)
	if got := h.task0(); got.Stage != store.StageClosed {
		t.Errorf("stage = %s, want closed", got.Stage)
	}
}

// TestBensCloseCardWaitsForAReady: Ben's close answered while the coder's
// hopper ready holds the task is refused and leaves the card open, so the
// close does not tear the task down mid-ready.
func TestBensCloseCardWaitsForAReady(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	card := closeCardOf(t, h)
	if !h.flow.claim(closeClaim(h.task.ID)) {
		t.Fatal("the close claim was taken")
	}
	stopped := false
	h.flow.stopSessions = func(context.Context, string) error { stopped = true; return nil }
	h.flow.linear = nil
	_, _, err := h.flow.Answer(h.ctx, card.ID, request.Answer{Option: request.OptionClose})
	wantInvalid(t, err, "is busy")
	if stopped {
		t.Error("the close stopped the sessions while the ready held the task")
	}
	if got := h.task0(); got.Stage == store.StageClosed {
		t.Error("the task closed while the ready held it")
	}
	if got := h.request(card.ID); got.State != store.RequestOpen {
		t.Errorf("the close card is %s, want it open to answer again", got.State)
	}
	h.flow.release(closeClaim(h.task.ID))
	if _, _, err := h.flow.Answer(h.ctx, card.ID, request.Answer{Option: request.OptionClose}); err != nil {
		t.Fatalf("answering again once the ready finished: %v", err)
	}
	if got := h.task0(); got.Stage != store.StageClosed {
		t.Errorf("stage = %s, want closed", got.Stage)
	}
}

// TestAStaleCloseAnswerLeavesATaskBackInCoding: a ready that cancels the
// close card after Answer read it open, and finishes before the close takes
// the claim, leaves the answer stale: it is refused before any teardown.
func TestAStaleCloseAnswerLeavesATaskBackInCoding(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	card := closeCardOf(t, h)
	shape, err := request.Decode(card.Type, card.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.ReadyFor(h.ctx, ReadyCall{SessionID: h.sess.ID, Stage: request.StageCoding}); err != nil {
		t.Fatal(err)
	}
	stopped := false
	h.flow.stopSessions = func(context.Context, string) error { stopped = true; return nil }
	h.flow.linear = nil
	_, err = h.flow.answerPRCard(h.ctx, card, shape, request.Answer{Option: request.OptionClose})
	wantInvalid(t, err, "already cancelled")
	if stopped {
		t.Error("the stale close stopped the task's sessions")
	}
	got := h.task0()
	if got.Stage != store.StageCoding {
		t.Errorf("stage = %s, want coding", got.Stage)
	}
	if _, err := os.Stat(got.Worktree); err != nil {
		t.Errorf("the worktree is gone: %v", err)
	}
}
