package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/validate"
)

const twoTickets = `name: widgets
repo: hopper
tickets:
  - id: schema
    title: The schema
    acceptance_criteria: [it migrates]
  - id: api
    title: The API
    blocked_by: [schema]
    acceptance_criteria: [it serves]
`

// newPlanTaskRig has the project Hopper tracked, the repo:hopper label in
// Linear, a docs directory, and a plan started under the project.
func newPlanTaskRig(t *testing.T) (*startRig, *fakelinear.Server, *store.Task) {
	t.Helper()
	r := newChatRig(t, "  trellis: {path: /src/trellis}\n")
	fake := r.withLinear()
	fake.AddProject(fakelinear.Project{ID: "proj-1", SlugID: "89204bfeef75", Name: "Hopper"})
	fake.AddLabel("repo:hopper")
	if _, err := r.flow.TrackParent(r.ctx, "89204bfeef75", ""); err != nil {
		t.Fatal(err)
	}
	r.flow.docsDir = t.TempDir()
	p, err := r.flow.CreatePlan(r.ctx, NewPlan{Title: "Widgets", Prompt: "Plan the widgets", Under: "Hopper"})
	if err != nil {
		t.Fatal(err)
	}
	return r, fake, p
}

func (r *startRig) pollPlans() {
	r.t.Helper()
	if err := r.flow.PollPlans(r.ctx); err != nil {
		r.t.Fatalf("poll plans: %v", err)
	}
}

func (r *startRig) lastPending(taskID string) string {
	r.t.Helper()
	pending, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: taskID, State: store.MessagePending})
	if err != nil || len(pending) == 0 {
		r.t.Fatalf("pending messages of %s = %+v, %v", taskID, pending, err)
	}
	return pending[len(pending)-1].Body
}

// raiseSlicing shows a plan doc as the plan's agent and raises its slicing
// card.
func (r *startRig) raiseSlicing(sess *store.Session) string {
	r.t.Helper()
	path := filepath.Join(r.t.TempDir(), "PLAN.md")
	if err := os.WriteFile(path, []byte("# Widgets\n\n## Goal\n\nWidgets.\n"), 0o600); err != nil {
		r.t.Fatal(err)
	}
	doc, err := r.flow.Show(r.ctx, sess.ID, path, "")
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageSlicing, Summary: "The plan"}); !errors.Is(err, validate.ErrInvalid) {
		r.t.Errorf("slicing with no doc: %v", err)
	}
	id, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageSlicing, Summary: "The plan", DocID: doc.ID})
	if err != nil {
		r.t.Fatal(err)
	}
	return id
}

func (r *startRig) approve(id string) {
	r.t.Helper()
	if _, _, err := r.flow.Answer(r.ctx, id, request.Answer{Option: 1}); err != nil {
		r.t.Fatalf("approve %s: %v", id, err)
	}
}

