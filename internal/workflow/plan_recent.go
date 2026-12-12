package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/column/hopper/internal/checks"
	"github.com/column/hopper/internal/store"
)

// recentWindow is how far back the plan page's Since you last looked reads.
const recentWindow = 14 * 24 * time.Hour

// PlanEventKind is what a PlanEvent says happened to a ticket.
type PlanEventKind string

const (
	PlanShipped   PlanEventKind = "shipped"
	PlanValidated PlanEventKind = "validated"
	PlanFailed    PlanEventKind = "failed"
	PlanDone      PlanEventKind = "done"
	PlanDropped   PlanEventKind = "dropped"
)

// PlanEvent is one outcome of a plan's ticket, with the sequence of the event
// that recorded it, so the page can tell what is new since Ben last looked.
type PlanEvent struct {
	Seq    int64         `json:"seq"`
	At     time.Time     `json:"at"`
	Kind   PlanEventKind `json:"kind"`
	Ticket string        `json:"ticket"`
	TaskID string        `json:"task_id"`
	Text   string        `json:"text"`
}

// planRecent is what happened to the plan's tickets in the last two weeks,
// newest first: deploys, checks that passed or failed, and tickets closed.
// A failed check says what Ben answered, from the check as it is now.
func (s *Service) planRecent(ctx context.Context, tickets []PlanTicketView) ([]PlanEvent, error) {
	byTask := map[string]PlanTicketView{}
	var ids []string
	for _, t := range tickets {
		if t.TaskID != "" {
			byTask[t.TaskID] = t
			ids = append(ids, t.TaskID)
		}
	}
	outcomes, err := s.store.ListOutcomes(ctx, ids, s.now().Add(-recentWindow))
	if err != nil {
		return nil, err
	}
	answers := map[string]map[string]checks.State{}
	recent := []PlanEvent{}
	for _, o := range outcomes {
		t := byTask[o.TaskID]
		e := PlanEvent{Seq: o.Seq, At: o.At, Ticket: t.Identifier, TaskID: o.TaskID}
		switch o.Type {
		case store.EventDeployRecorded:
			var d store.Deploy
			if err := json.Unmarshal(o.Payload, &d); err != nil {
				return nil, fmt.Errorf("decode deploy event %d: %w", o.Seq, err)
			}
			e.Kind, e.Text = PlanShipped, shippedText(d)
		case store.EventCheckUpdated:
			var c store.Check
			if err := json.Unmarshal(o.Payload, &c); err != nil {
				return nil, fmt.Errorf("decode check event %d: %w", o.Seq, err)
			}
			switch c.State {
			case checks.Passed:
				e.Kind, e.Text = PlanValidated, c.What
			case checks.Failed:
				now, err := s.checkStates(ctx, answers, o.TaskID)
				if err != nil {
					return nil, err
				}
				e.Kind, e.Text = PlanFailed, failedText(c, now[c.ID])
			default:
				continue
			}
		case store.EventTaskUpdated:
			e.Kind, e.Text = PlanDone, t.Title
			if t.Finished == "canceled" {
				e.Kind = PlanDropped
			}
		default:
			continue
		}
		recent = append(recent, e)
	}
	return recent, nil
}

// checkStates is each check of the task by ID as it is now, read once per
// task.
func (s *Service) checkStates(ctx context.Context, seen map[string]map[string]checks.State, taskID string) (map[string]checks.State, error) {
	if states, ok := seen[taskID]; ok {
		return states, nil
	}
	list, err := s.store.ListChecks(ctx, store.CheckFilter{TaskID: taskID})
	if err != nil {
		return nil, err
	}
	states := map[string]checks.State{}
	for _, c := range list {
		states[c.ID] = c.State
	}
	seen[taskID] = states
	return states, nil
}

// shippedText names a deploy in a line: its kind and short commit.
func shippedText(d store.Deploy) string {
	switch {
	case d.SHA != "":
		return string(d.Kind) + " " + d.SHA[:min(7, len(d.SHA))]
	case d.Ref != "":
		return string(d.Kind) + " " + d.Ref
	}
	return string(d.Kind)
}

// failedText is a failed check's line: what it checks, the first line of the
// coder's evidence, and Ben's answer once he gave one.
func failedText(c store.Check, now checks.State) string {
	text := c.What
	if line, _, _ := strings.Cut(strings.TrimSpace(c.Evidence), "\n"); line != "" {
		text += ": " + line
	}
	switch now {
	case checks.Accepted:
		text += " (accepted)"
	case checks.SentBack:
		text += " (sent back)"
	}
	return text
}
