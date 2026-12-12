package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// CardSuggestion is the Card of a Decided row for a suggestion the planner
// decided, which had no card of its own.
const CardSuggestion = "suggestion"

// Decided is one thing hopper decided for Ben on a plan: a card of the plan
// or of one of its tickets that it answered, or a suggestion its planner
// decided in auto mode. Link is the task's path on the page.
type Decided struct {
	At time.Time `json:"at"`
	// Seq is the event that recorded the decision, which the plan page
	// compares with its last look.
	Seq       int64  `json:"seq"`
	Ticket    string `json:"ticket,omitempty"`
	TaskID    string `json:"task_id"`
	RequestID string `json:"request_id,omitempty"`
	Card      string `json:"card"`
	Asked     string `json:"asked"`
	Chose     string `json:"chose"`
	Link      string `json:"link"`
	// suggestionID is the suggestion a planner's decision decided.
	suggestionID string
}

// DecidedCall picks the plan whose decisions to list: by Plan (a task ID or
// ticket) or, with none, the plan whose agent SessionID is. Since keeps the
// decisions made at or after it.
type DecidedCall struct {
	SessionID string
	Plan      string
	Since     time.Time
}

// PlanDecided is what hopper decided for Ben on a plan, newest first.
func (s *Service) PlanDecided(ctx context.Context, c DecidedCall) ([]Decided, error) {
	t, err := s.decidedPlan(ctx, c)
	if err != nil {
		return nil, err
	}
	children, err := s.planChildren(ctx, *t)
	if err != nil {
		return nil, err
	}
	return s.decidedFor(ctx, *t, children, c.Since)
}

func (s *Service) decidedPlan(ctx context.Context, c DecidedCall) (*store.Task, error) {
	if c.Plan == "" {
		if c.SessionID == "" {
			return nil, validate.Errorf("name the plan with --plan, by its ticket or task ID")
		}
		return s.planSession(ctx, c.SessionID, "decided")
	}
	t, err := s.store.GetTask(ctx, c.Plan)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if err != nil {
		tasks, err := s.store.ListTasks(ctx, store.TaskFilter{IncludeClosed: true})
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(tasks, func(t store.Task) bool { return t.Kind == store.TaskKindPlan && strings.EqualFold(t.Ticket, c.Plan) })
		if i < 0 {
			return nil, validate.Errorf("no plan has the ticket or task ID %s", c.Plan)
		}
		t = &tasks[i]
	}
	if t.Kind != store.TaskKindPlan {
		return nil, validate.Errorf("%s is not a plan", c.Plan)
	}
	return t, nil
}

// decidedFor is what hopper decided for Ben on plan t, whose children are
// its tickets' tasks, since a time, newest first.
func (s *Service) decidedFor(ctx context.Context, t store.Task, children []planChild, since time.Time) ([]Decided, error) {
	tickets := map[string]string{t.ID: t.Ticket}
	ids := []string{t.ID}
	for _, c := range children {
		tickets[c.task.ID] = c.task.Ticket
		ids = append(ids, c.task.ID)
	}
	answered, err := s.store.ListAnsweredBy(ctx, store.AnsweredFilter{TaskIDs: ids, By: AnswerByAuto, Since: since})
	if err != nil {
		return nil, err
	}
	out := []Decided{}
	for _, r := range answered {
		d, err := decidedCard(r)
		if err != nil {
			return nil, err
		}
		d.Ticket = tickets[r.TaskID]
		out = append(out, d)
	}
	p, err := s.store.GetPlan(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	var recorded map[string]time.Time
	for _, sg := range p.Suggestions {
		if !sg.Decided || sg.DecidedBy != decidedByPlanner {
			continue
		}
		at := sg.DecidedAt
		if at.IsZero() {
			if recorded == nil {
				if recorded, err = s.store.SuggestionsDecidedAt(ctx, t.ID); err != nil {
					return nil, err
				}
			}
			at = cmp.Or(recorded[sg.ID], sg.At)
		}
		if at.Before(since) {
			continue
		}
		out = append(out, decidedSuggestion(t, sg, at))
	}
	requests, suggestions, err := s.store.DecisionSeqs(ctx, t.ID, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].RequestID != "" {
			out[i].Seq = requests[out[i].RequestID]
		} else {
			out[i].Seq = suggestions[out[i].suggestionID]
		}
	}
	slices.SortStableFunc(out, func(a, b Decided) int { return b.At.Compare(a.At) })
	return out, nil
}

func decidedCard(r store.Request) (Decided, error) {
	d := Decided{At: r.AnsweredAt, TaskID: r.TaskID, RequestID: r.ID, Card: string(r.Type), Link: taskLink(r.TaskID)}
	shape, err := request.Decode(r.Type, r.Payload)
	if err != nil {
		return Decided{}, fmt.Errorf("read %s: %w", r.ID, err)
	}
	d.Asked = shape.Title()
	var a struct {
		request.Answer
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal(r.Answer, &a); err != nil {
		return Decided{}, fmt.Errorf("read the answer to %s: %w", r.ID, err)
	}
	d.Chose = choiceWords(shape.Choices(), a.Answer, a.Decision)
	return d, nil
}

// choiceWords is what an answer chose, in words: the option's label, the text,
// the reviewers picked, or a run's decision.
func choiceWords(options []string, a request.Answer, decision string) string {
	var parts []string
	if a.Option >= 1 && a.Option <= len(options) {
		parts = append(parts, options[a.Option-1])
	} else if a.Option != 0 {
		parts = append(parts, fmt.Sprintf("Option %d", a.Option))
	}
	if len(a.Picks) > 0 {
		parts = append(parts, strings.Join(a.Picks, ", "))
	}
	if a.Text != "" {
		parts = append(parts, a.Text)
	}
	if decision != "" {
		parts = append(parts, strings.ToUpper(decision[:1])+decision[1:])
	}
	return strings.Join(parts, ": ")
}

func decidedSuggestion(t store.Task, sg store.PlanSuggestion, at time.Time) Decided {
	what := "New ticket"
	switch sg.Kind {
	case store.SuggestChange:
		what = "Change to " + sg.Ticket
	case store.SuggestDesign:
		what = "Design change"
	}
	verdict := "Accepted"
	if sg.Verdict == store.VerdictRejected {
		verdict = "Rejected"
	}
	if sg.Reason != "" {
		verdict += ": " + sg.Reason
	}
	return Decided{
		At: at, Ticket: t.Ticket, TaskID: t.ID, Card: CardSuggestion,
		Asked: fmt.Sprintf("%s from %s: %s", what, cmp.Or(sg.FromTicket, sg.FromTask), sg.What),
		Chose: verdict, Link: taskLink(t.ID), suggestionID: sg.ID,
	}
}

func taskLink(id string) string {
	return "/tasks/" + url.PathEscape(id)
}
