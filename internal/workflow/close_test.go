package workflow

import (
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

func TestClosingByHandStopsCancelsRemovesAndMoves(t *testing.T) {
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
	for _, tt := range []struct {
		name      string
		state     string
		o         CloseOptions
		wantState string
		keepsTree bool
	}{
		{"keep the worktree", "In Progress", CloseOptions{KeepWorktree: true}, "Validation", true},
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
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(nil))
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

func TestACloseIsRefusedIfTheTaskMovedMeanwhile(t *testing.T) {
	r := newPRRig(t, "reviewers: skip")
	r.setStage(r.task.ID, store.StageCoding)
	step, err := r.flow.closeTask(r.ctx, r.task.ID, closeOptions{CloseOptions: CloseOptions{KeepWorktree: true, NoLinear: true}})
	if err != nil {
		t.Fatal(err)
	}
	r.setStage(r.task.ID, store.StageReview)
	if err := r.store.InTx(r.ctx, func(tx store.Tx) error { return step(r.ctx, tx) }); !errors.Is(err, validate.ErrInvalid) {
		t.Fatalf("closing a task that moved on: %v", err)
	}
	if got := r.task0(r.task.ID); got.Stage != store.StageReview {
		t.Errorf("stage = %s", got.Stage)
	}
}

func TestWithin(t *testing.T) {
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
