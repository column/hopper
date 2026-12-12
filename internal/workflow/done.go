package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// Done raises the "All done. Anything else?" card for the chat or task of the
// agent's session: Ben closes it, or says what else. Every todo must be
// finished or dropped first. A ticket's finished code ends its turn instead,
// and hopper takes it on to review; done is for work with nothing left for
// hopper's flow to do. A plan moves on with ready.
func (s *Service) Done(ctx context.Context, sessionID, summary string) (*DoneResult, error) {
	sess, err := s.mainSession(ctx, sessionID, "says the work is done")
	if err != nil {
		return nil, err
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return nil, err
	}
	if t.Kind == store.TaskKindPlan {
		return nil, validate.Errorf("%s is a plan, which moves on with hopper ready", t.ID)
	}
	card := &request.Done{Summary: strings.TrimSpace(summary)}
	if err := card.Validate(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(card)
	if err != nil {
		return nil, fmt.Errorf("encode done card: %w", err)
	}
	if v, err := s.validatingNow(ctx, t.ID); err != nil {
		return nil, err
	} else if v {
		return nil, validate.Errorf("%s is validating: report each check hopper sent you with `hopper validate pass` or `fail` "+
			"(`hopper validate ls` lists them); the retro and the close follow", t.ID)
	}
	if err := s.refuseBeforeRelease(ctx, *t); err != nil {
		return nil, err
	}
	merged, err := s.rolloutPR(ctx, *t)
	if err != nil {
		return nil, err
	}
	ships := true
	if merged != nil {
		if ships, err = s.rolloutShips(ctx, *t, merged); err != nil {
			return nil, validate.Errorf("%v; try hopper done again", err)
		}
	}
	var raised *store.Request
	rolledOut := false
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		if err := todosFinished(ctx, tx, t.ID); err != nil {
			return err
		}
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil {
			return err
		}
		if cur.Stage == store.StageRollout {
			// The merged PR's close card, with the retro before it, comes at
			// the next look at the PR, as for a merge with nothing left.
			// An app PR's prod-live deploy, which the watcher reads,
			// ends its shipping instead.
			rolledOut = true
			if ships {
				if err := s.recordDeploy(ctx, tx, rolloutDeploy(*cur, s.prRepo(*cur), merged)); err != nil {
					return err
				}
			}
			return toStage(ctx, tx, t.ID, store.StagePR)
		}
		if err := cancelDoneCards(ctx, tx, t.ID); err != nil {
			return err
		}
		raised, err = tx.CreateRequest(ctx, store.Request{
			TaskID: t.ID, SessionID: sess.ID, Type: store.RequestDone, Payload: payload, RaisedBy: store.RaisedByAgent,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	if rolledOut {
		slog.Info("the coder finished the rollout of a merged PR", "task", t.ID, "summary", card.Summary)
		s.wakeIngest()
		s.WakePlans()
		return &DoneResult{RolledOut: true}, nil
	}
	slog.Info("an agent said its work is done", "task", t.ID, "kind", t.Kind, "request", raised.ID)
	return &DoneResult{Request: raised}, nil
}

// DoneResult is what hopper done did: raised the done card, or ended the
// rollout of a merged PR, which brings its close card.
type DoneResult struct {
	*store.Request
	RolledOut bool `json:"rolled_out,omitempty"`
}

// todosFinished refuses while a todo of the task is open.
func todosFinished(ctx context.Context, tx store.Tx, taskID string) error {
	todos, err := tx.ListTodos(ctx, taskID)
	if err != nil {
		return err
	}
	var open []string
	for _, td := range todos {
		if td.Open() {
			open = append(open, fmt.Sprintf("%s (%s)", td.ID, td.Text))
		}
	}
	if len(open) > 0 {
		return validate.Errorf("%d todos are still open: %s. Finish them (`hopper todo done <id>`) or drop them (`hopper todo drop <id> --reason`) first",
			len(open), strings.Join(open, ", "))
	}
	return nil
}

// answerDone closes the chat or task, or sends Ben's "anything else" to its
// agent as his message. The card stays open if that fails.
func (s *Service) answerDone(ctx context.Context, req store.Request, a request.Answer) (*store.Request, error) {
	switch a.Option {
	case request.OptionDoneClose:
		t, err := s.store.GetTask(ctx, req.TaskID)
		if err != nil {
			return nil, err
		}
		if t.Kind != store.TaskKindChat {
			// A card raised before hopper saw the merge must not close a
			// ticket whose prod-live deploy is still to come.
			if err := s.refuseBeforeRelease(ctx, *t); err != nil {
				return nil, err
			}
			var answered *store.Request
			_, err := s.closeByHand(ctx, t.ID, closeOptions{card: req.ID}, func(ctx context.Context, step checkpointStep) error {
				var err error
				answered, err = s.recordAnswer(ctx, req.ID, a, step)
				return err
			})
			if err != nil {
				return nil, fmt.Errorf("close %s (%s is still open; close it from its menu to choose what happens to its worktree): %w", t.ID, req.ID, err)
			}
			return answered, nil
		}
		if _, err := s.CloseChat(ctx, req.TaskID, WorktreeChoice{}); err != nil {
			return nil, fmt.Errorf("close the chat (%s is still open; close it from its menu to choose what happens to its worktree): %w", req.ID, err)
		}
		return s.recordAnswer(ctx, req.ID, a, nil)
	default:
		if _, err := s.Say(ctx, req.TaskID, a.Text); err != nil {
			return nil, err
		}
		return s.recordAnswer(ctx, req.ID, a, nil)
	}
}

// AfterTurnStart cancels the task's wait timer and cancels the cards a new turn
// of its main session leaves out of date: a chat's done card and the review
// the daemon raised when the last turn ended with nothing asked. Ben typed to
// the agent or the agent took up something else, so neither says where
// things stand any more; the next turn's end raises what it needs. A turn
// hopper did not start is Ben typing to the agent, which answers the
// questions the session left open, so their cards close too. Ben's daemon
// cards are held until the coder is idle again.
func (s *Service) AfterTurnStart(ctx context.Context, sessionID string) error {
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if sess.Role != store.SessionRoleMain {
		return nil
	}
	typed := !s.isDelivering(sess.ID)
	if err := s.endWait(ctx, sess); err != nil {
		return err
	}
	return s.store.InTx(ctx, func(tx store.Tx) error {
		why := "the coder's turn started"
		if typed {
			why = "Ben typed to the coder"
		}
		if err := holdAll(ctx, tx, sess.TaskID, why); err != nil {
			return err
		}
		open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: sess.TaskID})
		if err != nil {
			return err
		}
		for _, r := range open {
			why := turnStartCloses(r, sess.ID, typed)
			if why == "" {
				continue
			}
			if err := cancelRequest(ctx, tx, r.ID); err != nil {
				return err
			}
			slog.Info("card closed as a turn started", "task", sess.TaskID, "session", sess.ID, "request", r.ID, "type", r.Type, "why", why)
		}
		return nil
	})
}

// turnStartCloses is why a turn of the main session sessionID starting
// closes r, or "". A question the daemon raised has its own handler, and a
// review or ready card the agent raised waits for Ben's answer: both stay.
func turnStartCloses(r store.Request, sessionID string, typed bool) string {
	if r.State != store.RequestOpen {
		return ""
	}
	switch {
	case r.Type == store.RequestDone:
		return "a new turn"
	case isTurnEndReview(r):
		return "a new turn"
	case typed && r.SessionID == sessionID && r.Type == store.RequestQuestion && r.RaisedBy == store.RaisedByAgent:
		return "Ben typed to the agent"
	}
	return ""
}

func cancelRequest(ctx context.Context, tx store.Tx, id string) error {
	_, err := tx.UpdateRequest(ctx, id, store.EventRequestCancelled, func(r *store.Request) error {
		r.State = store.RequestCancelled
		return nil
	})
	return err
}

func cancelDoneCards(ctx context.Context, tx store.Tx, taskID string) error {
	open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestDone})
	if err != nil {
		return err
	}
	for _, r := range open {
		if r.State != store.RequestOpen {
			continue
		}
		if _, err := tx.UpdateRequest(ctx, r.ID, store.EventRequestCancelled, func(r *store.Request) error {
			r.State = store.RequestCancelled
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}
