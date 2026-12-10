package store

import (
	"context"
	"database/sql"
)

// EventTicketMoved records an agent moving a Linear ticket through hopper.
const EventTicketMoved EventType = "ticket.moved"

// TicketMove is a ticket an agent moved, from one state to another.
type TicketMove struct {
	Ticket    string `json:"ticket"`
	From      string `json:"from"`
	To        string `json:"to"`
	SessionID string `json:"session_id"`
}

// RecordTicketMove records a ticket move on the task of the session that
// asked for it.
func (s *Store) RecordTicketMove(ctx context.Context, taskID string, m TicketMove) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		return appendJSONEvent(ctx, tx, s.now(), taskID, EventTicketMoved, m)
	})
}
