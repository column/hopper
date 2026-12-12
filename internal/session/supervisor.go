package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/harness"
	"github.com/column/hopper/internal/store"
)

const (
	// quickDeath is how soon after its start a session may die before the
	// death counts as a failure.
	quickDeath    = time.Minute
	supervisePoll = 10 * time.Second
	// noStartTimeout is how long a launched session has to start before the
	// supervisor stops it.
	noStartTimeout = 90 * time.Second
)

// Supervision is the workflow's side of the supervisor: the messages a
// replacement session reads, the failure count and Ben's error request.
type Supervision interface {
	// Replacing runs before a replacement for role on the task starts. It
	// hands the messages its predecessor could not take to the replacement
	// and queues what it reads first: the brief when it starts fresh, and a
	// note when its predecessor died mid-turn.
	Replacing(ctx context.Context, taskID string, role store.SessionRole, fresh, interrupted bool) error
	// SessionFailed counts a failure for role on the task, and reports
	// whether that was the last one tried, which raised an error request.
	SessionFailed(ctx context.Context, taskID string, role store.SessionRole, what, tried string) (bool, error)
	// Stuck reports whether the role's next message went unconfirmed too
	// often, which makes its session dead.
	Stuck(ctx context.Context, taskID string, role store.SessionRole) (bool, error)
	// SessionBlocked gives up on the role and raises Ben's error request
	// for a session that cannot go on by itself, and reports whether it did.
	SessionBlocked(ctx context.Context, taskID string, role store.SessionRole, what, tried string) (bool, error)
}

type roleKey struct {
	taskID string
	role   store.SessionRole
}

type supervision struct {
	sup    Supervision
	supCfg config.Supervisor
	sleep  func(ctx context.Context, d time.Duration) error

	passMu sync.Mutex
	supMu  sync.Mutex
	// roles holds one token per task and role being started or replaced.
	roles map[roleKey]chan struct{}
	// counted holds the dead sessions whose death has been counted.
	counted map[string]bool
	// ready holds the sessions whose screen showed them waiting for input
	// before their first turn; typing a draft hides that.
	ready map[string]bool
	// closing holds the tasks whose sessions StopTask stopped; a restart
	// takes a task off it.
	closing         map[string]bool
	lastReplacement time.Time
	// since is when this daemon began supervising; a session it adopted has
	// had noStartTimeout to start from then.
	since time.Time
}

// WithSupervision turns on the supervisor, which Run then calls.
func (s *Service) WithSupervision(sup Supervision, cfg config.Supervisor) *Service {
	s.sup, s.supCfg = sup, cfg
	s.counted = map[string]bool{}
	s.ready = map[string]bool{}
	return s
}

func (s *Service) runSupervisor(ctx context.Context) {
	s.supMu.Lock()
	s.since = s.now()
	s.supMu.Unlock()
	if err := s.adoptOrphans(ctx, s.now()); err != nil && ctx.Err() == nil {
		slog.Warn("settle replacements a stopped daemon left unlaunched", "err", err)
	}
	changed, stopWatching := s.store.WatchEvents()
	defer stopWatching()
	ticker := time.NewTicker(supervisePoll)
	defer ticker.Stop()
	for {
		if err := s.Supervise(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("supervise sessions", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-ticker.C:
		}
	}
}

// Supervise is one pass: each task's coder that should have a session and
// has none alive gets a replacement, resumed from the dead session's
// conversation when there is one; a stuck one is stopped first. A coder
// whose last sessions failed max_failures times in a row is left for Ben. A
// stuck reviewer is stopped and not replaced.
func (s *Service) Supervise(ctx context.Context) error {
	if s.sup == nil {
		return nil
	}
	s.passMu.Lock()
	defer s.passMu.Unlock()
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return err
	}
	var errs []error
	for _, t := range tasks {
		for _, role := range []store.SessionRole{store.SessionRoleMain, store.SessionRoleReview} {
			want, err := s.wanted(ctx, t, role)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if !want {
				continue
			}
			if err := s.superviseRole(ctx, t, role); err != nil {
				errs = append(errs, fmt.Errorf("supervise the %s of %s: %w", roleName(role), t.ID, err))
			}
		}
	}
	return errors.Join(errs...)
}

