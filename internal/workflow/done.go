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

// Done raises the "All done. Anything else?" card for the chat of the
// agent's session. Every todo must be finished or dropped first. A ticket's
// finished work ends its turn instead, and hopper takes it on to review.
func (s *Service) Done(ctx context.Context, sessionID, summary string) (*store.Request, error) {
	sess, err := s.mainSession(ctx, sessionID, "says the work is done")
	if err != nil {
		return nil, err
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return nil, err
	}
	if t.Kind != store.TaskKindChat {
		return nil, validate.Errorf("hopper done is for a chat; %s is a ticket's task, whose finished work ends the turn and goes on to review", t.ID)
	}
	card := &request.Done{Summary: strings.TrimSpace(summary)}
	if err := card.Validate(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(card)
	if err != nil {
		return nil, fmt.Errorf("encode done card: %w", err)
	}
	var raised *store.Request
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		todos, err := tx.ListTodos(ctx, t.ID)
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
	slog.Info("a chat's agent said it is done", "task", t.ID, "request", raised.ID)
	return raised, nil
}

// answerDone closes the chat, or sends Ben's "anything else" to its agent as
// his message. The card stays open if that fails.
func (s *Service) answerDone(ctx context.Context, req store.Request, a request.Answer) (*store.Request, error) {
	switch a.Option {
	case request.OptionDoneClose:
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

// AfterTurnStart ends the task's date wait and cancels a chat's open done
// card when a new turn of its main session starts: Ben typed to the agent
// instead of answering it, or the agent took up something else, so neither
// says where things stand any more. A turn hopper did not start is Ben
// typing to the agent, which answers the questions the session left open, so
// their cards close too instead of keeping the task in Needs you.
func (s *Service) AfterTurnStart(ctx context.Context, sessionID string) error {
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if sess.Role != store.SessionRoleMain {
		return nil
	}
	typed := !s.isDelivering(sess.ID)
	if err := s.endDateWait(ctx, sess); err != nil {
		return err
	}
	return s.store.InTx(ctx, func(tx store.Tx) error {
		if err := cancelDoneCards(ctx, tx, sess.TaskID); err != nil {
			return err
		}
		if !typed {
			return nil
		}
		return cancelOpenQuestions(ctx, tx, sess.TaskID, sess.ID)
	})
}

// cancelOpenQuestions closes the questions the session asked with hopper ask
// that are still open. A question the daemon raised has its own handler and
// stays.
func cancelOpenQuestions(ctx context.Context, tx store.Tx, taskID, sessionID string) error {
	open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestQuestion})
	if err != nil {
		return err
	}
	for _, r := range open {
		if r.State != store.RequestOpen || r.RaisedBy != store.RaisedByAgent || r.SessionID != sessionID {
			continue
		}
		if _, err := tx.UpdateRequest(ctx, r.ID, store.EventRequestCancelled, func(r *store.Request) error {
			r.State = store.RequestCancelled
			return nil
		}); err != nil {
			return err
		}
		slog.Info("question closed: Ben typed to the agent instead", "task", taskID, "session", sessionID, "request", r.ID)
	}
	return nil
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
