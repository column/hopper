package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/column/hopper/internal/ids"
)

type RequestType string

const (
	RequestQuestion  RequestType = "question"
	RequestReview    RequestType = "review"
	RequestRun       RequestType = "run"
	RequestRunGrant  RequestType = "run_grant"
	RequestReviewers RequestType = "reviewers"
	RequestMerge     RequestType = "merge"
	RequestClose     RequestType = "close"
	// RequestDone is a chat's agent saying it finished every todo: Ben
	// closes the chat or says what else to do.
	RequestDone    RequestType = "done"
	RequestError   RequestType = "error"
	RequestProblem RequestType = "problem"
)

type RequestState string

const (
	RequestOpen      RequestState = "open"
	RequestAnswered  RequestState = "answered"
	RequestCancelled RequestState = "cancelled"
	// RequestHeld is a daemon card taken off the page while the coder works,
	// to come back once it is idle.
	RequestHeld RequestState = "held"
)

type RaisedBy string

const (
	RaisedByAgent  RaisedBy = "agent"
	RaisedByDaemon RaisedBy = "daemon"
)

const (
	EventRequestRaised    EventType = "request.raised"
	EventRequestAnswered  EventType = "request.answered"
	EventRequestCancelled EventType = "request.cancelled"
	EventRequestHeld      EventType = "request.held"
	EventRequestReleased  EventType = "request.released"
)

type Request struct {
	ID         string          `json:"id"`
	TaskID     string          `json:"task_id"`
	SessionID  string          `json:"session_id,omitempty"`
	Type       RequestType     `json:"type"`
	Payload    json.RawMessage `json:"payload"`
	State      RequestState    `json:"state"`
	Answer     json.RawMessage `json:"answer,omitempty"`
	RaisedBy   RaisedBy        `json:"raised_by"`
	CreatedAt  time.Time       `json:"created_at"`
	AnsweredAt time.Time       `json:"answered_at,omitzero"`
}

type RequestFilter struct {
	TaskID        string
	Type          RequestType
	IncludeClosed bool
	// Held also keeps held requests, which IncludeClosed keeps too.
	Held bool
	// Since keeps requests raised at or after it; zero keeps all.
	Since time.Time
	// Unfinished keeps runs with a step still pending, approved or running.
	Unfinished bool
}

const requestColumns = `id, task_id, session_id, type, payload, state, answer, raised_by, created_at, answered_at`