func TestAPlanMovesFromShapingThroughFilingToDone(t *testing.T) {
	t.Parallel()
	r, fake, p := newPlanTaskRig(t)
	issue, _ := fake.Issue(p.Ticket)
	if p.Kind != store.TaskKindPlan || p.Stage != store.StageShaping || issue.State != linear.Backlog || issue.Project != "proj-1" || issue.Description != "Plan the widgets" {
		t.Fatalf("plan %+v, its ticket %+v", p, issue)
	}
	parents, err := r.store.ListParents(r.ctx, store.ParentFilter{})
	if err != nil || !slices.ContainsFunc(parents, func(pa store.Parent) bool { return pa.Ticket == p.Ticket }) {
		t.Fatalf("the plan's ticket is not tracked: %+v, %v", parents, err)
	}

	r.pollPlans()
	p = r.task(p.ID)
	if !slices.Equal(r.started, []string{p.ID}) || p.Worktree != filepath.Join(r.worktrees, planScratchDir, p.Ticket) {
		t.Fatalf("started %v, plan %+v", r.started, p)
	}
	if fi, err := os.Stat(p.Worktree); err != nil || !fi.IsDir() {
		t.Errorf("the plan's directory: %v", err)
	}
	if kickoff := r.lastPending(p.ID); !strings.Contains(kickoff, "Use the `plan` skill for Linear issue "+p.Ticket) || !strings.HasSuffix(kickoff, "Plan the widgets") {
		t.Errorf("kickoff = %q", kickoff)
	}
	r.pollPlans()
	if len(r.started) != 1 {
		t.Errorf("a started plan was started again: %v", r.started)
	}
	sess := r.liveSession(p.ID)

	if _, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageFiling, Summary: "x", Tickets: twoTickets}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("filing from shaping: %v", err)
	}
	if _, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageBen, Summary: "x"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a task's stage on a plan: %v", err)
	}
	slicing := r.raiseSlicing(sess)
	r.approve(slicing)
	if st := r.task(p.ID).Stage; st != store.StageSlicing || !strings.Contains(r.lastPending(p.ID), "Ben approved the plan") {
		t.Fatalf("after approving the plan: stage %s, message %q", st, r.lastPending(p.ID))
	}

	wrong := strings.Replace(twoTickets, "repo: hopper", "repo: hopper\nparent: ENG-999", 1)
	if _, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageFiling, Summary: "x", Tickets: wrong}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("tickets under another parent: %v", err)
	}
	filing, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageFiling, Summary: "Two tickets", Tickets: twoTickets})
	if err != nil {
		t.Fatal(err)
	}
	row, err := r.store.GetPlan(r.ctx, p.ID)
	if err != nil || row.Tickets != twoTickets || row.TicketsDocID == "" {
		t.Fatalf("plan row = %+v, %v", row, err)
	}
	if _, data, err := r.flow.DocRaw(r.ctx, row.TicketsDocID); err != nil || !strings.Contains(string(data), "## 2. The API") || !strings.Contains(string(data), "blocked by schema") {
		t.Errorf("tickets doc = %q, %v", data, err)
	}
	r.approve(filing)
	if st := r.task(p.ID).Stage; st != store.StageFiling {
		t.Fatalf("after approving the tickets: stage %s", st)
	}

	r.pollPlans()
	if st := r.task(p.ID).Stage; st != store.StageImplementing {
		t.Fatalf("after filing: stage %s", st)
	}
	if !strings.Contains(r.lastPending(p.ID), "hopper filed the plan's tickets under "+p.Ticket) {
		t.Errorf("filed message = %q", r.lastPending(p.ID))
	}
	view, err := r.flow.PlanView(r.ctx, *r.task(p.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Tickets) != 2 || view.Tickets[0].ID != "schema" || !slices.Equal(view.Tickets[0].Blocks, []string{view.Tickets[1].Identifier}) ||
		!slices.Equal(view.Tickets[1].BlockedBy, []string{view.Tickets[0].Identifier}) || view.DocID == "" {
		t.Errorf("view = %+v", view)
	}
	var notes []string
	for _, c := range view.Changes {
		notes = append(notes, c.Note)
	}
	want := []string{"Plan started", "Plan doc sent to Ben", "Ben approved the plan", "2 tickets sent to Ben", "Ben approved the tickets; filing them"}
	if len(notes) != len(want)+1 || !slices.Equal(notes[:len(want)], want) || !strings.HasPrefix(notes[len(want)], "Filed 2 tickets under "+p.Ticket) {
		t.Errorf("changelog = %q", notes)
	}

	// The schema's task lands; the API ticket is cancelled in Linear before
	// ingest made it a task.
	parent := slices.IndexFunc(parents, func(pa store.Parent) bool { return pa.Ticket == p.Ticket })
	schema, err := r.store.CreateTask(r.ctx, store.Task{Ticket: view.Tickets[0].Identifier, Title: "The schema", ParentID: parents[parent].ID})
	if err != nil {
		t.Fatal(err)
	}
	r.pollPlans()
	if st := r.task(p.ID).Stage; st != store.StageImplementing {
		t.Fatalf("done with its tickets open: %s", st)
	}
	view, _ = r.flow.PlanView(r.ctx, *r.task(p.ID))
	if view.Tickets[0].TaskID != schema.ID || view.Tickets[0].Stage != string(store.StageQueued) {
		t.Errorf("the schema's row = %+v", view.Tickets[0])
	}
	if _, err := r.store.UpdateTask(r.ctx, schema.ID, func(t *store.Task) error { t.Stage = store.StageLanded; return nil }); err != nil {
		t.Fatal(err)
	}
	shipTask(t, r.store, schema.ID)
	fake.SetState(view.Tickets[1].Identifier, "Canceled")
	r.pollPlans()
	if st := r.task(p.ID).Stage; st != store.StageImplementing {
		t.Fatalf("Linear was read again within a poll: %s", st)
	}
	r.now = r.now.Add(r.flow.config().Linear.Poll)
	r.pollPlans()
	r.writeRetro(sess, p.ID)
	view, _ = r.flow.PlanView(r.ctx, *r.task(p.ID))
	if view.Tickets[1].Finished != "canceled" {
		t.Errorf("the ticket cancelled in Linear shows %+v", view.Tickets[1])
	}

	r.flow.stopSessions = func(ctx context.Context, taskID string) error { return nil }
	closed, err := r.flow.CloseTask(r.ctx, p.ID, CloseOptions{NoLinear: true})
	if err != nil || closed.Stage != store.StageClosed {
		t.Fatalf("close the plan: %+v, %v", closed, err)
	}
	if _, err := os.Stat(p.Worktree); !os.IsNotExist(err) {
		t.Errorf("the plan's directory is left: %v", err)
	}
}

