package approve

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/runlog"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
	"github.com/column/hopper/internal/workflow"
)

// GrantRequestStatus is a grant request awaiting Ben, checked on this laptop,
// with the digest an approval must carry.
type GrantRequestStatus struct {
	ID        string    `json:"id"`
	TaskID    string    `json:"task_id"`
	SessionID string    `json:"session_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	Asked     run.Grant `json:"asked"`
	// Words is the scope in plain words.
	Words string `json:"words"`
	// Minutes is the asked duration, which the page shows and sends back.
	Minutes int    `json:"minutes,omitempty"`
	Digest  string `json:"digest,omitempty"`
	// Problem is why this laptop refuses the grant, such as a site that is
	// never granted. Such a request can only be denied.
	Problem string `json:"problem,omitempty"`
}

// GrantStatus is a grant in force on this laptop.
type GrantStatus struct {
	Grant
	Words string `json:"words"`
}

type GrantsView struct {
	Requests []GrantRequestStatus `json:"requests"`
	Live     []GrantStatus        `json:"live"`
}

// Grants returns the grant requests awaiting Ben and the grants in force.
func (s *Service) Grants(ctx context.Context) (GrantsView, error) {
	if err := s.refreshGrantRequests(ctx); err != nil {
		slog.Warn("read run grant requests from the daemon", "err", err)
	}
	v := GrantsView{Requests: []GrantRequestStatus{}, Live: []GrantStatus{}}
	for _, g := range s.heldGrantRequests() {
		v.Requests = append(v.Requests, grantRequestStatus(g))
	}
	approved, err := s.approvedGrants(ctx)
	if err != nil {
		return GrantsView{}, err
	}
	now := s.now()
	for _, g := range approved {
		if g.Live(now) {
			v.Live = append(v.Live, GrantStatus{Grant: g, Words: g.Asked.Scope.Words()})
		}
	}
	return v, nil
}

// LiveGrant reports whether a grant on the site is in force, which keeps the
// bastion up (D-17). It reads only the database, so a site can call it.
func (s *Service) LiveGrant(on run.Site) bool {
	approved, err := s.approvedGrants(context.Background())
	if err != nil {
		slog.Warn("read run grants", "err", err)
		return false
	}
	now := s.now()
	return slices.ContainsFunc(approved, func(g Grant) bool { return g.Asked.Scope.Site == on && g.Live(now) })
}

// ApproveGrant approves a grant request as Ben was shown it, for duration
// and maxRuns, which may shorten and lower what was asked but never raise
// it. Empty or zero keep what was asked.
func (s *Service) ApproveGrant(
	ctx context.Context,
	requestID, digest, duration string,
	maxRuns int,
) (GrantStatus, error) {
	req, err := s.grantRequest(ctx, requestID)
	if err != nil {
		return GrantStatus{}, err
	}
	st := grantRequestStatus(req)
	if st.Problem != "" {
		return GrantStatus{}, refused("%s cannot be approved: %s", requestID, st.Problem)
	}
	if digest != st.Digest {
		return GrantStatus{}, fmt.Errorf("%w (given %.12s, now %.12s)", ErrDigestMismatch, digest, st.Digest)
	}
	length, runs, err := approvedLimits(req.Grant, duration, maxRuns)
	if err != nil {
		return GrantStatus{}, err
	}
	now := s.now()
	g := Grant{
		ID:        newGrantID(),
		RequestID: req.ID,
		TaskID:    req.TaskID,
		Asked:     req.Grant,
		Decision:  Approved,
		DecidedAt: now,
		ExpiresAt: now.Add(length),
		MaxRuns:   runs,
	}
	if err := s.decideGrant(ctx, g); err != nil {
		return GrantStatus{}, err
	}
	slog.Info("run grant approved", "request", req.ID, "run_grant", g.ID, "scope", g.Asked.Scope.Words(), "expires_at", g.ExpiresAt, "max_runs", runs)
	s.Wake()
	return GrantStatus{Grant: g, Words: g.Asked.Scope.Words()}, nil
}

// approvedLimits are the length and run cap Ben approved: what was asked,
// or less.
func approvedLimits(
	asked run.Grant,
	duration string,
	maxRuns int,
) (time.Duration, int, error) {
	want, err := asked.Length()
	if err != nil {
		return 0, 0, err
	}
	length := want
	if duration != "" {
		if length, err = run.GrantLength(duration); err != nil {
			return 0, 0, err
		}
	}
	if length > want {
		return 0, 0, validate.Errorf("duration %s is longer than the %s asked for; a grant can be shortened, never lengthened", length, want)
	}
	runs := asked.Runs()
	switch {
	case maxRuns == 0:
	case maxRuns < 0:
		return 0, 0, validate.Errorf("max_runs %d must be at least 1", maxRuns)
	case maxRuns > runs:
		return 0, 0, validate.Errorf("max_runs %d is more than the %d asked for; a cap can be lowered, never raised", maxRuns, runs)
	default:
		runs = maxRuns
	}
	return length, runs, nil
}

// DenyGrant denies a grant request; the agent is told the reason.
func (s *Service) DenyGrant(
	ctx context.Context,
	requestID, reason string,
) error {
	if err := validate.Text("reason", reason, run.ReasonLimit); err != nil {
		return err
	}
	req, err := s.grantRequest(ctx, requestID)
	if err != nil {
		return err
	}
	g := Grant{
		ID:        newGrantID(),
		RequestID: req.ID,
		TaskID:    req.TaskID,
		Asked:     req.Grant,
		Decision:  Denied,
		Note:      reason,
		DecidedAt: s.now(),
	}
	if err := s.decideGrant(ctx, g); err != nil {
		return err
	}
	slog.Info("run grant denied", "request", req.ID)
	return nil
}

// RevokeGrant ends a grant now. The run it approved last carries on; the
// next run asks Ben.
func (s *Service) RevokeGrant(ctx context.Context, id string) (GrantStatus, error) {
	if _, err := s.getGrant(ctx, id); err != nil {
		return GrantStatus{}, err
	}
	if err := s.revokeGrant(ctx, id); err != nil {
		return GrantStatus{}, err
	}
	g, err := s.getGrant(ctx, id)
	if err != nil {
		return GrantStatus{}, err
	}
	slog.Info("run grant revoked", "run_grant", id, "used", g.Used, "max_runs", g.MaxRuns)
	s.grantsChanged()
	return GrantStatus{Grant: *g, Words: g.Asked.Scope.Words()}, nil
}

func (s *Service) decideGrant(ctx context.Context, g Grant) error {
	decided, err := s.grantForRequest(ctx, g.RequestID)
	if err != nil {
		return err
	}
	if decided != nil {
		return refused("%s is already %s", g.RequestID, decided.Decision)
	}
	if err := s.createGrant(ctx, g); err != nil {
		return err
	}
	s.forgetGrantRequest(g.RequestID)
	s.grantsChanged()
	s.wakeGrantReports()
	return nil
}

func (s *Service) grantRequest(ctx context.Context, id string) (workflow.GrantView, error) {
	if g, ok := s.heldGrantRequest(id); ok {
		return g, nil
	}
	if err := s.refreshGrantRequests(ctx); err != nil {
		return workflow.GrantView{}, err
	}
	if g, ok := s.heldGrantRequest(id); ok {
		return g, nil
	}
	return workflow.GrantView{}, fmt.Errorf("run grant request %s: %w", id, ErrNotFound)
}

func grantRequestStatus(g workflow.GrantView) GrantRequestStatus {
	st := GrantRequestStatus{
		ID:        g.ID,
		TaskID:    g.TaskID,
		SessionID: g.SessionID,
		CreatedAt: g.CreatedAt,
		Asked:     g.Grant,
		Words:     g.Grant.Scope.Words(),
	}
	if err := g.Grant.Validate(); err != nil {
		st.Problem = err.Error()
		return st
	}
	length, _ := g.Grant.Length()
	st.Minutes = int(length / time.Minute)
	st.Digest = GrantDigest(g.Grant)
	return st
}

// refreshGrantRequests holds the grant requests the daemon has open that
// this laptop has not decided.
func (s *Service) refreshGrantRequests(ctx context.Context) error {
	open, err := s.daemon.OpenGrants(ctx)
	if err != nil {
		return err
	}
	held := map[string]workflow.GrantView{}
	for _, g := range open {
		decided, err := s.grantForRequest(ctx, g.ID)
		if err != nil {
			return err
		}
		if decided == nil {
			held[g.ID] = g
		}
	}
	s.gmu.Lock()
	changed := !slices.Equal(slices.Sorted(maps.Keys(held)), slices.Sorted(maps.Keys(s.grantRequests)))
	s.grantRequests = held
	s.gmu.Unlock()
	if changed {
		s.grantsChanged()
	}
	return nil
}

func (s *Service) heldGrantRequests() []workflow.GrantView {
	s.gmu.Lock()
	defer s.gmu.Unlock()
	list := slices.Collect(maps.Values(s.grantRequests))
	slices.SortFunc(list, func(a, b workflow.GrantView) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return list
}

func (s *Service) heldGrantRequest(id string) (workflow.GrantView, bool) {
	s.gmu.Lock()
	defer s.gmu.Unlock()
	g, ok := s.grantRequests[id]
	return g, ok
}

func (s *Service) forgetGrantRequest(id string) {
	s.gmu.Lock()
	defer s.gmu.Unlock()
	delete(s.grantRequests, id)
}

func (s *Service) wakeGrantReports() {
	select {
	case s.grantReports <- struct{}{}:
	default:
	}
}

// reportGrants sends the daemon each decision it does not have yet, when
// woken and every refreshInterval, until ctx ends. A decision waits there
// until the agent's turn ends, so each pass runs apart from the loop and from
// the run refresh.
func (s *Service) reportGrants(ctx context.Context) {
	var passes sync.WaitGroup
	defer passes.Wait()
	ticker := time.NewTicker(refreshInterval)
	defer ticker.Stop()
	for {
		passes.Go(func() {
			if err := s.reportDecisions(ctx, false); err != nil && ctx.Err() == nil {
				slog.Warn("report run grant decisions to the daemon; will retry", "err", err)
			}
		})
		select {
		case <-ctx.Done():
			return
		case <-s.grantReports:
		case <-ticker.C:
		}
	}
}

// ReportGrants reports every unreported decision, each on its own, so one
// busy agent holds up no other. A decision already being sent is not sent
// again; this waits for that delivery and takes its result.
func (s *Service) ReportGrants(ctx context.Context) error {
	return s.reportDecisions(ctx, true)
}

// reportDecisions is ReportGrants; without waitInFlight a decision already
// being sent is skipped, so the background loop never queues behind a busy
// agent.
func (s *Service) reportDecisions(ctx context.Context, waitInFlight bool) error {
	list, err := s.unreportedGrants(ctx)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	errs := make([]error, len(list))
	for i, g := range list {
		wg.Go(func() {
			r, mine := s.startReport(g.RequestID)
			if !mine && !waitInFlight {
				return
			}
			if mine {
				r.err = s.reportUnlessReported(ctx, g)
				s.endReport(g.RequestID, r)
			}
			select {
			case <-r.done:
				errs[i] = r.err
			case <-ctx.Done():
				errs[i] = ctx.Err()
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

// grantReport is one delivery of a decision; err is set before done closes.
type grantReport struct {
	done chan struct{}
	err  error
}

// reportUnlessReported sends g's decision unless a delivery that ended after
// the list was read has reported it since.
func (s *Service) reportUnlessReported(ctx context.Context, g Grant) error {
	cur, err := s.getGrant(ctx, g.ID)
	if err != nil {
		return err
	}
	if cur.Reported {
		return nil
	}
	return s.reportGrant(ctx, *cur)
}

// reportGrant sends one decision. One the daemon refuses as invalid or
// unknown is dropped, since it never will accept it.
func (s *Service) reportGrant(ctx context.Context, g Grant) error {
	err := s.daemon.DecideGrant(ctx, g.RequestID, g.decision())
	var apiErr *api.Error
	switch {
	case err == nil:
		slog.Info("reported run grant decision", "request", g.RequestID, "decision", g.Decision)
	case errors.As(err, &apiErr) && (apiErr.Code == api.CodeInvalidParams || apiErr.Code == api.CodeNotFound):
		slog.Error("the daemon refused a run grant decision; dropping it", "request", g.RequestID, "err", err)
	default:
		return fmt.Errorf("report the decision on %s: %w", g.RequestID, err)
	}
	return s.markGrantReported(ctx, g.ID)
}

// startReport is the delivery under way for a request, or a new one this
// caller must make.
func (s *Service) startReport(requestID string) (r *grantReport, mine bool) {
	s.gmu.Lock()
	defer s.gmu.Unlock()
	if r, ok := s.reporting[requestID]; ok {
		return r, false
	}
	r = &grantReport{done: make(chan struct{})}
	s.reporting[requestID] = r
	return r, true
}

func (s *Service) endReport(requestID string, r *grantReport) {
	s.gmu.Lock()
	defer s.gmu.Unlock()
	delete(s.reporting, requestID)
	close(r.done)
}

func (g Grant) decision() workflow.GrantDecision {
	if g.Decision == Denied {
		return workflow.GrantDecision{Decision: workflow.GrantDenied, Reason: g.Note}
	}
	return workflow.GrantDecision{Decision: workflow.GrantApproved, RunGrantID: g.ID, ExpiresAt: g.ExpiresAt, MaxRuns: g.MaxRuns}
}

// grantRuns approves, under a live grant, each held run Ben has not decided
// any of whose every step falls inside one, and starts it. A run any step
// of which no grant covers is left for Ben. s.mu is held.
func (s *Service) grantRuns(ctx context.Context) error {
	if s.base == nil {
		return nil
	}
	approved, err := s.approvedGrants(ctx)
	if err != nil {
		return err
	}
	if len(approved) == 0 {
		return nil
	}
	ids := slices.Collect(maps.Keys(s.held))
	slices.SortFunc(ids, func(a, b string) int { return s.held[a].CreatedAt.Compare(s.held[b].CreatedAt) })
	for _, id := range ids {
		if err := s.grantRun(ctx, id, approved); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) grantRun(
	ctx context.Context,
	id string,
	approved []Grant,
) error {
	v := s.held[id]
	if !undecided(v) {
		return nil
	}
	decided, err := s.approvals(ctx, id)
	if err != nil || len(decided) > 0 {
		return err
	}
	commands, resolved, problem := s.compose(ctx, v)
	if problem != "" {
		return nil
	}
	steps := make([]GrantStep, len(commands))
	for i := range commands {
		steps[i] = GrantStep{Site: v.Run.Site, Command: commands[i], Resolved: resolved[i]}
	}
	seen, err := s.seenAt(ctx, id)
	if err != nil {
		return err
	}
	grantIDs, why := cover(grantsFor(approved, v.TaskID, seen), s.now(), steps)
	if grantIDs == nil {
		slog.Debug("run not covered by a run grant", "request", id, "why", why)
		return nil
	}
	st, err := s.status(ctx, v)
	if err != nil {
		return err
	}
	if st.Problem != "" || st.Next != 1 {
		return nil
	}
	if matched := Digest(v.Run, commands, resolved); st.Digest != matched {
		slog.Info("the run resolved differently as the run grant was checked; it waits for Ben", "request", id,
			"matched", matched, "now", st.Digest)
		return nil
	}
	every := map[int]bool{}
	for step := 1; step <= len(st.Steps); step++ {
		every[step] = true
	}
	if err := s.checkReady(ctx, v, st, every); err != nil {
		slog.Info("a run grant covers the run, but its site cannot take it; it waits for Ben", "request", id, "err", err)
		return nil
	}
	var (
		decisions []approval
		entries   []runlog.Entry
	)
	for step := 1; step <= len(st.Steps); step++ {
		d := s.decision(v, st, step, Approved, "")
		d.RunGrantID = grantIDs[step-1]
		e := decisionEntry(v, st, d)
		e.RunGrantID = d.RunGrantID
		decisions, entries = append(decisions, d), append(entries, e)
	}
	uses := slices.Compact(slices.Sorted(slices.Values(grantIDs)))
	err = s.record(ctx, decisions, entries, uses)
	if errors.Is(err, errGrantSpent) {
		slog.Info("a run grant ran out as the run was approved; it waits for Ben", "request", id, "err", err)
		return nil
	}
	if err != nil {
		return err
	}
	slog.Info("run approved by run grant", "request", id, "run_grants", uses, "digest", st.Digest)
	s.changed()
	s.grantsChanged()
	if err := s.refreshPinned(ctx, id); err != nil {
		return err
	}
	s.start(id)
	return nil
}

// grantsFor are the grants that may cover a run: those of its own task, which
// Ben approved before this laptop first saw the run. A run already waiting
// for him when he approved a grant stays his.
func grantsFor(approved []Grant, taskID string, seen time.Time) []Grant {
	return slices.DeleteFunc(slices.Clone(approved), func(g Grant) bool {
		return g.TaskID != taskID || !seen.After(g.DecidedAt)
	})
}

// noteSeen records when this laptop first saw each run. s.mu is held.
func (s *Service) noteSeen(ctx context.Context, ids []string) error {
	now := formatTime(s.now())
	for _, id := range ids {
		if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO run_seen (request_id, seen_at) VALUES (?, ?)`, id, now); err != nil {
			return fmt.Errorf("note run %s seen: %w", id, err)
		}
	}
	return nil
}

func (s *Service) seenAt(ctx context.Context, id string) (time.Time, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT seen_at FROM run_seen WHERE request_id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read when run %s was seen: %w", id, err)
	}
	return parseTime(raw)
}

// undecided is a run whose steps all still await a decision.
func undecided(v workflow.RunView) bool {
	return v.State == store.RequestOpen && !slices.ContainsFunc(v.Steps, func(st store.Run) bool { return st.State != store.RunPending })
}
