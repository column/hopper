package approve

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/runlog"
)

type Decision string

const (
	Approved Decision = "approved"
	Denied   Decision = "denied"
	// Allowlisted is a pci run hopper started with no card, since every
	// step is on the allow table and Ben turned the allowlist on.
	Allowlisted Decision = "allowlisted"
	// PlanRead is a read of a plan's ticket hopper started with no card:
	// the plan is implementing, and every step only reads.
	PlanRead Decision = runlog.DecisionPlanRead
	// Omitted is a step Ben left out when he approved others; it never runs.
	Omitted Decision = "omitted"
)

// approval is Ben's decision on one step. Each step is decided once, which
// is what keeps a step from ever running twice. Run is the request as he
// was shown it; the daemon cannot change it after he decides.
type approval struct {
	RequestID string
	TaskID    string
	Site      string
	Step      int
	RunID     string
	Digest    string
	Decision  Decision
	Reason    string
	Run       run.Request
	At        time.Time
	// RunGrantID is the grant that approved the step in Ben's place, if one did.
	RunGrantID string
}

const approvalColumns = `request_id, task_id, site, step, run_id, digest, decision, reason, run, at, run_grant_id`

// record saves decisions and their run log entries in one transaction, so a
// decision is never kept without the entry that reports it. A run approved
// by grants counts against each of them in the same transaction.
func (s *Service) record(
	ctx context.Context,
	approvals []approval,
	entries []runlog.Entry,
	grants []string,
) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback()
	if err := useGrants(ctx, tx, grants, s.now()); err != nil {
		return err
	}
	for _, a := range approvals {
		r, err := json.Marshal(a.Run)
		if err != nil {
			return fmt.Errorf("encode the run of %s: %w", a.RequestID, err)
		}
		_, err = tx.ExecContext(ctx, `
INSERT INTO approval (`+approvalColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			a.RequestID, a.TaskID, a.Site, a.Step, a.RunID, a.Digest, a.Decision, a.Reason, string(r),
			a.At.UTC().Format(time.RFC3339Nano), a.RunGrantID)
		if err != nil {
			return fmt.Errorf("record the decision on %s step %d: %w", a.RequestID, a.Step, err)
		}
	}
	for _, e := range entries {
		if err := s.log.CreateIn(ctx, tx, e); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit decisions: %w", err)
	}
	return nil
}

func (s *Service) approvals(ctx context.Context, requestID string) (map[int]approval, error) {
	list, err := s.queryApprovals(ctx, `
SELECT `+approvalColumns+`
FROM approval
WHERE request_id = ?`, requestID)
	if err != nil {
		return nil, err
	}
	byStep := map[int]approval{}
	for _, a := range list {
		byStep[a.Step] = a
	}
	return byStep, nil
}

func (s *Service) queryApprovals(
	ctx context.Context,
	query string,
	args ...any,
) ([]approval, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query approvals: %w", err)
	}
	defer rows.Close()
	var list []approval
	for rows.Next() {
		var (
			a     approval
			r, at string
		)
		err := rows.Scan(&a.RequestID, &a.TaskID, &a.Site, &a.Step, &a.RunID, &a.Digest, &a.Decision, &a.Reason, &r, &at, &a.RunGrantID)
		if err != nil {
			return nil, fmt.Errorf("scan approval: %w", err)
		}
		if err := json.Unmarshal([]byte(r), &a.Run); err != nil {
			return nil, fmt.Errorf("approval of %s step %d: decode run: %w", a.RequestID, a.Step, err)
		}
		if a.At, err = time.Parse(time.RFC3339Nano, at); err != nil {
			return nil, fmt.Errorf("approval of %s step %d: %w", a.RequestID, a.Step, err)
		}
		list = append(list, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read approvals: %w", err)
	}
	return list, nil
}