// wanted reports whether role on the task should have a session: the coder
// while the task is in coding, review, pr, landing, landed or checking, and in a chat;
// the reviewer while the review loop is in its agent phase. A paused task
// wants none: one that died while paused is replaced once it is resumed. The supervisor
// only stops a stuck reviewer; Replace starts one.
func (s *Service) wanted(ctx context.Context, t store.Task, role store.SessionRole) (bool, error) {
	if t.Worktree == "" || !t.ClosedAt.IsZero() || s.isClosing(t.ID) || t.Paused() {
		return false, nil
	}
	switch role {
	case store.SessionRoleMain:
		if t.Kind == store.TaskKindChat || t.Kind == store.TaskKindPlan {
			return true, nil
		}
		switch t.Stage {
		case store.StageCoding, store.StageReview, store.StagePR, store.StageRollout, store.StageLanding, store.StageLanded, store.StageChecking:
			return true, nil
		}
		return false, nil
	case store.SessionRoleReview:
		if t.Kind != store.TaskKindTask {
			return false, nil
		}
		return s.store.InAgentReview(ctx, t.ID)
	}
	return false, nil
}

// superviseRole replaces the role's session if it died. A role whose
// session never launched is the start loop's to start, and to retry.
func (s *Service) superviseRole(ctx context.Context, t store.Task, role store.SessionRole) error {
	release, ok := s.tryClaimRole(roleKey{t.ID, role})
	if !ok {
		return nil
	}
	defer release()

	sessions, err := s.roleSessions(ctx, t.ID, role)
	if err != nil {
		return err
	}
	if launched, err := s.launchedSinceInLine(ctx, t.ID, sessions); err != nil || !launched {
		return err
	}
	dead := sessions[len(sessions)-1]
	if fromBefore, err := s.fromBeforeChecking(ctx, t, sessions); err != nil || fromBefore {
		return err
	}
	stuck := false
	if live := liveOnly(sessions); len(live) > 0 {
		if stuck, err = s.sup.Stuck(ctx, t.ID, role); err != nil {
			return err
		}
		if !stuck {
			return s.checkStarting(ctx, t, role, live)
		}
		for _, sess := range live {
			if err := s.Stop(ctx, sess.ID, "its messages went unconfirmed"); err != nil {
				return err
			}
		}
		dead = live[len(live)-1]
	}
	// A reviewer that died is not replaced: the workflow sends the work to
	// Ben when the agent review loses its reviewer.
	if role == store.SessionRoleReview {
		return nil
	}

	agent, err := s.roleAgent(ctx, t.ID, role, dead)
	if err != nil {
		return err
	}
	if agent.FailCount >= s.supCfg.MaxFailures {
		return nil
	}
	if gaveUp, err := s.countDeath(ctx, dead, stuck); err != nil || gaveUp {
		return err
	}

	spec := Start{TaskID: t.ID, Role: role, Harness: agent.Harness, Model: agent.Model, Dir: t.Worktree}
	if spec.ResumeID, err = s.resumeTarget(ctx, dead, agent.Harness); err != nil {
		return err
	}
	interrupted := dead.TurnState == store.TurnRunning
	if err := s.waitStagger(ctx); err != nil {
		return err
	}
	// The task may have moved on while the replacement waited its turn.
	if cur, err := s.store.GetTask(ctx, t.ID); err != nil {
		return err
	} else if want, err := s.wanted(ctx, *cur, role); err != nil || !want {
		return err
	}
	if err := s.sup.Replacing(ctx, t.ID, role, spec.ResumeID == "", interrupted); err != nil {
		return err
	}
	sess, err := s.Start(ctx, spec)
	s.noteReplacement()
	if err != nil {
		return s.startFailed(ctx, spec, sessions, err)
	}
	slog.Info("replaced a dead session", "task", t.ID, "role", role, "dead", dead.ID, "session", sess.ID,
		"resume", spec.ResumeID, "interrupted", interrupted)
	return nil
}