// CreateRequest records a request and, for a run, one run row per step, all
// in one transaction.
func (s *Store) CreateRequest(
	ctx context.Context,
	r Request,
	runs ...Run,
) (*Request, error) {
	if r.TaskID == "" {
		return nil, errors.New("create request: missing task ID")
	}
	now := s.now()
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		return insertRequest(ctx, tx, now, &r, runs)
	})
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// insertRequest records r, with its runs, in tx. It sets r's ID, state and
// creation time.
func insertRequest(
	ctx context.Context,
	tx *sql.Tx,
	now time.Time,
	r *Request,
	runs []Run,
) error {
	if r.Type == "" {
		return errors.New("create request: missing type")
	}
	if !json.Valid(r.Payload) {
		return fmt.Errorf("create %s request: payload is not valid JSON", r.Type)
	}
	r.ID = ids.New(ids.Request)
	r.State = RequestOpen
	r.CreatedAt = now
	normalizeRequestTimes(r)
	if _, err := getTask(ctx, tx, r.TaskID); err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	_, err := tx.ExecContext(ctx, `
INSERT INTO request (`+requestColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, requestValues(r)...)
	if err != nil {
		return fmt.Errorf("insert request: %w", err)
	}
	if err := appendRequestEvent(ctx, tx, now, EventRequestRaised, r); err != nil {
		return err
	}
	for _, run := range runs {
		run.ID = ids.New(ids.Run)
		run.RequestID = r.ID
		run.State = RunPending
		if err := insertRun(ctx, tx, now, r.TaskID, &run); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) GetRequest(ctx context.Context, id string) (*Request, error) {
	return getRequest(ctx, s.db, id)
}

func (s *Store) ListRequests(ctx context.Context, filter RequestFilter) ([]Request, error) {
	return listRequests(ctx, s.db, filter)
}

func listRequests(
	ctx context.Context,
	q querier,
	filter RequestFilter,
) ([]Request, error) {
	rows, err := q.QueryContext(ctx, `
SELECT `+requestColumns+`
FROM request
WHERE
    (? = '' OR task_id = ?)
    AND (? = '' OR type = ?)
    AND (? OR state = ? OR ? AND state = ?)
    AND created_at >= ?
    AND (
        NOT ?
        OR EXISTS (
            SELECT 1
            FROM run
            WHERE
                run.request_id = request.id
                AND run.state IN (?, ?, ?)
        )
    )
ORDER BY created_at, rowid`,
		filter.TaskID, filter.TaskID, filter.Type, filter.Type, filter.IncludeClosed, RequestOpen, filter.Held, RequestHeld, formatTime(filter.Since),
		filter.Unfinished, RunPending, RunApproved, RunRunning)
	if err != nil {
		return nil, fmt.Errorf("query requests: %w", err)
	}
	defer rows.Close()

	var requests []Request
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		requests = append(requests, *r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read requests: %w", err)
	}
	return requests, nil
}

func (s *Store) UpdateRequest(
	ctx context.Context,
	id string,
	eventType EventType,
	update func(*Request) error,
) (*Request, error) {
	var updated *Request
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		updated, err = updateRequest(ctx, tx, s.now(), id, eventType, update)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func updateRequest(
	ctx context.Context,
	q querier,
	now time.Time,
	id string,
	eventType EventType,
	update func(*Request) error,
) (*Request, error) {
	r, err := getRequest(ctx, q, id)
	if err != nil {
		return nil, err
	}
	if err := update(r); err != nil {
		return nil, err
	}
	if r.ID != id {
		return nil, fmt.Errorf("update request %s: the ID cannot change", id)
	}
	normalizeRequestTimes(r)
	if err := writeRequest(ctx, q, r); err != nil {
		return nil, err
	}
	if err := appendRequestEvent(ctx, q, now, eventType, r); err != nil {
		return nil, err
	}
	return r, nil
}

func writeRequest(
	ctx context.Context,
	q querier,
	r *Request,
) error {
	values := requestValues(r)
	_, err := q.ExecContext(ctx, `
UPDATE request
SET
    task_id = ?,
    session_id = ?,
    type = ?,
    payload = ?,
    state = ?,
    answer = ?,
    raised_by = ?,
    created_at = ?,
    answered_at = ?
WHERE id = ?`, append(values[1:], r.ID)...)
	if err != nil {
		return fmt.Errorf("update request %s: %w", r.ID, err)
	}
	return nil
}

func getRequest(
	ctx context.Context,
	q querier,
	id string,
) (*Request, error) {
	row := q.QueryRowContext(ctx, `
SELECT `+requestColumns+`
FROM request
WHERE id = ?`, id)
	r, err := scanRequest(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("request %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

func scanRequest(row rowScanner) (*Request, error) {
	var (
		r                     Request
		payload, answer       string
		createdAt, answeredAt string
	)
	err := row.Scan(
		&r.ID, &r.TaskID, &r.SessionID, &r.Type, &payload, &r.State, &answer, &r.RaisedBy, &createdAt, &answeredAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("scan request: %w", err)
	}
	r.Payload = json.RawMessage(payload)
	if answer != "" {
		r.Answer = json.RawMessage(answer)
	}
	if r.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("request %s created_at: %w", r.ID, err)
	}
	if r.AnsweredAt, err = parseTime(answeredAt); err != nil {
		return nil, fmt.Errorf("request %s answered_at: %w", r.ID, err)
	}
	return &r, nil
}

func normalizeRequestTimes(r *Request) {
	r.CreatedAt = storedTime(r.CreatedAt)
	r.AnsweredAt = storedTime(r.AnsweredAt)
}

func requestValues(r *Request) []any {
	return []any{
		r.ID, r.TaskID, r.SessionID, r.Type, string(r.Payload), r.State, string(r.Answer), r.RaisedBy,
		formatTime(r.CreatedAt), formatTime(r.AnsweredAt),
	}
}

func appendRequestEvent(
	ctx context.Context,
	q querier,
	now time.Time,
	eventType EventType,
	r *Request,
) error {
	payload, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode request %s: %w", r.ID, err)
	}
	_, err = appendEvent(ctx, q, now, Event{TaskID: r.TaskID, Type: eventType, Payload: payload})
	return err
}

// AnsweredFilter picks the answered requests of TaskIDs whose answer was
// given By someone, answered at or after Since.
type AnsweredFilter struct {
	TaskIDs []string
	By      string
	Since   time.Time
}

// ListAnsweredBy is the requests of the filter's tasks that its By answered,
// newest answer first.
func (s *Store) ListAnsweredBy(ctx context.Context, filter AnsweredFilter) ([]Request, error) {
	if len(filter.TaskIDs) == 0 || filter.By == "" {
		return []Request{}, nil
	}
	args := make([]any, 0, len(filter.TaskIDs)+3)
	for _, id := range filter.TaskIDs {
		args = append(args, id)
	}
	args = append(args, RequestAnswered, formatTime(filter.Since), filter.By)
	rows, err := s.db.QueryContext(ctx, `
SELECT `+requestColumns+`
FROM request
WHERE
    task_id IN (?`+strings.Repeat(", ?", len(filter.TaskIDs)-1)+`)
    AND state = ?
    AND answered_at >= ?
    AND json_extract(answer, '$.by') = ?
ORDER BY answered_at DESC, rowid DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("query answered requests: %w", err)
	}
	defer rows.Close()
	requests := []Request{}
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		requests = append(requests, *r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read answered requests: %w", err)
	}
	return requests, nil
}
