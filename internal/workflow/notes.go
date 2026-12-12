package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

// noteCard records notes for the task and puts the new ones before Ben: on
// the task's open question with the action, which they join, or on a new one.
// build makes the question for all the notes it shows. A note recorded in
// another state than new, such as info, joins no card.
func noteCard(
	ctx context.Context,
	tx store.Tx,
	taskID string,
	action request.Action,
	notes []store.Note,
	build func(shown []store.Note) request.Question,
) error {
	var created []store.Note
	for _, n := range notes {
		n.TaskID = taskID
		note, isNew, err := tx.CreateNote(ctx, n)
		if err != nil {
			return err
		}
		if isNew && note.State == store.NoteNew {
			created = append(created, *note)
		}
	}
	if len(created) == 0 {
		return nil
	}
	open, q, err := openNoteCard(ctx, tx, taskID, action)
	if err != nil {
		return err
	}
	if open == nil {
		card := build(created)
		return raiseCard(taskID, store.RequestQuestion, &card)(ctx, tx)
	}
	shown, err := notesByID(ctx, tx, taskID, q.Notes)
	if err != nil {
		return err
	}
	card := build(append(shown, created...))
	if err := card.Validate(); err != nil {
		return fmt.Errorf("update %s on %s: %w", action, taskID, err)
	}
	payload, err := json.Marshal(&card)
	if err != nil {
		return fmt.Errorf("encode question: %w", err)
	}
	_, err = tx.UpdateRequest(ctx, open.ID, store.EventRequestUpdated, func(r *store.Request) error {
		r.Payload = payload
		return nil
	})
	return err
}

// recordNotes records notes for the task without putting them on a card.
func recordNotes(ctx context.Context, tx store.Tx, taskID string, notes []store.Note) error {
	for _, n := range notes {
		n.TaskID = taskID
		if _, _, err := tx.CreateNote(ctx, n); err != nil {
			return err
		}
	}
	return nil
}

// openNoteCard is the task's open daemon question with the action, if any.
func openNoteCard(ctx context.Context, tx store.Tx, taskID string, action request.Action) (*store.Request, *request.Question, error) {
	open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestQuestion})
	if err != nil {
		return nil, nil, err
	}
	for _, r := range open {
		var q request.Question
		if r.RaisedBy == store.RaisedByDaemon && json.Unmarshal(r.Payload, &q) == nil && q.Action == action {
			return &r, &q, nil
		}
	}
	return nil, nil, nil
}

// notesByID are the task's notes with the IDs, in their order.
func notesByID(ctx context.Context, tx store.Tx, taskID string, ids []string) ([]store.Note, error) {
	all, err := tx.ListNotes(ctx, taskID)
	if err != nil {
		return nil, err
	}
	out := make([]store.Note, 0, len(ids))
	for _, id := range ids {
		if i := slices.IndexFunc(all, func(n store.Note) bool { return n.ID == id }); i >= 0 {
			out = append(out, all[i])
		}
	}
	return out, nil
}

// settleNotes moves the question's notes that are still new to state, and
// returns them.
func settleNotes(ctx context.Context, tx store.Tx, ids []string, state store.NoteState) ([]store.Note, error) {
	var settled []store.Note
	for _, id := range ids {
		changed := false
		n, err := tx.UpdateNote(ctx, id, func(n *store.Note) error {
			if n.State == store.NoteNew {
				n.State, changed = state, true
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if changed {
			settled = append(settled, *n)
		}
	}
	return settled, nil
}

func noteIDs(notes []store.Note) []string {
	ids := make([]string, len(notes))
	for i, n := range notes {
		ids[i] = n.ID
	}
	return ids
}
