package store

import (
	"context"
	"encoding/json"
	"fmt"
)

const (
	// NotePRComments is a PR review comment, review body or conversation
	// comment; NoteCIFailed is one failing check.
	NotePRComments NoteSource = "pr_comments"
	NoteCIFailed   NoteSource = "ci_failed"

	// EventRequestUpdated is an open request whose payload changed, such as
	// a notes card that more notes joined.
	EventRequestUpdated EventType = "request.updated"
	// EventRebaseSent records the PR head the coder was sent to rebase at.
	EventRebaseSent EventType = "pr.rebase_sent"
)

type rebaseSent struct {
	Head string `json:"head"`
}

// RecordRebase records that the coder was sent to rebase the task's PR at
// head, so it is sent once per head.
func (tx Tx) RecordRebase(ctx context.Context, taskID, head string) error {
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventRebaseSent, rebaseSent{Head: head})
}

// RebasedHeads are the PR heads the coder of the task was sent to rebase at.
func (s *Store) RebasedHeads(ctx context.Context, taskID string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT payload
FROM event
WHERE task_id = ? AND type = ?`, taskID, EventRebaseSent)
	if err != nil {
		return nil, fmt.Errorf("query rebases of %s: %w", taskID, err)
	}
	defer rows.Close()
	heads := map[string]bool{}
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return nil, fmt.Errorf("scan rebase of %s: %w", taskID, err)
		}
		var r rebaseSent
		if err := json.Unmarshal(payload, &r); err != nil {
			return nil, fmt.Errorf("decode rebase of %s: %w", taskID, err)
		}
		heads[r.Head] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read rebases of %s: %w", taskID, err)
	}
	return heads, nil
}

// ListNotes returns the task's notes in tx, oldest first.
func (tx Tx) ListNotes(ctx context.Context, taskID string) ([]Note, error) {
	rows, err := tx.tx.QueryContext(ctx, `
SELECT `+noteColumns+`
FROM note
WHERE task_id = ?
ORDER BY created_at, rowid`, taskID)
	if err != nil {
		return nil, fmt.Errorf("query notes: %w", err)
	}
	defer rows.Close()
	var notes []Note
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		notes = append(notes, *n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read notes: %w", err)
	}
	return notes, nil
}
