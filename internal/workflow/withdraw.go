package workflow

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// WithdrawCard takes an open card off the agent's task: one an agent raised
// (a question, review, ready or done card), or the daemon's turn-end review.
// A run goes through WithdrawRun, which skips its steps. A grant, and any
// other card the daemon raised, has its own handler and stays.
func (s *Service) WithdrawCard(ctx context.Context, sessionID, requestID, reason string) (*store.Request, error) {
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	req, err := s.store.GetRequest(ctx, requestID)
	if err != nil {
		return nil, err
	}
	if req.TaskID != sess.TaskID {
		return nil, fmt.Errorf("request %s of task %s: %w", requestID, sess.TaskID, store.ErrNotFound)
	}
	if req.Type == store.RequestRun {
		return s.WithdrawRun(ctx, sessionID, requestID)
	}
	if err := withdrawable(*req); err != nil {
		return nil, err
	}
	var withdrawn *store.Request
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		current, err := tx.GetRequest(ctx, requestID)
		if err != nil {
			return err
		}
		if err := withdrawable(*current); err != nil {
			return err
		}
		withdrawn, err = tx.UpdateRequest(ctx, requestID, store.EventRequestCancelled, func(r *store.Request) error {
			r.State = store.RequestCancelled
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.Info("card withdrawn", "task", sess.TaskID, "session", sess.ID, "request", requestID, "type", req.Type, "reason", reason)
	return withdrawn, nil
}

func withdrawable(r store.Request) error {
	if r.State != store.RequestOpen {
		return validate.Errorf("%s is already %s", r.ID, r.State)
	}
	switch {
	case r.Type == store.RequestRunGrant:
		return validate.Errorf("%s is a grant, which is Ben's to decide", r.ID)
	case r.RaisedBy == store.RaisedByAgent, isTurnEndReview(r):
		return nil
	}
	return validate.Errorf("%s is hopper's %s card, which closes when what it asks is done", r.ID, r.Type)
}
