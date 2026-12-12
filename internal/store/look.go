package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

const EventTicketLook EventType = "ticket.look"

// TicketLook is filing's mark on a ticket: Look brings it to Ben on its dev
// server before it ships.
type TicketLook struct {
	Ticket string `json:"ticket"`
	Look   bool   `json:"look"`
}

// SetTicketLook records whether the ticket is a look ticket, with its event
// when that changes.
func (s *Store) SetTicketLook(ctx context.Context, l TicketLook) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		was, err := isLookTicket(ctx, tx, l.Ticket)
		if err != nil || was == l.Look {
			return err
		}
		if l.Look {
			_, err = tx.ExecContext(ctx, `INSERT INTO look_ticket (ticket, created_at) VALUES (?, ?)`, l.Ticket, formatTime(s.now()))
		} else {
			_, err = tx.ExecContext(ctx, `DELETE FROM look_ticket WHERE ticket = ?`, l.Ticket)
		}
		if err != nil {
			return fmt.Errorf("mark %s look %v: %w", l.Ticket, l.Look, err)
		}
		return appendJSONEvent(ctx, tx, s.now(), "", EventTicketLook, l)
	})
}

// IsLookTicket reports whether filing marked the ticket look.
func (s *Store) IsLookTicket(ctx context.Context, ticket string) (bool, error) {
	return isLookTicket(ctx, s.db, ticket)
}

func (tx Tx) IsLookTicket(ctx context.Context, ticket string) (bool, error) {
	return isLookTicket(ctx, tx.tx, ticket)
}

func isLookTicket(ctx context.Context, q querier, ticket string) (bool, error) {
	if ticket == "" {
		return false, nil
	}
	var one int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM look_ticket WHERE ticket = ?`, ticket).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read whether %s is a look ticket: %w", ticket, err)
	}
	return true, nil
}