// checkStarting looks at the screen of each live session that has not yet
// taken a turn. One waiting at a dialog, such as Claude Code's folder trust
// dialog, cannot go on by itself, so it is stopped; so is one that has not
// started noStartTimeout after its launch. For the coder, Ben first gets an
// error request that says so, and Retry starts it again.
func (s *Service) checkStarting(ctx context.Context, t store.Task, role store.SessionRole, live []store.Session) error {
	for _, sess := range live {
		if sess.Turn > 0 || sess.TurnState != store.TurnIdle || sess.TmuxName == "" {
			continue
		}
		screen, err := s.runner.Screen(ctx, Ref{ID: sess.ID, TmuxName: sess.TmuxName})
		if err != nil {
			slog.Warn("read a session's screen", "session", sess.ID, "err", err)
			continue
		}
		if dialog := harness.DialogOnScreen(screen); dialog != "" {
			what := fmt.Sprintf("The %s's session %s (%s) opened on %s for %s and is waiting there.", roleName(role), sess.ID, sess.Harness, dialog, t.Worktree)
			tried := "Before each launch hopper marks a worktree of a repo in its config, and that repo's main checkout, trusted; other folders it leaves for Claude Code to ask about. hopper stopped the session; Retry starts it again."
			if err := s.stopBlocked(ctx, t, role, sess, what, tried, "it was waiting at "+dialog); err != nil {
				return err
			}
			continue
		}
		if s.started(sess, screen) || s.now().Sub(s.startWindowFrom(sess)) < noStartTimeout {
			continue
		}
		what := fmt.Sprintf("The %s's session %s (%s) did not start within %s of its launch in %s.", roleName(role), sess.ID, sess.Harness, noStartTimeout, t.Worktree)
		tried := "hopper waited for the session's SessionStart hook, or for Codex, which runs that hook only with its first turn, for its input box on screen. hopper stopped the session; Retry starts it again."
		if err := s.stopBlocked(ctx, t, role, sess, what, tried, "it did not start within "+noStartTimeout.String()); err != nil {
			return err
		}
	}
	return nil
}

// started reports whether the session's harness reported its start, or, for
// a harness that reports it only with the first turn, whether its screen has
// shown it waiting for input.
func (s *Service) started(sess store.Session, screen string) bool {
	if sess.NativeID != "" {
		return true
	}
	s.supMu.Lock()
	defer s.supMu.Unlock()
	if s.ready[sess.ID] {
		return true
	}
	kind, err := harness.Lookup(sess.Harness)
	if err != nil || !kind.StartsOnFirstTurn() || !kind.ReadyOnScreen(screen) {
		return false
	}
	s.ready[sess.ID] = true
	return true
}

func (s *Service) startWindowFrom(sess store.Session) time.Time {
	s.supMu.Lock()
	defer s.supMu.Unlock()
	if sess.CreatedAt.Before(s.since) {
		return s.since
	}
	return sess.CreatedAt
}

// stopBlocked stops a session that cannot go on by itself. A reviewer is
// never replaced; once it stops, the workflow sends the work to Ben. The
// coder raises Ben's error request first.
func (s *Service) stopBlocked(ctx context.Context, t store.Task, role store.SessionRole, sess store.Session, what, tried, reason string) error {
	if role == store.SessionRoleMain {
		if _, err := s.roleAgent(ctx, t.ID, role, sess); err != nil {
			return err
		}
		if _, err := s.sup.SessionBlocked(ctx, t.ID, role, what, tried); err != nil {
			return err
		}
	}
	s.supMu.Lock()
	s.counted[sess.ID] = true
	s.supMu.Unlock()
	if err := s.Stop(ctx, sess.ID, reason); err != nil {
		return err
	}
	slog.Warn("stopped a session that could not go on", "task", t.ID, "role", role, "session", sess.ID, "reason", reason)
	return nil
}

// resumeTarget is the conversation a replacement for dead resumes: dead's
// own, or, when dead was a resume that never launched, the one it meant to
// resume. The other harness cannot read it, so a switched role starts fresh.
func (s *Service) resumeTarget(ctx context.Context, dead store.Session, harnessName string) (string, error) {
	for dead.NativeID == "" && dead.ResumedFrom != "" {
		from, err := s.store.GetSession(ctx, dead.ResumedFrom)
		if err != nil {
			return "", err
		}
		dead = *from
	}
	if dead.Harness != harnessName {
		return "", nil
	}
	return dead.NativeID, nil
}

// adoptOrphans settles the replacements a stopped daemon left between their
// session row and their launch: a tmux session that is running is adopted,
// and the rest are ended so the supervisor replaces them. Only rows from
// before this daemon started are touched; a newer one may be mid-launch.
func (s *Service) adoptOrphans(ctx context.Context, before time.Time) error {
	live, err := s.store.ListSessions(ctx, store.SessionFilter{})
	if err != nil {
		return err
	}
	var errs []error
	for _, sess := range live {
		if sess.TmuxName != "" || !sess.CreatedAt.Before(before) {
			continue
		}
		sessions, err := s.roleSessions(ctx, sess.TaskID, sess.Role)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		// A start that never launched, a ticket's first or one after it was
		// sent back, is the start loop's to recover.
		launched, err := s.launchedSinceInLine(ctx, sess.TaskID, sessions)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !launched {
			continue
		}
		if _, err := s.Adopt(ctx, sess.ID); err != nil {
			errs = append(errs, fmt.Errorf("adopt %s: %w", sess.ID, err))
		}
	}
	return errors.Join(errs...)
}

