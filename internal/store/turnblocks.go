package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// EventProseQuestionBlocked records that a turn which ended asking Ben
// something in prose was kept going once to raise it in hopper.
const EventProseQuestionBlocked EventType = "session.prose_question_blocked"

// MarkProseQuestionBlocked records that the session's turn was kept going
// once for a question asked in prose.
func (tx Tx) MarkProseQuestionBlocked(
	ctx context.Context,
	taskID, sessionID string,
	turn int,
) error {
	return appendJSONEvent(ctx, tx.tx, tx.now, taskID, EventProseQuestionBlocked, verdictBlock{SessionID: sessionID, Turn: turn})
}

// ProseQuestionBlockedIn reports whether the session's turn was already kept
// going once for a question asked in prose.
func (tx Tx) ProseQuestionBlockedIn(
	ctx context.Context,
	taskID, sessionID string,
	turn int,
) (bool, error) {
	var blocked bool
	err := tx.tx.QueryRowContext(ctx, `
SELECT EXISTS (
    SELECT 1
    FROM event
    WHERE
        task_id = ?
        AND type = ?
        AND json_extract(payload, '$.session_id') = ?
        AND json_extract(payload, '$.turn') = ?
)`, taskID, EventProseQuestionBlocked, sessionID, turn).Scan(&blocked)
	if err != nil {
		return false, fmt.Errorf("look for a blocked prose question in %s: %w", sessionID, err)
	}
	return blocked, nil
}

// TurnStartedAt is when the session's turn started, or the zero time when no
// start was recorded.
func (s *Store) TurnStartedAt(
	ctx context.Context,
	taskID, sessionID string,
	turn int,
) (time.Time, error) {
	var at string
	err := s.db.QueryRowContext(ctx, `
SELECT at
FROM event
WHERE
    task_id = ?
    AND type = ?
    AND json_extract(payload, '$.id') = ?
    AND json_extract(payload, '$.turn') = ?
ORDER BY seq DESC
LIMIT 1`, taskID, EventSessionTurnStarted, sessionID, turn).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("find when turn %d of %s started: %w", turn, sessionID, err)
	}
	return parseTime(at)
}
