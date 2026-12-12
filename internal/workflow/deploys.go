package workflow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
)

// eventDeploy is the event a timer waits for to count from a deploy.
const eventDeploy = "deploy"

// upgradeDeployBackfill is the one-off backfill of deploys for open tasks
// that shipped before hopper recorded them.
const upgradeDeployBackfill = "deploy_backfill"

// recordDeploy records d as the deploy of its task's current ship attempt,
// which ends the attempt's shipping, and dates the task's timers that wait
// for a deploy. An attempt that has its deploy keeps it.
func (s *Service) recordDeploy(ctx context.Context, tx store.Tx, d store.Deploy) error {
	if _, isPR := pr.ParseURL(d.Ref); isPR && d.PR == "" {
		d.PR = d.Ref
	}
	rec, made, err := tx.RecordDeploy(ctx, d)
	if err != nil || !made {
		return err
	}
	n, err := resolveTimers(ctx, tx, rec.TaskID, eventDeploy, rec.At)
	if err != nil {
		return err
	}
	if err := tx.DateChecks(ctx, rec.TaskID, rec.ID); err != nil {
		return err
	}
	if n > 0 {
		s.wakeTimers()
	}
	slog.Info("deploy recorded", "task", rec.TaskID, "attempt", rec.Attempt, "kind", rec.Kind, "sha", rec.SHA, "timers", n)
	return nil
}

// afterDeploy is what follows a ticket's deploy: its checks due at the
// deploy, then its retro, then its close card (card), which it returns as
// closeAfterRetro does.
func (s *Service) afterDeploy(ctx context.Context, t store.Task, card *request.Close) (closeStep, error) {
	step, err := s.closeAfterRetro(ctx, t, card)
	if err != nil {
		return nil, err
	}
	return holdForChecks(t, card, step)
}

// reopenShipped starts the next ship attempt of task t when its coder sends
// a fix to work that landed or shipped back through review: the fix lands,
// and is deployed, as its own commit, and the close card held for the last
// one no longer applies.
func reopenShipped(ctx context.Context, tx store.Tx, t store.Task) error {
	shipped := t.Stage == store.StageLanded
	if !shipped {
		_, err := tx.CurrentDeploy(ctx, t)
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return err
		default:
			shipped = true
		}
	}
	if !shipped {
		return nil
	}
	// A merged PR shipped the last attempt; the next one opens its own.
	p, err := tx.GetPR(ctx, t.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return err
	case p.State == store.PRMerged:
		if err := tx.ForgetPR(ctx, t.ID); err != nil {
			return err
		}
	}
	if _, err := tx.UpdateWaits(ctx, t.ID, map[store.WaitKind][]store.Wait{store.WaitProdLive: nil}); err != nil {
		return err
	}
	_, err = tx.UpdateTask(ctx, t.ID, func(next *store.Task) error {
		next.LandedSHA = ""
		next.DeployedAt = time.Time{}
		next.HeldClose = ""
		next.ShipAttempt++
		if p != nil && p.State == store.PRMerged && next.PRURL == p.URL {
			next.PRURL = ""
		}
		return nil
	})
	if err == nil {
		slog.Info("the coder sent a fix to shipped work back through review", "task", t.ID, "was", cmp.Or(t.LandedSHA, t.PRURL), "attempt", t.ShipAttempt+1)
	}
	return err
}

// shippedBefore reports whether url, a PR's, is what an earlier ship
// attempt of t deployed: GitHub still lists that merged PR for the branch,
// but it is not the current attempt's.
func (s *Service) shippedBefore(ctx context.Context, t store.Task, url string) (bool, error) {
	deploys, err := s.store.ListDeploys(ctx, t.ID)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(deploys, func(d store.Deploy) bool { return d.Attempt < t.ShipAttempt && d.PR == url }), nil
}

// withMergeCommit fills p's merge commit and time from GitHub when it has
// none, as for a PR merged before hopper recorded them. It reads GitHub, so
// it runs outside any transaction.
func (s *Service) withMergeCommit(ctx context.Context, p store.PR) (store.PR, error) {
	if p.State != store.PRMerged || p.MergeSHA != "" {
		return p, nil
	}
	ref, ok := pr.ParseURL(p.URL)
	reads := s.ghRead
	if reads == nil {
		reads = s.gh
	}
	if !ok || reads == nil {
		return p, fmt.Errorf("read the merge commit of %s: no repo or no gh to ask", p.URL)
	}
	rctx, cancel := context.WithTimeout(ctx, ghCallTimeout)
	defer cancel()
	statuses, failed, err := pr.Fetch(rctx, reads, []pr.Ref{ref})
	if err == nil {
		err = failed[ref]
	}
	if err != nil {
		return p, fmt.Errorf("read the merge commit of %s: %w", p.URL, err)
	}
	st := statuses[ref]
	if st.MergeSHA == "" {
		return p, fmt.Errorf("read the merge commit of %s: GitHub gave none", p.URL)
	}
	p.MergeSHA, p.MergedAt = st.MergeSHA, st.MergedAt
	return p, nil
}

// Shipped is a task with the deploy of its current ship attempt, if it has
// one.
type Shipped struct {
	store.Task
	Deploy *store.Deploy `json:"deploy,omitempty"`
}

