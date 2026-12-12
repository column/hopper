package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

// closePlanTickets ends the plan tickets whose work is done: each holds its
// close card once its retro is over, or at once with no coder to ask. hopper
// files the retro's findings about hopper and closes the ticket, each step an
// answered card by auto. A step that fails raises its card for Ben instead,
// and a held close whose plan has gone comes to him as a card.
func (s *Service) closePlanTickets(ctx context.Context) error {
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return err
	}
	var errs []error
	for _, t := range tasks {
		if t.Kind != store.TaskKindTask || t.HeldClose == "" || t.Retro == store.RetroAsked || t.Stage == store.StageClosed {
			continue
		}
		if waiting, err := s.validating(ctx, t); err != nil || waiting {
			if err != nil {
				errs = append(errs, err)
			}
			continue
		}
		plan, err := s.store.PlanFor(ctx, t.ID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if plan == "" {
			err = s.releaseOrphanClose(ctx, t)
		} else {
			err = s.closePlanTicket(ctx, t)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("close the plan ticket %s: %w", t.ID, err))
		}
	}
	return errors.Join(errs...)
}

// releaseOrphanClose raises, for Ben, the close card held by a task whose
// plan closed before hopper closed it.
func (s *Service) releaseOrphanClose(ctx context.Context, t store.Task) error {
	return s.store.InTx(ctx, func(tx store.Tx) error {
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil || cur.HeldClose == "" || cur.Retro == store.RetroAsked || cur.Stage == store.StageClosed {
			return err
		}
		if cur.Retro == store.RetroDone {
			return releaseClose(ctx, tx, t.ID, "")
		}
		var card request.Close
		if err := json.Unmarshal([]byte(cur.HeldClose), &card); err != nil {
			return fmt.Errorf("read the close card %s held: %w", t.ID, err)
		}
		if err := clearHeldClose(ctx, tx, t.ID); err != nil {
			return err
		}
		return raiseCard(t.ID, store.RequestClose, &card)(ctx, tx)
	})
}

func (s *Service) closePlanTicket(ctx context.Context, t store.Task) error {
	if waiting, err := s.closeWaits(ctx, s.store, t.ID); err != nil || waiting {
		return err
	}
	filed, err := s.fileHopperFindings(ctx, t)
	if err != nil || !filed {
		return err
	}
	// The claim keeps ready from moving the task on while it closes; the
	// held close stays on the task until the close or its card is written,
	// so a close cut short is tried again at the next poll.
	key := closeClaim(t.ID)
	if !s.claim(key) {
		return nil
	}
	defer s.release(key)
	card, ok, err := s.heldCloseNow(ctx, t)
	if err != nil || !ok {
		return err
	}
	a := request.Answer{Option: request.OptionClose}
	closed, err := s.closeTask(ctx, t.ID, closeOptions{comment: card.CommentFor(a), stage: t.Stage})
	if errors.Is(err, errMovedOn) {
		slog.Info("a plan ticket moved on before hopper closed it; left it open", "task", t.ID, "err", err)
		return nil
	}
	if err != nil {
		slog.Warn("a plan ticket's work is done, but closing it failed; asking Ben", "task", t.ID, "err", err)
		return s.store.InTx(ctx, func(tx store.Tx) error {
			if err := clearHeldClose(ctx, tx, t.ID); err != nil {
				return err
			}
			return raiseCard(t.ID, store.RequestClose, &card)(ctx, tx)
		})
	}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		if err := clearHeldClose(ctx, tx, t.ID); err != nil {
			return err
		}
		if _, err := s.createAnswered(ctx, tx, t.ID, store.RequestClose, &card, a); err != nil {
			return err
		}
		return closed(ctx, tx)
	})
	if err != nil {
		return err
	}
	slog.Info("closed a plan ticket without a card: its work is done and its retro over", "task", t.ID, "ticket", t.Ticket)
	return nil
}

// closeWaits reports whether the task's close waits: on a card still open
// or held for Ben, whose answer goes to the coder, or on the coder, busy or
// with messages to read.
func (s *Service) closeWaits(ctx context.Context, q interface {
	ListRequests(context.Context, store.RequestFilter) ([]store.Request, error)
	ListSessions(context.Context, store.SessionFilter) ([]store.Session, error)
	ListMessages(context.Context, store.MessageFilter) ([]store.Message, error)
}, taskID string) (bool, error) {
	open, err := q.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Held: true})
	if err != nil || len(open) > 0 {
		return len(open) > 0, err
	}
	return coderBusy(ctx, q, taskID)
}

// heldCloseNow reads the task's held close, only while it is the one t was
// read with, at the same stage, with nothing for the close to wait on. A
// task reopened or moved on meanwhile keeps what it has.
func (s *Service) heldCloseNow(ctx context.Context, t store.Task) (request.Close, bool, error) {
	var card request.Close
	cur, err := s.store.GetTask(ctx, t.ID)
	if err != nil {
		return card, false, err
	}
	if cur.HeldClose != t.HeldClose || cur.Stage != t.Stage || cur.Retro == store.RetroAsked {
		return card, false, nil
	}
	if waiting, err := s.closeWaits(ctx, s.store, t.ID); err != nil || waiting {
		return card, false, err
	}
	if err := json.Unmarshal([]byte(cur.HeldClose), &card); err != nil {
		return card, false, fmt.Errorf("read the close card %s held: %w", t.ID, err)
	}
	return card, true, nil
}

func closeClaim(taskID string) string { return "close:" + taskID }

// fileHopperFindings files the findings about hopper the task's retro
// recorded, as Ben's File them would, and records the card answered by auto.
// It says whether the close can go on: when filing fails, the card is raised
// for Ben, and the close waits for his answer.
func (s *Service) fileHopperFindings(ctx context.Context, t store.Task) (bool, error) {
	notes, err := s.store.ListNotes(ctx, store.NoteFilter{TaskID: t.ID, State: store.NoteNew})
	if err != nil {
		return false, err
	}
	notes = slices.DeleteFunc(notes, func(n store.Note) bool { return n.Source != NoteRetroHopper })
	if len(notes) == 0 {
		return true, nil
	}
	q := hopperFindingsCard(t, notes)
	if err := s.fileRetro(ctx, t.ID, &q); err != nil {
		slog.Warn("filing a plan ticket's findings about hopper failed; asking Ben", "task", t.ID, "err", err)
		return false, s.store.InTx(ctx, raiseCard(t.ID, store.RequestQuestion, &q).tx(ctx))
	}
	return true, s.store.InTx(ctx, func(tx store.Tx) error {
		_, err := s.createAnswered(ctx, tx, t.ID, store.RequestQuestion, &q, request.Answer{Option: slices.Index(q.Options, optionFileThem) + 1})
		return err
	})
}

func clearHeldClose(ctx context.Context, tx store.Tx, taskID string) error {
	_, err := tx.UpdateTask(ctx, taskID, func(t *store.Task) error {
		t.HeldClose = ""
		return nil
	})
	return err
}

// tx adapts a step to store.InTx.
func (c checkpointStep) tx(ctx context.Context) func(store.Tx) error {
	return func(tx store.Tx) error { return c(ctx, tx) }
}