// countDeath counts the session's death as a failure once, when it died
// within a minute of its start or could not take its messages.
func (s *Service) countDeath(ctx context.Context, dead store.Session, stuck bool) (bool, error) {
	s.supMu.Lock()
	counted := s.counted[dead.ID]
	s.counted[dead.ID] = true
	s.supMu.Unlock()
	lived := dead.EndedAt.Sub(dead.CreatedAt)
	if counted || (!stuck && lived >= quickDeath) {
		return false, nil
	}
	what := fmt.Sprintf("The %s's session %s (%s) ended %s after it started.", roleName(dead.Role), dead.ID, dead.Harness, lived.Round(time.Second))
	if stuck {
		what = fmt.Sprintf("The %s's session %s (%s) stopped confirming the messages pasted into it.", roleName(dead.Role), dead.ID, dead.Harness)
	}
	return s.sup.SessionFailed(ctx, dead.TaskID, dead.Role, what, s.tried(dead))
}

// startFailed counts a start that failed. A session the start recorded
// before it failed is not counted again as a death.
func (s *Service) startFailed(ctx context.Context, spec Start, before []store.Session, cause error) error {
	after, err := s.roleSessions(ctx, spec.TaskID, spec.Role)
	if err != nil {
		return errors.Join(cause, err)
	}
	s.supMu.Lock()
	for _, sess := range after {
		if !slices.ContainsFunc(before, func(b store.Session) bool { return b.ID == sess.ID }) {
			s.counted[sess.ID] = true
		}
	}
	s.supMu.Unlock()
	what := fmt.Sprintf("The %s's session did not start: %v", roleName(spec.Role), cause)
	tried := fmt.Sprintf("hopper started %s again", spec.Harness)
	if spec.ResumeID != "" {
		tried += ", resuming conversation " + spec.ResumeID
	}
	if _, err := s.sup.SessionFailed(ctx, spec.TaskID, spec.Role, what, tried+"."); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

func (s *Service) tried(dead store.Session) string {
	if dead.NativeID == "" {
		return fmt.Sprintf("hopper started %s sessions for it from the brief; each failed within a minute.", dead.Harness)
	}
	return fmt.Sprintf("hopper restarted %s, resuming conversation %s; each session failed within a minute.", dead.Harness, dead.NativeID)
}

// roleAgent is who holds the role. A task with no row, such as one made in
// a directory, keeps the harness and model its dead session ran.
func (s *Service) roleAgent(ctx context.Context, taskID string, role store.SessionRole, dead store.Session) (*store.Agent, error) {
	agent, err := s.store.GetAgent(ctx, taskID, role)
	if !errors.Is(err, store.ErrNotFound) {
		return agent, err
	}
	rows, err := s.store.SetAgentsIfAbsent(ctx, []store.Agent{{TaskID: taskID, Role: role, Harness: dead.Harness, Model: dead.Model}})
	if err != nil {
		return nil, err
	}
	return &rows[0], nil
}

// Replace stops the role's live sessions on the task and starts a fresh one
// on the role's harness and model, which reads the brief first. A role that
// needs no session and had none running is left stopped; Replace then
// returns nil.
func (s *Service) Replace(ctx context.Context, taskID string, role store.SessionRole, reason string) (*store.Session, error) {
	release, err := s.claimRole(ctx, roleKey{taskID, role})
	if err != nil {
		return nil, err
	}
	defer release()
	s.setClosing(taskID, false)

	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	sessions, err := s.roleSessions(ctx, taskID, role)
	if err != nil {
		return nil, err
	}
	live := liveOnly(sessions)
	for _, sess := range live {
		if err := s.Stop(ctx, sess.ID, reason); err != nil {
			return nil, err
		}
	}
	want, err := s.wanted(ctx, *t, role)
	if err != nil {
		return nil, err
	}
	if t.Worktree == "" || (!want && len(live) == 0) {
		return nil, nil
	}
	agent, err := s.store.GetAgent(ctx, taskID, role)
	if err != nil {
		return nil, err
	}
	if s.sup != nil {
		if err := s.sup.Replacing(ctx, taskID, role, true, false); err != nil {
			return nil, err
		}
	}
	sess, err := s.Start(ctx, Start{TaskID: taskID, Role: role, Harness: agent.Harness, Model: agent.Model, Dir: t.Worktree})
	if err != nil {
		return nil, err
	}
	slog.Info("replaced a session", "task", taskID, "role", role, "session", sess.ID, "harness", agent.Harness, "reason", reason)
	return sess, nil
}

func (s *Service) roleSessions(ctx context.Context, taskID string, role store.SessionRole) ([]store.Session, error) {
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: taskID, IncludeEnded: true})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(sessions, func(sess store.Session) bool { return sess.Role != role }), nil
}