func TestAFailedFilingStaysInFilingUntilBenFilesAgainOrSendsItBack(t *testing.T) {
	t.Parallel()
	r, fake, p := newPlanTaskRig(t)
	r.pollPlans()
	sess := r.liveSession(p.ID)
	r.approve(r.raiseSlicing(sess))
	trellis := strings.Replace(twoTickets, "repo: hopper", "repo: trellis", 1)
	id, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageFiling, Summary: "Two tickets", Tickets: trellis})
	if err != nil {
		t.Fatal(err)
	}
	r.approve(id)

	r.pollPlans()
	if st := r.task(p.ID).Stage; st != store.StageFiling {
		t.Fatalf("a failed filing moved the plan to %s", st)
	}
	row, _ := r.store.GetPlan(r.ctx, p.ID)
	if !strings.Contains(row.FilingError, "repo:trellis") {
		t.Errorf("filing error = %q", row.FilingError)
	}
	card := planFilingCard(t, r, p.ID)
	ops := len(fake.Ops())
	r.pollPlans()
	if len(fake.Ops()) != ops {
		t.Errorf("a failed filing was tried again before Ben answered: %v", fake.Ops()[ops:])
	}

	fake.AddLabel("repo:trellis")
	if _, _, err := r.flow.Answer(r.ctx, card, request.Answer{Option: optionFileAgain}); err != nil {
		t.Fatal(err)
	}
	r.pollPlans()
	if st := r.task(p.ID).Stage; st != store.StageImplementing {
		t.Fatalf("filed again: stage %s", st)
	}

	// Another plan whose filing fails goes back to slicing with the error.
	r2, _, p2 := newPlanTaskRig(t)
	r2.pollPlans()
	sess2 := r2.liveSession(p2.ID)
	r2.approve(r2.raiseSlicing(sess2))
	id, err = r2.flow.ReadyFor(r2.ctx, ReadyCall{SessionID: sess2.ID, Stage: request.StageFiling, Summary: "Two tickets", Tickets: trellis})
	if err != nil {
		t.Fatal(err)
	}
	r2.approve(id)
	r2.pollPlans()
	if _, _, err := r2.flow.Answer(r2.ctx, planFilingCard(t, r2, p2.ID), request.Answer{Option: optionBackToSlicing}); err != nil {
		t.Fatal(err)
	}
	if st := r2.task(p2.ID).Stage; st != store.StageSlicing || !strings.Contains(r2.lastPending(p2.ID), "repo:trellis") {
		t.Errorf("back to slicing: stage %s, message %q", st, r2.lastPending(p2.ID))
	}
}

