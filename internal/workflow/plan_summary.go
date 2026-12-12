package workflow

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
)

// PlanSummary is a plan as home lists it: its brief's first lines, its
// tickets counted by step, and the cards waiting on Ben across it and its
// tickets.
type PlanSummary struct {
	TaskID string `json:"task_id"`
	Ticket string `json:"ticket"`
	Title  string `json:"title"`
	Stage  string `json:"stage"`
	Goal   string `json:"goal"`
	Where  string `json:"where"`
	Next   string `json:"next"`
	Auto   bool   `json:"auto"`
	// Steps counts its tickets at each step, in step order.
	Steps []StepCount `json:"steps"`
	// Waiting counts the open cards for Ben on the plan and its tickets.
	Waiting int `json:"waiting"`
	// PendingChecks are when its tickets' later checks come due, soonest
	// first.
	PendingChecks []time.Time `json:"pending_checks"`
	// Tickets are its open tickets' task IDs, in the plan's order.
	Tickets []string `json:"tickets"`
	// Reopened names a done plan's tickets a later check reopened.
	Reopened []string `json:"reopened"`
	// ParentID is the parent its tickets are filed under, which places a
	// closed ticket under its plan.
	ParentID string `json:"parent_id,omitempty"`
}

// PlanSummaries are the plans home lists, oldest first: every plan still
// under way, and a done or closed one while a later check has one of its
// tickets open again or a card of it waits on Ben (a done plan's close).
// views are the open tasks' views, whose cards it counts.
func (s *Service) PlanSummaries(ctx context.Context, views []TaskView) ([]PlanSummary, error) {
	in, err := s.readPlanInputs(ctx)
	if err != nil {
		return nil, err
	}
	cards := map[string]int{}
	for _, v := range views {
		cards[v.ID] = len(v.Requests)
	}
	out := []PlanSummary{}
	for _, t := range in.tasks {
		if t.Kind != store.TaskKindPlan {
			continue
		}
		sum, listed, err := s.planSummary(ctx, t, in, cards)
		if err != nil {
			return nil, err
		}
		if listed {
			out = append(out, sum)
		}
	}
	return out, nil
}

func (s *Service) planSummary(ctx context.Context, t store.Task, in planInputs, cards map[string]int) (PlanSummary, bool, error) {
	p, err := s.store.GetPlan(ctx, t.ID)
	if err != nil {
		return PlanSummary{}, false, err
	}
	children := in.childrenOf(t)
	sum := summarize(t, *p, children, cards)
	sum.ParentID = in.parentOf(t)
	ended := t.Stage == store.StageDone || !t.ClosedAt.IsZero()
	if ended && len(sum.Reopened) == 0 && sum.Waiting == 0 {
		return sum, false, nil
	}
	b, err := s.store.GetBrief(ctx, t.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return PlanSummary{}, false, err
	}
	if b != nil {
		sum.Goal, sum.Where, sum.Next = b.Goal, b.Where, b.Next
	}
	return sum, true, nil
}

// summarize counts plan t's tickets, open cards and later checks.
func summarize(t store.Task, p store.Plan, children []planChild, cards map[string]int) PlanSummary {
	tickets := planTicketsOf(p, children)
	sum := PlanSummary{
		TaskID: t.ID, Ticket: t.Ticket, Title: t.Title, Stage: string(t.Stage), Auto: p.Auto, Steps: stepCounts(tickets),
		Waiting: cards[t.ID], PendingChecks: []time.Time{}, Tickets: []string{}, Reopened: []string{},
	}
	// A plan filed under its ticket is home's own entry, with its cards:
	// it is counted by step here, but neither opens nor reopens this plan.
	subplans := map[string]bool{}
	for _, c := range children {
		subplans[c.task.ID] = c.task.Kind == store.TaskKindPlan
	}
	ended := t.Stage == store.StageDone || !t.ClosedAt.IsZero()
	for _, tv := range tickets {
		sum.PendingChecks = append(sum.PendingChecks, tv.PendingChecks...)
		if tv.TaskID == "" || tv.Closed || subplans[tv.TaskID] {
			continue
		}
		sum.Tickets = append(sum.Tickets, tv.TaskID)
		sum.Waiting += cards[tv.TaskID]
		if ended && tv.Step != task.StepDone {
			sum.Reopened = append(sum.Reopened, tv.Identifier)
		}
	}
	slices.SortFunc(sum.PendingChecks, time.Time.Compare)
	return sum
}