// ShippedOf is task t, read again, with its current deploy.
func (s *Service) ShippedOf(ctx context.Context, taskID string) (*Shipped, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	out := &Shipped{Task: *t}
	d, err := s.store.CurrentDeploy(ctx, *t)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, err
	default:
		out.Deploy = d
	}
	return out, nil
}

// hasDeploy reports whether the task's current ship attempt has its deploy.
func (s *Service) hasDeploy(ctx context.Context, t store.Task) (bool, error) {
	_, err := s.store.CurrentDeploy(ctx, t)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// BackfillDeploys records, once, the deploys of open tasks that shipped
// before hopper recorded deploys: a deploy for one the coder deployed, and a
// land or merge for one whose shipping ended there. Their close cards came
// already, so nothing follows.
func (s *Service) BackfillDeploys(ctx context.Context) error {
	pending, err := s.store.UpgradePending(ctx, upgradeDeployBackfill)
	if err != nil || !pending {
		return err
	}
	tasks, prs, err := s.store.ListTasksWithPRs(ctx, store.TaskFilter{})
	if err != nil {
		return err
	}
	var deploys []store.Deploy
	for _, t := range tasks {
		p, hasPR := prs[t.ID]
		d, ok, err := s.backfilled(ctx, t, p, hasPR)
		if err != nil {
			return err
		}
		if ok {
			deploys = append(deploys, d)
		}
	}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		for _, d := range deploys {
			if err := s.recordDeploy(ctx, tx, d); err != nil {
				return err
			}
		}
		return tx.FinishUpgrade(ctx, upgradeDeployBackfill)
	})
	if err != nil {
		return fmt.Errorf("backfill deploys: %w", err)
	}
	slog.Info("deploys backfilled", "deploys", len(deploys))
	return nil
}

// backfilled is the deploy an open task t that shipped before deploys were
// recorded gets, if any.
func (s *Service) backfilled(ctx context.Context, t store.Task, p store.PR, hasPR bool) (store.Deploy, bool, error) {
	if t.Kind != store.TaskKindTask || !t.ClosedAt.IsZero() {
		return store.Deploy{}, false, nil
	}
	repo, _ := s.config().Repo(cmp.Or(t.Repo, s.config().DefaultRepo))
	d := store.Deploy{TaskID: t.ID, Repo: repo.Name, SHA: t.LandedSHA, Note: "backfilled"}
	switch {
	case !t.DeployedAt.IsZero():
		d.Kind, d.At = store.DeployDeploy, t.DeployedAt
		return d, true, nil
	case t.Stage == store.StageLanded && repo.DeployCommand == "":
		d.Kind = store.DeployLand
	case t.Stage == store.StagePR && hasPR && p.State == store.PRMerged:
		// The backfill runs before the daemon listens, so it reads nothing
		// from GitHub: a PR merged before merge commits were stored gets a
		// deploy without one, its PR URL saying which merge it was.
		d.Kind, d.SHA, d.Ref = store.DeployMerge, p.MergeSHA, p.URL
	default:
		return store.Deploy{}, false, nil
	}
	since, err := s.store.StageSince(ctx, t.ID, t.Stage)
	if err != nil {
		return store.Deploy{}, false, err
	}
	d.At = since
	return d, true, nil
}

// rolloutDeploy is the deploy the coder's hopper done records at the end of
// a merged PR's rollout, p: its merge commit, now live.
func rolloutDeploy(t store.Task, repo config.Repo, p *store.PR) store.Deploy {
	d := store.Deploy{TaskID: t.ID, Repo: repo.Name, Kind: store.DeployRollout, Ref: t.PRURL}
	if p != nil {
		d.SHA, d.Ref = p.MergeSHA, p.URL
	}
	return d
}

// rolloutPR is the merged PR of a task in rollout, with its merge commit
// read from GitHub when it has none: a rollout that began before hopper
// recorded merge commits. It runs before the transaction that records the
// rollout's deploy.
func (s *Service) rolloutPR(ctx context.Context, t store.Task) (*store.PR, error) {
	if t.Stage != store.StageRollout {
		return nil, nil
	}
	p, err := s.store.GetPR(ctx, t.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	withCommit, err := s.withMergeCommit(ctx, *p)
	if err != nil {
		return nil, validate.Errorf("%v; try hopper done again", err)
	}
	return &withCommit, nil
}

// deployedNow reports whether one of deploys is of t's current ship attempt.
func deployedNow(t store.Task, deploys []store.Deploy) bool {
	return slices.ContainsFunc(deploys, func(d store.Deploy) bool { return d.TaskID == t.ID && d.Attempt == t.ShipAttempt })
}

// stepOf is task t's step, given every deploy hopper knows of and its
// checks.
func stepOf(t store.Task, deploys []store.Deploy, cs []store.Check) task.Step {
	deployed := deployedNow(t, deploys)
	return task.StepOf(string(t.Kind), string(t.Stage), deployed, stepChecks(cs, deployed))
}

// commitURL is the commit's page on GitHub, or "" for a repo not on it.
func commitURL(repo config.Repo, sha string) string {
	if repo.GitHub == "" || sha == "" {
		return ""
	}
	return "https://github.com/" + repo.GitHub + "/commit/" + sha
}
