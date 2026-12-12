package approve

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/runlog"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

// startPlanReads starts every held run that is a plan read, oldest first.
// One that waits for its site is tried again at each refresh. s.mu is held.
func (s *Service) startPlanReads(ctx context.Context) error {
	ids := slices.Collect(maps.Keys(s.held))
	slices.SortFunc(ids, func(a, b string) int { return s.held[a].CreatedAt.Compare(s.held[b].CreatedAt) })
	for _, id := range ids {
		if err := s.startPlanRead(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// startPlanRead starts a run with no card when its task is a ticket of a plan
// that is implementing, so Ben approved its filing or runs it in auto mode,
// and every step only reads on the laptop or the bastion (D-3). The daemon
// says only which plan the task is in and its stage; what each step does is
// read here from the run itself. A bastion read starts even before hopper
// has read the bastion's targets, so it never waits as a card: its steps
// wait, approved, for Ben to start the bastion. Its decisions carry the
// digest of the run as composed, unresolved, since no one is shown where
// it lands; prepare checks that digest and that each step still reads. s.mu
// is held.
func (s *Service) startPlanRead(ctx context.Context, id string) error {
	v := s.held[id]
	if s.base == nil || s.quiesced || !undecided(v) {
		return nil
	}
	commands, err := planReadable(v)
	if err != nil {
		slog.Debug("run is not a plan read", "request", id, "why", err)
		return nil
	}
	decided, err := s.approvals(ctx, id)
	if err != nil || len(decided) > 0 {
		return err
	}
	st, err := s.status(ctx, v)
	if err != nil {
		return err
	}
	if (st.Problem != "" && !s.awaitsTargets(v.Run.Site)) || st.Next != 1 {
		return nil
	}
	digest := planReadDigest(v.Run, commands)
	every := map[int]bool{}
	for step := 1; step <= len(st.Steps); step++ {
		every[step] = true
	}
	if err := s.checkReady(ctx, v, st, every); err != nil {
		slog.Info("a plan read waits for its site", "request", id, "site", v.Run.Site, "err", err)
		return nil
	}
	var (
		decisions []approval
		entries   []runlog.Entry
	)
	for step := 1; step <= len(st.Steps); step++ {
		d := s.decision(v, st, step, PlanRead, "")
		d.Digest = digest
		decisions = append(decisions, d)
		entries = append(entries, decisionEntry(v, st, d))
	}
	if err := s.record(ctx, decisions, entries, nil); err != nil {
		return err
	}
	slog.Info("plan read started with no card", "request", id, "task", v.TaskID, "plan", v.PlanID, "steps", len(st.Steps), "digest", digest)
	s.changed()
	if err := s.refreshPinned(ctx, id); err != nil {
		return err
	}
	s.start(id)
	return nil
}

// planReadable is a plan read's commands, or why the run is not one.
func planReadable(v workflow.RunView) ([]run.Command, error) {
	if v.PlanID == "" {
		return nil, errors.New("its task is not a ticket of an open plan")
	}
	if v.PlanStage != store.StageImplementing {
		return nil, fmt.Errorf("plan %s is %s, not implementing", v.PlanID, v.PlanStage)
	}
	commands, err := v.Run.Compose()
	if err != nil {
		return nil, err
	}
	for i, step := range v.Run.Steps {
		if err := run.PlanRead(v.Run.Site, step, commands[i]); err != nil {
			return nil, fmt.Errorf("step %d: %w", i+1, err)
		}
	}
	return commands, nil
}

// planReadDigest binds a plan read to its steps as composed, without where
// they resolve.
func planReadDigest(r run.Request, commands []run.Command) string {
	return Digest(r, commands, make([]run.Resolved, len(commands)))
}

// targetsReader is a site whose targets hopper may not have read yet: the
// bastion, until Ben first starts it.
type targetsReader interface {
	KnowsTargets() bool
}

// awaitsTargets reports whether a run on the site cannot resolve only
// because hopper has not read the site's targets yet.
func (s *Service) awaitsTargets(on run.Site) bool {
	r, ok := s.sites[on].(targetsReader)
	return ok && !r.KnowsTargets()
}