// launchedSinceInLine reports whether one of sessions launched in tmux since
// the task was last in line. A ticket sent back keeps its old coders'
// sessions, but its role is the start loop's until the start launches one:
// replacing an old one would race that start (workflow's launchedThisStart
// is its side of this rule).
func (s *Service) launchedSinceInLine(ctx context.Context, taskID string, sessions []store.Session) (bool, error) {
	inLine, err := s.store.LastInStage(ctx, taskID, store.StageQueued)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(sessions, func(sess store.Session) bool {
		return sess.TmuxName != "" && !sess.CreatedAt.Before(inLine)
	}), nil
}

func liveOnly(sessions []store.Session) []store.Session {
	return slices.DeleteFunc(slices.Clone(sessions), func(sess store.Session) bool { return sess.Ended() })
}

// waitStagger spaces replacements start_stagger apart, so a daemon that
// finds many dead sessions after a reboot does not start them all at once.
func (s *Service) waitStagger(ctx context.Context) error {
	s.supMu.Lock()
	last := s.lastReplacement
	s.supMu.Unlock()
	if last.IsZero() {
		return nil
	}
	wait := last.Add(s.supCfg.StartStagger).Sub(s.now())
	if wait <= 0 {
		return nil
	}
	return s.sleep(ctx, wait)
}

func (s *Service) noteReplacement() {
	s.supMu.Lock()
	defer s.supMu.Unlock()
	s.lastReplacement = s.now()
}

func (s *Service) setClosing(taskID string, closing bool) {
	s.supMu.Lock()
	defer s.supMu.Unlock()
	if s.closing == nil {
		s.closing = map[string]bool{}
	}
	if closing {
		s.closing[taskID] = true
	} else {
		delete(s.closing, taskID)
	}
}

func (s *Service) isClosing(taskID string) bool {
	s.supMu.Lock()
	defer s.supMu.Unlock()
	return s.closing[taskID]
}

func (s *Service) roleToken(key roleKey) chan struct{} {
	s.supMu.Lock()
	defer s.supMu.Unlock()
	if s.roles == nil {
		s.roles = map[roleKey]chan struct{}{}
	}
	token, ok := s.roles[key]
	if !ok {
		token = make(chan struct{}, 1)
		s.roles[key] = token
	}
	return token
}

func (s *Service) tryClaimRole(key roleKey) (func(), bool) {
	token := s.roleToken(key)
	select {
	case token <- struct{}{}:
		return func() { <-token }, true
	default:
		return nil, false
	}
}

func (s *Service) claimRole(ctx context.Context, key roleKey) (func(), error) {
	token := s.roleToken(key)
	select {
	case token <- struct{}{}:
		return func() { <-token }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func roleName(role store.SessionRole) string {
	if role == store.SessionRoleReview {
		return "reviewer"
	}
	return "coder"
}

// fromBeforeChecking reports whether a checking task with no live coder has
// had no checker launched in tmux since it was reopened to run a later
// check. The start loop starts that first checker (and one after a close
// removed the worktree, which wanted already leaves), so the supervisor
// neither brings back the coder the close stopped nor races the start
// loop's launch; once a checker has launched, it replaces it like any coder.
// workflow's checkerOwned is the start loop's side of this rule.
func (s *Service) fromBeforeChecking(ctx context.Context, t store.Task, sessions []store.Session) (bool, error) {
	if t.Stage != store.StageChecking || len(liveOnly(sessions)) > 0 {
		return false, nil
	}
	since, err := s.store.StageSince(ctx, t.ID, store.StageChecking)
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(sessions, func(sess store.Session) bool {
		return sess.TmuxName != "" && !sess.CreatedAt.Before(since)
	}), nil
}