func planFilingCard(t *testing.T, r *startRig, taskID string) string {
	t.Helper()
	open, err := r.store.ListRequests(r.ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestQuestion})
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range open {
		var q request.Question
		if json.Unmarshal(req.Payload, &q) == nil && q.Action == request.ActionPlanFiling {
			return req.ID
		}
	}
	t.Fatalf("no filing card among %+v", open)
	return ""
}

func TestAReplacementCardStopsAFilingThatHasNotClaimedTheTickets(t *testing.T) {
	t.Parallel()
	r, fake, p := newPlanTaskRig(t)
	r.pollPlans()
	sess := r.liveSession(p.ID)
	r.approve(r.raiseSlicing(sess))
	id, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageFiling, Summary: "Two tickets", Tickets: twoTickets})
	if err != nil {
		t.Fatal(err)
	}
	r.approve(id)
	seen := *r.task(p.ID)

	// The agent replaces the card after the poll read the plan in filing.
	if _, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageFiling, Summary: "Again", Tickets: twoTickets}); err != nil {
		t.Fatal(err)
	}
	if err := r.flow.maybeFilePlan(r.ctx, seen); err != nil {
		t.Fatal(err)
	}
	if created := fake.Created(); len(created) != 1 {
		t.Errorf("filed while the replacement card was open: %v", created)
	}

	// Once a filing has claimed the tickets, a replacement is refused.
	r.approve(lastReady(t, r, p.ID))
	if _, claimed, err := r.flow.claimFiling(r.ctx, p.ID); err != nil || !claimed {
		t.Fatalf("claim: %v, %v", claimed, err)
	}
	if _, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageFiling, Summary: "Again", Tickets: twoTickets}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("replaced a card while filing: %v", err)
	}
}

func TestRefilingRevisesWhatAFailedFilingLeftAndThePlanWaitsOnEveryChild(t *testing.T) {
	t.Parallel()
	r, fake, p := newPlanTaskRig(t)
	r.pollPlans()
	sess := r.liveSession(p.ID)
	r.approve(r.raiseSlicing(sess))
	blocked := strings.Replace(twoTickets, "    blocked_by: [schema]", "    blocked_by: [schema, ENG-99]", 1)
	id, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageFiling, Summary: "Two tickets", Tickets: blocked})
	if err != nil {
		t.Fatal(err)
	}
	r.approve(id)
	r.pollPlans()
	view, err := r.flow.PlanView(r.ctx, *r.task(p.ID))
	if err != nil || len(view.Tickets) != 2 {
		t.Fatalf("the tickets a failed filing left = %+v, %v", view, err)
	}

	if _, _, err := r.flow.Answer(r.ctx, planFilingCard(t, r, p.ID), request.Answer{Option: optionBackToSlicing}); err != nil {
		t.Fatal(err)
	}
	revised := strings.Replace(twoTickets, "title: The API", "title: The public API", 1)
	id, err = r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageFiling, Summary: "Fixed", Tickets: revised})
	if err != nil {
		t.Fatal(err)
	}
	r.approve(id)
	r.pollPlans()
	if st := r.task(p.ID).Stage; st != store.StageImplementing {
		t.Fatalf("filed again: %s", st)
	}
	view, _ = r.flow.PlanView(r.ctx, *r.task(p.ID))
	api := view.Tickets[1]
	if issue, _ := fake.Issue(api.Identifier); issue.Title != "The public API" || issue.State != "Todo" {
		t.Errorf("the reused ticket in Linear = %+v", issue)
	}
	if len(fake.Created()) != 3 {
		t.Errorf("filed again as new tickets: %v", fake.Created())
	}

	// A child filed under the plan's ticket some other way keeps it open.
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-50", Title: "Extra", State: "Backlog", Parent: p.Ticket})
	for _, ft := range view.Tickets {
		fake.SetState(ft.Identifier, "Done")
	}
	r.now = r.now.Add(r.flow.config().Linear.Poll)
	r.pollPlans()
	if st := r.task(p.ID).Stage; st != store.StageImplementing {
		t.Fatalf("done with ENG-50 open: %s", st)
	}
	view, _ = r.flow.PlanView(r.ctx, *r.task(p.ID))
	if !slices.ContainsFunc(view.Tickets, func(tv PlanTicketView) bool { return tv.Identifier == "ENG-50" && tv.Finished == "" }) {
		t.Errorf("the page lacks the open child: %+v", view.Tickets)
	}
	fake.SetState("ENG-50", "Canceled")
	r.now = r.now.Add(r.flow.config().Linear.Poll)
	r.pollPlans()
	r.writeRetro(sess, p.ID)
}

