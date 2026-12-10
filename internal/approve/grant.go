package approve

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/column/hopper/internal/run"
)

// Grant is Ben's decision on a grant request, kept on this laptop. Asked is
// the request as he was shown it; the daemon cannot change it after he
// decides. An approved grant approves the runs that fall inside its scope
// until it expires, reaches MaxRuns or is revoked.
type Grant struct {
	ID        string    `json:"id"`
	RequestID string    `json:"request_id"`
	TaskID    string    `json:"task_id"`
	Asked     run.Grant `json:"asked"`
	Decision  Decision  `json:"decision"`
	// Note is Ben's reason for a denial.
	Note      string    `json:"note,omitempty"`
	DecidedAt time.Time `json:"decided_at"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
	MaxRuns   int       `json:"max_runs"`
	Used      int       `json:"used"`
	RevokedAt time.Time `json:"revoked_at,omitzero"`
	// Reported is whether the daemon has the decision.
	Reported bool `json:"reported"`
}

var errGrantSpent = &refusal{"the run grant expired, reached its run cap or was revoked before the run was approved"}

const grantColumns = `id, request_id, task_id, asked, decision, note, decided_at, expires_at, max_runs, used, revoked_at, reported`

var idEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

func newGrantID() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return "grant-" + idEncoding.EncodeToString(b)
}

func (s *Service) createGrant(ctx context.Context, g Grant) error {
	asked, err := json.Marshal(g.Asked)
	if err != nil {
		return fmt.Errorf("encode run grant %s: %w", g.ID, err)
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO run_grant (`+grantColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, '', 0)`,
		g.ID, g.RequestID, g.TaskID, string(asked), g.Decision, g.Note,
		formatTime(g.DecidedAt), formatTime(g.ExpiresAt), g.MaxRuns)
	if err != nil {
		return fmt.Errorf("record the decision on %s: %w", g.RequestID, err)
	}
	return nil
}

func (s *Service) getGrant(ctx context.Context, id string) (*Grant, error) {
	list, err := queryGrants(ctx, s.db, `WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("run grant %s: %w", id, ErrNotFound)
	}
	return &list[0], nil
}

func (s *Service) grantForRequest(ctx context.Context, requestID string) (*Grant, error) {
	list, err := queryGrants(ctx, s.db, `WHERE request_id = ?`, requestID)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// approvedGrants are every approved grant not yet revoked, soonest to
// expire first; whether each is live is for the caller to check at its now.
func (s *Service) approvedGrants(ctx context.Context) ([]Grant, error) {
	return queryGrants(ctx, s.db, `WHERE decision = ? AND revoked_at = '' ORDER BY expires_at, id`, Approved)
}

func (s *Service) unreportedGrants(ctx context.Context) ([]Grant, error) {
	return queryGrants(ctx, s.db, `WHERE reported = 0 ORDER BY decided_at, id`)
}

func (s *Service) markGrantReported(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE run_grant SET reported = 1 WHERE id = ?`, id); err != nil {
		return fmt.Errorf("mark run grant %s reported: %w", id, err)
	}
	return nil
}

// revokeGrant ends a grant now; the runs it already approved carry on.
func (s *Service) revokeGrant(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `
UPDATE run_grant
SET revoked_at = ?
WHERE
    id = ?
    AND decision = ?
    AND revoked_at = ''`, formatTime(s.now()), id, Approved)
	if err != nil {
		return fmt.Errorf("revoke run grant %s: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return refused("%s is not an approved grant that is still in force", id)
	}
	return nil
}

// useGrants counts one run against each grant in tx, refusing if any is no
// longer live, so a grant's cap, expiry and revocation hold at the moment a
// run is approved.
func useGrants(
	ctx context.Context,
	tx *sql.Tx,
	ids []string,
	now time.Time,
) error {
	for _, id := range ids {
		list, err := queryGrants(ctx, tx, `WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if len(list) == 0 || !list[0].Live(now) {
			return fmt.Errorf("%s: %w", id, errGrantSpent)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE run_grant SET used = used + 1 WHERE id = ?`, id); err != nil {
			return fmt.Errorf("count a run against %s: %w", id, err)
		}
	}
	return nil
}

type grantQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func queryGrants(
	ctx context.Context,
	q grantQuerier,
	where string,
	args ...any,
) ([]Grant, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+grantColumns+` FROM run_grant `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("query run grants: %w", err)
	}
	defer rows.Close()
	var list []Grant
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read run grants: %w", err)
	}
	return list, nil
}

func scanGrant(rows *sql.Rows) (Grant, error) {
	var (
		g                               Grant
		asked, decided, expires, revoke string
	)
	err := rows.Scan(&g.ID, &g.RequestID, &g.TaskID, &asked, &g.Decision, &g.Note, &decided, &expires,
		&g.MaxRuns, &g.Used, &revoke, &g.Reported)
	if err != nil {
		return Grant{}, fmt.Errorf("scan run grant: %w", err)
	}
	if err := json.Unmarshal([]byte(asked), &g.Asked); err != nil {
		return Grant{}, fmt.Errorf("run grant %s: decode: %w", g.ID, err)
	}
	for _, t := range []struct {
		raw string
		to  *time.Time
	}{{decided, &g.DecidedAt}, {expires, &g.ExpiresAt}, {revoke, &g.RevokedAt}} {
		if *t.to, err = parseTime(t.raw); err != nil {
			return Grant{}, fmt.Errorf("run grant %s: %w", g.ID, err)
		}
	}
	return g, nil
}

// formatTime writes a fixed number of digits, so times sort as text.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

func parseTime(raw string) (time.Time, error) {
	if strings.TrimSpace(raw) == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse time %q: %w", raw, err)
	}
	return t, nil
}
