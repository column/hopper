package workflow

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/column/hopper/internal/checks"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
)

func (l *livingPlan) summaries() []PlanSummary {
	l.t.Helper()
	open, err := l.store.ListTasks(l.ctx, store.TaskFilter{})
	if err != nil {
		l.t.Fatal(err)
	}
	views, err := l.flow.TaskViews(l.ctx, open)
	if err != nil {
		l.t.Fatal(err)
	}
	sums, err := l.flow.PlanSummaries(l.ctx, views)
	if err != nil {
		l.t.Fatal(err)
	}
	return sums
}

// TestHomeSummarizesEachPlan: a plan's summary counts its tickets by step
// as its page does, the cards waiting on Ben across it, and its brief.
func TestHomeSummarizesEachPlan(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	schema, _ := l.child(0, store.StageLanded)
	coding, sess := l.child(1, store.StageCoding)
	shipTask(t, l.store, schema.ID)
	if _, err := l.flow.Ask(l.ctx, sess.ID, request.Question{Text: "Which table?", Options: []string{"a", "b"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.store.UpdateBrief(l.ctx, l.plan.ID, store.EventBriefUpdated, func(b *store.Brief) error {
		b.Goal, b.Where, b.Next = "Ship it", "Schema landed", "Review the API"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	sums := l.summaries()
	if len(sums) != 1 {
		t.Fatalf("summaries = %+v", sums)
	}
	s := sums[0]
	if s.TaskID != l.plan.ID || s.Ticket != l.plan.Ticket || s.Where != "Schema landed" || s.Goal != "Ship it" || s.Next != "Review the API" {
		t.Errorf("summary = %+v", s)
	}
	view, err := l.flow.PlanView(l.ctx, *l.task(l.plan.ID))
	if err != nil {
		t.Fatal(err)
	}
	if want := []StepCount{{task.StepCoding, 1}, {task.StepDone, 1}}; !equalCounts(s.Steps, want) || !equalCounts(view.Steps, want) {
		t.Errorf("counts = %+v on home, %+v on the plan, want %+v", s.Steps, view.Steps, want)
	}
	if s.Waiting != 1 {
		t.Errorf("waiting = %d, want the coder's question", s.Waiting)
	}
	if want := []string{schema.ID, coding.ID}; !slices.Equal(s.Tickets, want) {
		t.Errorf("tickets = %v, want %v", s.Tickets, want)
	}
	if len(s.Reopened) != 0 {
		t.Errorf("reopened = %v on an open plan", s.Reopened)
	}
}

// TestHomeDropsADonePlanUnlessSomethingWaits: a plan that reached done
// leaves home, as it does when Ben closes it, unless a later check reopened
// one of its tickets, which it names, or a card of its own waits on Ben.
func TestHomeDropsADonePlanUnlessSomethingWaits(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	first, _ := l.child(0, store.StageLanded)
	second, _ := l.child(1, store.StageLanded)
	shipTask(t, l.store, first.ID)
	shipTask(t, l.store, second.ID)
	closed := time.Now()
	for _, id := range []string{first.ID, second.ID} {
		if _, err := l.store.UpdateTask(l.ctx, id, func(t *store.Task) error {
			t.ClosedAt = closed
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.store.UpdateTask(l.ctx, l.plan.ID, func(t *store.Task) error {
		t.Stage = store.StageDone
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if sums := l.summaries(); len(sums) != 0 {
		t.Fatalf("a done plan with every ticket done is listed: %+v", sums)
	}

	if _, err := l.flow.Ask(l.ctx, l.planner.ID, request.Question{Text: "Close it?", Options: []string{"Yes", "No"}}); err != nil {
		t.Fatal(err)
	}
	if sums := l.summaries(); len(sums) != 1 || sums[0].Waiting != 1 {
		t.Fatalf("summaries = %+v, want the done plan while its card waits", sums)
	}
	cards, err := l.store.ListRequests(l.ctx, store.RequestFilter{TaskID: l.plan.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cards {
		if _, err := l.store.UpdateRequest(l.ctx, c.ID, store.EventRequestCancelled, func(r *store.Request) error {
			r.State = store.RequestCancelled
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}

	closedSecond := *l.task(second.ID)
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error {
		_, err := reopenToCheck(l.ctx, tx, closedSecond)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sums := l.summaries()
	if len(sums) != 1 || !slices.Equal(sums[0].Reopened, []string{second.Ticket}) || !slices.Equal(sums[0].Tickets, []string{second.ID}) {
		t.Fatalf("summaries = %+v, want the plan with %s reopened", sums, second.Ticket)
	}
	if sums[0].ParentID != l.parent {
		t.Errorf("parent = %q, want %q", sums[0].ParentID, l.parent)
	}

	if _, err := l.store.UpdateTask(l.ctx, l.plan.ID, func(t *store.Task) error {
		t.ClosedAt = closed
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if sums := l.summaries(); len(sums) != 1 {
		t.Fatalf("a closed plan with a reopened ticket is not listed: %+v", sums)
	}
}

// TestHomeListsASubPlanOnItsOwn: a plan filed under another plan's ticket is
// its own entry on home. Its cards don't count for the plan above it, and it
// doesn't keep that plan on home once that plan is done.
func TestHomeListsASubPlanOnItsOwn(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	sub, err := l.store.CreatePlanTask(l.ctx, store.Task{Ticket: "ENG-500", Title: "Sub-plan", ParentID: l.parent, Stage: store.StageImplementing}, "a plan of its own")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(request.Question{Text: "Which first?", Options: []string{"a", "b"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.store.CreateRequest(l.ctx, store.Request{TaskID: sub.ID, Type: store.RequestQuestion, Payload: payload, RaisedBy: store.RaisedByAgent}); err != nil {
		t.Fatal(err)
	}
	byTicket := func() map[string]PlanSummary {
		out := map[string]PlanSummary{}
		for _, s := range l.summaries() {
			out[s.Ticket] = s
		}
		return out
	}
	sums := byTicket()
	if above := sums[l.plan.Ticket]; above.Waiting != 0 || slices.Contains(above.Tickets, sub.ID) {
		t.Errorf("the plan above = %+v, want neither the sub-plan nor its card", above)
	}
	if own, ok := sums["ENG-500"]; !ok || own.Waiting != 1 {
		t.Errorf("the sub-plan = %+v (listed %v), want its own entry with its card", own, ok)
	}
	// The plan page shows it as a row that opens its own page.
	view, err := l.flow.PlanView(l.ctx, *l.task(l.plan.ID))
	if err != nil {
		t.Fatal(err)
	}
	for _, tv := range view.Tickets {
		if tv.Plan != (tv.TaskID == sub.ID) {
			t.Errorf("ticket %s (task %s) has plan = %v", tv.Identifier, tv.TaskID, tv.Plan)
		}
	}

	if _, err := l.store.UpdateTask(l.ctx, l.plan.ID, func(t *store.Task) error {
		t.Stage = store.StageDone
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sums = byTicket()
	if above, ok := sums[l.plan.Ticket]; ok {
		t.Errorf("a done plan is kept on home by the sub-plan under it: %+v", above)
	}
	if _, ok := sums["ENG-500"]; !ok {
		t.Error("the sub-plan left home with the plan above it")
	}
}

// TestPlanViewKeepsAClosedTicketsChecks: the plan page reads a ticket's
// checks from the plan view, which keeps them once the ticket closes, and
// leaves cancelled ones out.
func TestPlanViewKeepsAClosedTicketsChecks(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	c, _ := l.child(0, store.StageLanded)
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error {
		for _, st := range []checks.State{checks.Passed, checks.Failed, checks.Cancelled} {
			ck, err := tx.CreateCheck(l.ctx, store.Check{TaskID: c.ID, What: "it works " + string(st)}, store.Timer{DueAt: time.Now(), Reason: "a check"})
			if err != nil {
				return err
			}
			if _, err := tx.UpdateCheck(l.ctx, ck.ID, func(ck *store.Check) error {
				ck.State = st
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.store.UpdateTask(l.ctx, c.ID, func(t *store.Task) error {
		t.Stage, t.ClosedAt = store.StageClosed, time.Now()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	view, err := l.flow.PlanView(l.ctx, *l.task(l.plan.ID))
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(view.Tickets, func(tv PlanTicketView) bool { return tv.TaskID == c.ID })
	if i < 0 {
		t.Fatalf("the closed ticket is not on the plan: %+v", view.Tickets)
	}
	if got, want := view.Tickets[i].CheckStates, []checks.State{checks.Passed, checks.Failed}; !slices.Equal(got, want) {
		t.Errorf("check states = %v, want %v", got, want)
	}
}

// TestTicketNamesItsPlanAfterThePlanCloses: a ticket's page links to its
// plan after the plan is closed and has left home.
func TestTicketNamesItsPlanAfterThePlanCloses(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	child, _ := l.child(0, store.StageLanded)
	for _, id := range []string{child.ID, l.plan.ID} {
		if _, err := l.store.UpdateTask(l.ctx, id, func(p *store.Task) error {
			p.Stage, p.ClosedAt = store.StageDone, time.Now()
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if sums := l.summaries(); len(sums) != 0 {
		t.Fatalf("summaries = %+v, want the closed plan off home", sums)
	}
	ref, err := l.flow.ParentPlan(l.ctx, *l.task(child.ID))
	if err != nil {
		t.Fatal(err)
	}
	if ref == nil || ref.TaskID != l.plan.ID || ref.Title != l.plan.Title {
		t.Errorf("parent plan = %+v, want %s", ref, l.plan.ID)
	}
	if ref, err := l.flow.ParentPlan(l.ctx, *l.task(l.plan.ID)); err != nil || ref != nil {
		t.Errorf("a plan's own parent plan = %+v, %v; want none", ref, err)
	}
}
