package workflow

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/validate"
)

func (r *startRig) tracksTicket(ticket string) bool {
	r.t.Helper()
	parents, err := r.store.ListParents(r.ctx, store.ParentFilter{})
	if err != nil {
		r.t.Fatal(err)
	}
	return slices.ContainsFunc(parents, func(p store.Parent) bool { return p.Ticket == ticket })
}

func TestAQueuedTaskMadeAPlanStartsAsOne(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-5", Title: "Widgets", State: "Todo"})
	queued := r.queue("ENG-5", "Widgets")

	planned, err := r.flow.MakePlan(r.ctx, queued.ID, "Keep it to two tickets")
	if err != nil {
		t.Fatal(err)
	}
	if planned.Kind != store.TaskKindPlan || planned.Stage != store.StageShaping || planned.Ticket != "ENG-5" {
		t.Fatalf("planned = %+v", planned)
	}
	if !r.tracksTicket("ENG-5") {
		t.Error("the task's ticket is not tracked as the plan's parent")
	}
	if _, err := r.flow.MakePlan(r.ctx, queued.ID, ""); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("making a plan a plan: %v", err)
	}

	r.poll()
	if len(r.started) != 0 {
		t.Fatalf("the start loop started a plan as a task: %v", r.started)
	}
	r.pollPlans()
	p := r.task(queued.ID)
	if !slices.Equal(r.started, []string{p.ID}) || p.Worktree == "" || p.Repo != "hopper" {
		t.Fatalf("started %v, plan %+v", r.started, p)
	}
	kickoff := r.lastPending(p.ID)
	if !strings.Contains(kickoff, "Use the `plan` skill for Linear issue ENG-5") || !strings.Contains(kickoff, "Plan the work ENG-5 describes") ||
		!strings.HasSuffix(kickoff, "Keep it to two tickets") {
		t.Errorf("kickoff = %q", kickoff)
	}
}

func TestACodingTaskMadeAPlanKeepsItsSession(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-6", Title: "Gears", State: "In Progress"})
	coding := r.queue("ENG-6", "Gears")
	r.poll()
	coding = r.task(coding.ID)
	sess := r.liveSession(coding.ID)
	if coding.Stage != store.StageCoding {
		t.Fatalf("stage = %s", coding.Stage)
	}

	planned, err := r.flow.MakePlan(r.ctx, coding.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if planned.Kind != store.TaskKindPlan || planned.Stage != store.StageShaping || planned.Worktree != coding.Worktree || planned.Branch != coding.Branch {
		t.Fatalf("planned = %+v, was %+v", planned, coding)
	}
	if !r.tracksTicket("ENG-6") {
		t.Error("the task's ticket is not tracked as the plan's parent")
	}
	pending, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: coding.ID, State: store.MessagePending})
	if err != nil {
		t.Fatal(err)
	}
	last := pending[len(pending)-1]
	if last.Kind != MessageMadePlan || !strings.Contains(last.Body, "Stop coding") || !strings.Contains(last.Body, "Use the `plan` skill for Linear issue ENG-6") {
		t.Errorf("message = %+v", last)
	}
	if p, err := r.store.GetPlan(r.ctx, coding.ID); err != nil || !strings.Contains(p.Prompt, "ENG-6") {
		t.Errorf("plan = %+v, %v", p, err)
	}

	r.pollPlans()
	if len(r.started) != 1 {
		t.Errorf("the plan started a second session: %v", r.started)
	}
	if err := r.flow.AfterTurnEnd(r.ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	if st := r.task(coding.ID).Stage; st != store.StageShaping {
		t.Errorf("after the coder's turn ended the plan is in %s", st)
	}
}

func TestOnlyAQueuedOrCodingTaskWithATicketBecomesAPlan(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "")
	r.withLinear()
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	inReview := r.queue("ENG-7", "Sprockets")
	r.setStage(inReview.ID, store.StageReview)
	noTicket := r.queue("", "Untitled")
	for _, id := range []string{chat.ID, inReview.ID, noTicket.ID} {
		if _, err := r.flow.MakePlan(r.ctx, id, ""); !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("make %s a plan: %v", id, err)
		}
	}
	if _, err := r.flow.MakePlan(r.ctx, "task_nope", ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown task: %v", err)
	}
}

