package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"

	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

// Ben's daemon cards on a task (open the PR, reviewers, merge, close) are
// for a coder that has stopped. One raised while the coder's turn runs or a
// message waits for it is held, as is one already up when a turn of the
// coder's starts, it raises a run, Ben messages it, or its PR's head moves
// while it works. A held card is off the page; once the coder is idle it
// comes back if what it asks still holds, which for a PR card takes a fresh
// look at GitHub.

// holdable reports whether r is one of the daemon cards that wait for an
// idle coder.
func holdable(r store.Request) bool {
	if r.RaisedBy != store.RaisedByDaemon {
		return false
	}
	switch r.Type {
	case store.RequestReviewers, store.RequestMerge, store.RequestClose:
		return true
	case store.RequestReview:
		var rv request.Review
		return json.Unmarshal(r.Payload, &rv) == nil && rv.Checkpoint == request.CheckpointBeforePR
	}
	return false
}

// holdCards holds the task's open daemon cards that keep returns true for.
func holdCards(ctx context.Context, tx store.Tx, taskID, why string, keep func(store.Request) bool) error {
	open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID})
	if err != nil {
		return err
	}
	for _, r := range open {
		if r.State != store.RequestOpen || !holdable(r) || keep != nil && !keep(r) {
			continue
		}
		if _, err := tx.UpdateRequest(ctx, r.ID, store.EventRequestHeld, func(r *store.Request) error {
			r.State = store.RequestHeld
			return nil
		}); err != nil {
			return err
		}
		slog.Info("card held until the coder is idle", "task", taskID, "request", r.ID, "type", r.Type, "why", why)
	}
	return nil
}

// holdAll holds every open daemon card of the task.
func holdAll(ctx context.Context, tx store.Tx, taskID, why string) error {
	return holdCards(ctx, tx, taskID, why, nil)
}

// coderBusy is the coder having a turn running or a message waiting for it.
// An open run is no work of the coder's: one waiting on Ben leaves it idle.
func coderBusy(ctx context.Context, q interface {
	ListSessions(context.Context, store.SessionFilter) ([]store.Session, error)
	ListMessages(context.Context, store.MessageFilter) ([]store.Message, error)
}, taskID string) (bool, error) {
	sessions, err := q.ListSessions(ctx, store.SessionFilter{TaskID: taskID})
	if err != nil {
		return false, err
	}
	for _, sess := range sessions {
		if sess.Role == store.SessionRoleMain && sess.TurnState == store.TurnRunning {
			return true, nil
		}
	}
	pending, err := q.ListMessages(ctx, store.MessageFilter{TaskID: taskID, Role: store.SessionRoleMain, State: store.MessagePending})
	if err != nil {
		return false, err
	}
	return len(pending) > 0, nil
}

// holdIfBusy holds card id, just raised, when the coder's turn runs.
func holdIfBusy(ctx context.Context, tx store.Tx, taskID, id string) error {
	if busy, err := coderBusy(ctx, tx, taskID); err != nil || !busy {
		return err
	}
	return holdCards(ctx, tx, taskID, "raised while the coder's turn runs", func(r store.Request) bool { return r.ID == id })
}

// releaseHeld brings the task's held cards back once the coder is idle, if
// what each asks still holds, and cancels one the task has moved on from.
// A held PR card needs now, a fresh look at GitHub, to come back: with none
// (a turn's end) it waits for the next look. A held review of the diff
// before the PR shows the diff as it is now.
func (s *Service) releaseHeld(ctx context.Context, taskID string, now *pr.Status) error {
	held, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Held: true})
	if err != nil || !hasHeld(held) {
		return err
	}
	if busy, err := coderBusy(ctx, s.store, taskID); err != nil || busy {
		return err
	}
	var diff *diffSnapshot
	if slices.ContainsFunc(held, func(r store.Request) bool { return r.State == store.RequestHeld && r.Type == store.RequestReview }) {
		diff = s.takeDiff(ctx, taskID)
	}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		if busy, err := coderBusy(ctx, tx, taskID); err != nil || busy {
			return err
		}
		t, err := tx.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		held, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Held: true})
		if err != nil {
			return err
		}
		for _, r := range held {
			if r.State != store.RequestHeld {
				continue
			}
			verdict := heldVerdict(r, *t, now)
			if verdict == heldWaits {
				continue
			}
			if verdict == heldBack && r.Type == store.RequestReview {
				gone, err := s.lookServerGone(ctx, tx, r)
				if err != nil {
					return err
				}
				if gone {
					continue
				}
			}
			if verdict == heldBack && r.Type == store.RequestReview {
				if err := refreshDiff(ctx, tx, r, diff); err != nil {
					return err
				}
			}
			event, state := store.EventRequestReleased, store.RequestOpen
			if verdict == heldMoot {
				event, state = store.EventRequestCancelled, store.RequestCancelled
			}
			if _, err := tx.UpdateRequest(ctx, r.ID, event, func(r *store.Request) error {
				r.State = state
				return nil
			}); err != nil {
				return err
			}
			slog.Info("held card settled as the coder is idle", "task", taskID, "request", r.ID, "type", r.Type, "back", verdict == heldBack)
		}
		return nil
	})
	diff.settle(err)
	return err
}