func lastReady(t *testing.T, r *startRig, taskID string) string {
	t.Helper()
	open, err := r.store.ListRequests(r.ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestReview})
	if err != nil || len(open) == 0 {
		t.Fatalf("open reviews of %s = %+v, %v", taskID, open, err)
	}
	return open[len(open)-1].ID
}

func TestAPlanWithEveryKnownTaskLandedWaitsOnAChildOnlyLinearHas(t *testing.T) {
	t.Parallel()
	r, fake, p := newPlanTaskRig(t)
	r.pollPlans()
	sess := r.liveSession(p.ID)
	r.approve(r.raiseSlicing(sess))
	id, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageFiling, Summary: "Two tickets", Tickets: twoTickets})
	if err != nil {
		t.Fatal(err)
	}
	r.approve(id)
	r.pollPlans()
	parents, err := r.store.ListParents(r.ctx, store.ParentFilter{})
	if err != nil {
		t.Fatal(err)
	}
	parent := parents[slices.IndexFunc(parents, func(pa store.Parent) bool { return pa.Ticket == p.Ticket })]
	view, _ := r.flow.PlanView(r.ctx, *r.task(p.ID))
	for _, tv := range view.Tickets {
		child, err := r.store.CreateTask(r.ctx, store.Task{Ticket: tv.Identifier, Title: tv.Title, ParentID: parent.ID, Stage: store.StageLanded})
		if err != nil {
			t.Fatal(err)
		}
		shipTask(t, r.store, child.ID)
	}
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-50", Title: "Extra", State: "Backlog", Parent: p.Ticket})

	r.pollPlans()
	if st := r.task(p.ID).Stage; st != store.StageImplementing {
		t.Fatalf("done before Linear was read again: %s", st)
	}
	r.now = r.now.Add(r.flow.config().Linear.Poll)
	r.pollPlans()
	if st := r.task(p.ID).Stage; st != store.StageImplementing {
		t.Fatalf("done with ENG-50 open in Linear: %s", st)
	}
	fake.SetState("ENG-50", "Canceled")
	r.now = r.now.Add(r.flow.config().Linear.Poll)
	r.pollPlans()
	r.writeRetro(sess, p.ID)
}

// writeRetro checks that the plan's agent was asked for the retro, once,
// writes it, and checks that it moved the plan to done.
func (r *startRig) writeRetro(sess *store.Session, planID string) {
	r.t.Helper()
	if st := r.task(planID).Stage; st != store.StageImplementing {
		r.t.Fatalf("before the retro: %s", st)
	}
	if body := r.lastPending(planID); !strings.Contains(body, "hopper plan retro --doc") {
		r.t.Fatalf("the agent was not asked for the retro: %q", body)
	}
	retros, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: planID, Kind: MessagePlanRetro})
	if err != nil || len(retros) != 1 {
		r.t.Fatalf("retro messages = %+v, %v", retros, err)
	}
	path := filepath.Join(r.t.TempDir(), "RETRO.md")
	if err := os.WriteFile(path, []byte("# Retro\n\nIt went fine.\n"), 0o600); err != nil {
		r.t.Fatal(err)
	}
	doc, err := r.flow.Show(r.ctx, sess.ID, path, "")
	if err != nil {
		r.t.Fatal(err)
	}
	done, err := r.flow.PlanRetro(r.ctx, sess.ID, doc.ID)
	if err != nil || done.Stage != store.StageDone {
		r.t.Fatalf("retro: %+v, %v", done, err)
	}
	if view, err := r.flow.PlanView(r.ctx, *done); err != nil || view.RetroDocID != doc.ID {
		r.t.Errorf("the page's retro = %+v, %v", view, err)
	}
}