func TestPromoteAChatToAPlan(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	sess := r.liveSession(chat.ID)
	started := len(r.started)

	promoted, err := r.flow.Promote(r.ctx, Promotion{SessionID: sess.ID, Title: "Plan the gears", Parent: "ENG-1", Plan: true})
	if err != nil {
		t.Fatal(err)
	}
	if promoted.Kind != store.TaskKindPlan || promoted.Stage != store.StageShaping || promoted.Ticket != "ENG-2" || promoted.Worktree != chat.Worktree {
		t.Fatalf("promoted = %+v", promoted)
	}
	if !r.tracksTicket("ENG-2") {
		t.Error("the plan's ticket is not tracked")
	}
	if _, err := r.store.GetPlan(r.ctx, chat.ID); err != nil {
		t.Errorf("plan row: %v", err)
	}
	if _, err := r.store.GetAgent(r.ctx, chat.ID, store.SessionRoleReview); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a plan got a reviewer: %v", err)
	}
	if body := r.lastPending(chat.ID); !strings.Contains(body, "This chat is now a plan on ENG-2") || !strings.Contains(body, "Use the `plan` skill") {
		t.Errorf("message = %q", body)
	}
	r.pollPlans()
	if len(r.started) != started {
		t.Errorf("the plan's chat session was started again: %v", r.started)
	}
}

func TestAQueuedTaskWhoseLaunchFailedStartsWithThePlanKickoff(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-5", Title: "Widgets", State: "Todo"})
	queued := r.queue("ENG-5", "Widgets")
	r.startErr = errors.New("tmux is down")
	r.poll()
	if st := r.task(queued.ID).Stage; st != store.StageQueued {
		t.Fatalf("after a failed launch the task is in %s", st)
	}
	r.startErr = nil

	if _, err := r.flow.MakePlan(r.ctx, queued.ID, "Keep it small"); err != nil {
		t.Fatal(err)
	}
	r.pollPlans()
	pending, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: queued.ID, State: store.MessagePending})
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending = %+v, %v", pending, err)
	}
	if body := pending[0].Body; !strings.Contains(body, "Use the `plan` skill for Linear issue ENG-5") || !strings.HasSuffix(body, "Keep it small") ||
		!strings.Contains(body, r.task(queued.ID).Worktree) {
		t.Errorf("kickoff = %q", body)
	}
}

func TestACodingTaskWhoseSessionHasNotLaunchedIsNotMadeAPlan(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-6", Title: "Gears", State: "Todo"})
	starting := r.queue("ENG-6", "Gears")
	r.setStage(starting.ID, store.StageCoding)

	if _, err := r.flow.MakePlan(r.ctx, starting.ID, ""); !errors.Is(err, validate.ErrInvalid) {
		t.Fatalf("make a starting task a plan: %v", err)
	}
	if got := r.task(starting.ID); got.Kind != store.TaskKindTask {
		t.Errorf("task = %+v", got)
	}
	r.pollPlans()
	if len(r.started) != 0 {
		t.Errorf("a plan session started beside the coder's: %v", r.started)
	}
}

func TestAQueuedTaskWithNoRepoBecomesAPlanInAScratchDirectory(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-8", Title: "Bolts", State: "Todo"})
	unlabeled, err := r.store.CreateTask(r.ctx, store.Task{Kind: store.TaskKindTask, Stage: store.StageQueued, Ticket: "ENG-8", Title: "Bolts"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := r.flow.MakePlan(r.ctx, unlabeled.ID, ""); err != nil {
		t.Fatal(err)
	}
	r.pollPlans()
	p := r.task(unlabeled.ID)
	if p.Repo != "" || p.Worktree != r.flow.planScratch(*p) || !slices.Equal(r.started, []string{p.ID}) {
		t.Fatalf("plan %+v, started %v", p, r.started)
	}
	if kickoff := r.lastPending(p.ID); !strings.Contains(kickoff, "a scratch directory, not a repo, "+p.Worktree) {
		t.Errorf("kickoff = %q", kickoff)
	}
}