// lookServerGone takes back held look card r when no dev server it links
// answered the probe taken for its release: the card is cancelled and the
// coder asked for one, and the end of its turn with one live raises a new
// card.
func (s *Service) lookServerGone(ctx context.Context, tx store.Tx, r store.Request) (bool, error) {
	var rv request.Review
	if err := json.Unmarshal(r.Payload, &rv); err != nil {
		return false, fmt.Errorf("read held review %s: %w", r.ID, err)
	}
	if !rv.Look {
		return false, nil
	}
	live, dead, err := s.liveBoxLink(ctx, tx, r.TaskID)
	if err != nil || live {
		return false, err
	}
	if _, err := tx.UpdateRequest(ctx, r.ID, store.EventRequestCancelled, func(r *store.Request) error {
		r.State = store.RequestCancelled
		return nil
	}); err != nil {
		return false, err
	}
	slog.Info("a held look card's dev server stopped answering; took it back", "task", r.TaskID, "request", r.ID, "dead", dead)
	return true, s.askForDevServer(ctx, tx, r.TaskID, dead)
}

func hasHeld(rs []store.Request) bool {
	for _, r := range rs {
		if r.State == store.RequestHeld {
			return true
		}
	}
	return false
}

type heldOutcome int

const (
	heldWaits heldOutcome = iota
	heldBack
	heldMoot
)

// heldVerdict is what becomes of held card r of task t once the coder is
// idle: Ben's review before the PR while the task is still in review; a
// landed close card while the task is still landed as that commit; a PR
// card while the task is in stage pr and now, GitHub's PR, still asks it:
// open with nobody picked for reviewers, merged for close, and for merge mergeable at the head
// the card names. A PR card GitHub does not ask for yet waits (a look that
// makes one moot cancels it), as does any card with no look to go by.
func heldVerdict(r store.Request, t store.Task, now *pr.Status) heldOutcome {
	if !t.ClosedAt.IsZero() {
		return heldMoot
	}
	back := func(ok bool) heldOutcome {
		if ok {
			return heldBack
		}
		return heldMoot
	}
	kind, _, card := prCardOf(r)
	if c, ok := card.(*request.Close); ok && c.Landed != nil {
		return back(t.Stage == store.StageLanded && c.Landed.SHA == t.LandedSHA)
	}
	switch {
	case r.Type == store.RequestReview:
		return back(t.Stage == store.StageReview)
	case card == nil || t.Stage != store.StagePR:
		return heldMoot
	case now == nil:
		return heldWaits
	}
	ok := false
	switch kind {
	case pr.AskReviewers:
		ok = now.State == pr.Open && !now.Picked()
	case pr.AskClose:
		ok = now.State == pr.Merged
	case pr.AskMerge:
		ok = now.State == pr.Open && card.(*request.Merge).Head == now.HeadSHA && pr.CanMerge(now.MergeState)
	}
	if ok {
		return heldBack
	}
	return heldWaits
}

// refreshDiff points held review r at diff, the task's diff now, when the
// coder changed it while the card was held.
func refreshDiff(ctx context.Context, tx store.Tx, r store.Request, diff *diffSnapshot) error {
	var rv request.Review
	if err := json.Unmarshal(r.Payload, &rv); err != nil {
		return fmt.Errorf("read held review %s: %w", r.ID, err)
	}
	patch := ""
	if diff != nil {
		patch = diff.patch
	}
	if patch == rv.Patch {
		return nil
	}
	rv.Patch = patch
	rv.Items = slices.DeleteFunc(rv.Items, func(it request.Item) bool { return it.Kind == request.ItemDiff })
	if diff != nil && diff.path != "" {
		doc, err := diff.add(ctx, tx, r.TaskID, rv.Round)
		if err != nil {
			return err
		}
		rv.Items = append([]request.Item{{Kind: request.ItemDiff, Title: doc.Title, DocID: doc.ID}}, rv.Items...)
	}
	payload, err := json.Marshal(rv)
	if err != nil {
		return fmt.Errorf("encode review: %w", err)
	}
	_, err = tx.UpdateRequest(ctx, r.ID, store.EventRequestUpdated, func(r *store.Request) error {
		r.Payload = payload
		return nil
	})
	return err
}

// releaseHeldAtTurnEnd is the turn-end step that brings held cards back.
// It never handles the turn.
func (s *Service) releaseHeldAtTurnEnd(ctx context.Context, sess *store.Session) (bool, error) {
	if sess.Role != store.SessionRoleMain {
		return false, nil
	}
	return false, s.releaseHeld(ctx, sess.TaskID, nil)
}
