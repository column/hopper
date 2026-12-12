package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/column/hopper/internal/checks"
	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
	"github.com/column/hopper/internal/worktree"
)

const (
	// maxStartAttempts failures in a row stop the retries and ask Ben.
	maxStartAttempts = 3
	startPoll        = 10 * time.Second
	// startBackoff times the attempts so far is the wait before the next.
	startBackoff = 30 * time.Second

	optionRetry = 1
	optionLeave = 2
)

var ticketPattern = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[0-9]+$`)

// errNotQueued means the task left the queue while it was being started.
var errNotQueued = errors.New("the task is no longer queued")

// errMoved means the task's repo or branch changed after its worktree was
// prepared; the next look at the queue prepares the right one.
// errWaits is a start that waits for its next chance: the task was paused,
// or its plan is filing and may revise its ticket.
var errWaits = errors.New("the task waits to start")

var errMoved = errors.New("the task's repo or branch changed while it was being started")

// stuck is a start error that trying again does not fix, such as a repo the
// config does not have. It raises the question on the first failure.
type stuck struct{ error }

func (e stuck) Unwrap() error { return e.error }

// NewTask is a task for the daemon to start in a worktree of a configured
// repo. Repo defaults to the config's default_repo; Branch to one made from
// the ticket and title, or without a ticket the title and task ID.
type NewTask struct {
	Title  string
	Ticket string
	Repo   string
	Branch string
}

// CreateTask queues a task. The start loop makes its worktree and session.
// A ticket's later, or start_after timer, ends: the task has taken it.
func (s *Service) CreateTask(ctx context.Context, n NewTask) (*store.Task, error) {
	if n.Ticket != "" && !ticketPattern.MatchString(n.Ticket) {
		return nil, validate.Errorf("ticket %q is not a ticket ID like ENG-123", n.Ticket)
	}
	repo, err := s.pickedRepo(n.Repo)
	if err != nil {
		return nil, err
	}
	n.Repo = repo.Name
	if n.Branch != "" {
		if err := git.ValidBranch(ctx, n.Branch); err != nil {
			return nil, validate.Errorf("branch %q is not a valid branch name", n.Branch)
		}
	}
	t, err := s.store.CreateTask(ctx, store.Task{
		Kind:   store.TaskKindTask,
		Stage:  store.StageQueued,
		Title:  n.Title,
		Ticket: n.Ticket,
		Repo:   n.Repo,
		Branch: n.Branch,
	})
	if taken := new(store.TicketTakenError); errors.As(err, &taken) {
		return nil, validate.Errorf("%s", taken)
	}
	if err != nil {
		return nil, err
	}
	if t.Ticket != "" {
		if err := s.TicketTaken(ctx, t.Ticket, t.ID); err != nil {
			return t, err
		}
	}
	s.WakeStarts()
	return t, nil
}

// RunStarts first puts back in line any task a stopped daemon left between
// coding and its session, then starts queued tasks while the cap allows,
// when woken and on a timer.
func (s *Service) RunStarts(ctx context.Context) error {
	if err := s.RecoverStarts(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("recover interrupted starts", "err", err)
	}
	ticker := time.NewTicker(s.startEvery)
	defer ticker.Stop()
	for {
		if err := s.PollStarts(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("start queued tasks", "err", err)
		}
		if err := s.PollReviewers(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("start reviewers", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.startWake:
		case <-ticker.C:
		}
	}
}

// WakeStarts makes RunStarts look at the queue now.
func (s *Service) WakeStarts() {
	select {
	case s.startWake <- struct{}{}:
	default:
	}
}

// PollStarts starts queued tasks in the order they were made until the tasks
// in coding or review fill the cap. A task that fails to start is left in
// line and tried again later.
func (s *Service) PollStarts(ctx context.Context) error {
	q, err := s.startQueue(ctx)
	if err != nil {
		return err
	}
	active := q.active
	var errs []error
	for _, t := range q.checking {
		if _, err := s.maybeStartWith(ctx, t, s.startChecking); err != nil {
			errs = append(errs, err)
		}
	}
	for _, t := range q.line {
		if active >= s.config().Concurrency {
			break
		}
		started, err := s.maybeStart(ctx, t)
		if err != nil {
			errs = append(errs, err)
		}
		if started {
			active++
		}
	}
	return errors.Join(errs...)
}

// errInterrupted is the start error of a task whose start the daemon
// stopped in the middle of.
var errInterrupted = errors.New("the daemon stopped before the session started")

// RecoverStarts finishes what a daemon stopped mid-start left behind: a task
// the start loop moved to coding whose session was never recorded as
// launched. A tmux session that did launch for it is adopted, so a second
// agent never starts in the same worktree. Otherwise the task goes back in
// line, which is not counted as a failed attempt. Run it before the first
// PollStarts.
func (s *Service) RecoverStarts(ctx context.Context) error {
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return err
	}
	var errs []error
	for _, t := range tasks {
		if t.Kind != store.TaskKindTask || t.Stage != store.StageCoding || t.Repo == "" || t.Worktree == "" {
			continue
		}
		if err := s.recoverStart(ctx, t); err != nil {
			errs = append(errs, fmt.Errorf("recover the start of %s: %w", t.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) recoverStart(ctx context.Context, t store.Task) error {
	launched, err := s.launchedThisStart(ctx, t.ID)
	if err != nil {
		return err
	}
	if launched {
		return nil
	}
	_, err = s.store.UpdateTask(ctx, t.ID, func(t *store.Task) error {
		if t.Stage == store.StageCoding {
			t.Stage = store.StageQueued
			t.StartError = errInterrupted.Error()
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("put it back in line: %w", err)
	}
	slog.Info("put a task whose start was interrupted back in line", "task", t.ID, "ticket", t.Ticket)
	return nil
}

// sessionLaunched reports whether one of the task's sessions launched in
// tmux, adopting one whose launch was never recorded.
func (s *Service) sessionLaunched(ctx context.Context, taskID string) (bool, error) {
	return s.launchedAmong(ctx, taskID, func(store.Session) bool { return true })
}

// launchedSince is sessionLaunched for the task's sessions not in before:
// those of one start, not of a coder that ran before it.
func (s *Service) launchedSince(ctx context.Context, taskID string, before map[string]bool) (bool, error) {
	return s.launchedAmong(ctx, taskID, func(sess store.Session) bool { return !before[sess.ID] })
}

// launchedThisStart is sessionLaunched for the sessions created since the
// task was last in line, since every start takes it from there: a ticket
// sent back or reopened keeps its old coders' sessions, and they are not this
// start's. The cut is not the move to coding, since a promoted chat or a task
// moved back from review comes to coding with a coder it already had.
func (s *Service) launchedThisStart(ctx context.Context, taskID string) (bool, error) {
	since, err := s.store.LastInStage(ctx, taskID, store.StageQueued)
	if err != nil {
		return false, err
	}
	return s.launchedAmong(ctx, taskID, func(sess store.Session) bool { return !sess.CreatedAt.Before(since) })
}

// launchedAmong is sessionLaunched for the task's sessions that counts keeps.
func (s *Service) launchedAmong(ctx context.Context, taskID string, counts func(store.Session) bool) (bool, error) {
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: taskID, IncludeEnded: true})
	if err != nil {
		return false, fmt.Errorf("list the task's sessions: %w", err)
	}
	sessions = slices.DeleteFunc(sessions, func(sess store.Session) bool { return !counts(sess) })
	if slices.ContainsFunc(sessions, func(sess store.Session) bool { return sess.TmuxName != "" }) {
		return true, nil
	}
	return s.adoptUnrecorded(ctx, sessions)
}

// sessionIDs are the IDs of the task's sessions, ended ones too.
func (s *Service) sessionIDs(ctx context.Context, taskID string) (map[string]bool, error) {
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: taskID, IncludeEnded: true})
	if err != nil {
		return nil, fmt.Errorf("list the task's sessions: %w", err)
	}
	ids := make(map[string]bool, len(sessions))
	for _, sess := range sessions {
		ids[sess.ID] = true
	}
	return ids, nil
}

// adoptUnrecorded adopts the first live session among sessions whose tmux
// launch was never recorded, and reports whether it found one running.
func (s *Service) adoptUnrecorded(ctx context.Context, sessions []store.Session) (bool, error) {
	for _, sess := range sessions {
		if sess.Ended() || sess.TmuxName != "" || s.adoptSession == nil {
			continue
		}
		adopted, err := s.adoptSession(ctx, sess.ID)
		if err != nil {
			return false, fmt.Errorf("adopt session %s: %w", sess.ID, err)
		}
		if adopted {
			slog.Info("adopted a session whose launch was not recorded", "task", sess.TaskID, "session", sess.ID, "role", sess.Role)
			return true, nil
		}
	}
	return false, nil
}

// startQueue is one look at the line: how many tasks are in coding or
// review, and the queued tasks that may start, oldest first. A queued task
// with a wait, a wait timer or an open request, or that the daemon gave up on, is not in
// line. It reads the store three times, however many tasks there are.
type startQueue struct {
	active int
	line   []store.Task
	place  map[string]int
	cap    int
	// checking are the tickets reopened to run a later check that have a
	// check running and no coder: they start outside the cap, since checks
	// are short and rare.
	checking []store.Task
}

func (s *Service) startQueue(ctx context.Context) (startQueue, error) {
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return startQueue{}, err
	}
	waits, err := s.store.ListWaits(ctx, store.WaitFilter{})
	if err != nil {
		return startQueue{}, err
	}
	open, err := s.store.ListRequests(ctx, store.RequestFilter{})
	if err != nil {
		return startQueue{}, err
	}
	timers, err := s.pendingWaits(ctx, "")
	if err != nil {
		return startQueue{}, err
	}
	held := map[string]bool{}
	for _, w := range waits {
		held[w.TaskID] = true
	}
	for owner := range timers {
		held[owner] = true
	}
	for _, r := range open {
		if holdsTask(r) {
			held[r.TaskID] = true
		}
	}
	checkers, err := s.checkersWanted(ctx)
	if err != nil {
		return startQueue{}, err
	}
	q := startQueue{place: map[string]int{}, cap: s.config().Concurrency}
	for _, t := range tasks {
		if t.Kind != store.TaskKindTask {
			continue
		}
		switch t.Stage {
		case store.StageCoding, store.StageReview:
			q.active++
		case store.StageQueued:
			if !held[t.ID] && !gaveUp(t) && !t.Paused() {
				q.place[t.ID] = len(q.line)
				q.line = append(q.line, t)
			}
		case store.StageChecking:
			if !checkers[t.ID] || gaveUp(t) || t.Paused() {
				continue
			}
			owned, err := s.checkerOwned(ctx, t)
			if err != nil {
				return startQueue{}, err
			}
			if owned {
				q.checking = append(q.checking, t)
			}
		}
	}
	return q, nil
}

// checkersWanted are the tasks with a check running: those of them in
// checking with no coder get a checker from the start loop.
func (s *Service) checkersWanted(ctx context.Context) (map[string]bool, error) {
	running, err := s.store.ListChecks(ctx, store.CheckFilter{States: []checks.State{checks.Running}})
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, c := range running {
		wanted[c.TaskID] = true
	}
	return wanted, nil
}

// checkerOwned reports whether checking task t is the start loop's to give
// a checker: it has no live coder, and no worktree or no checker launched
// in tmux since it was reopened. Once a checker has launched in its
// worktree, the supervisor replaces it when it dies, as it does any coder
// (session's fromBeforeChecking is its side of this rule).
func (s *Service) checkerOwned(ctx context.Context, t store.Task) (bool, error) {
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: t.ID, IncludeEnded: true})
	if err != nil {
		return false, err
	}
	sessions = slices.DeleteFunc(sessions, func(sess store.Session) bool { return sess.Role != store.SessionRoleMain })
	if slices.ContainsFunc(sessions, func(sess store.Session) bool { return !sess.Ended() }) {
		return false, nil
	}
	if t.Worktree == "" {
		return true, nil
	}
	since, err := s.store.StageSince(ctx, t.ID, store.StageChecking)
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(sessions, func(sess store.Session) bool {
		return sess.TmuxName != "" && !sess.CreatedAt.Before(since)
	}), nil
}

// overCap reports whether a queued task is past the cap: the tasks in coding
// or review, with those ahead of it in line, fill it.
func (q startQueue) overCap(taskID string) bool {
	i, ok := q.place[taskID]
	return ok && q.active+i >= q.cap
}

func gaveUp(t store.Task) bool {
	return t.StartAttempts >= maxStartAttempts
}

// maybeStart makes the task's worktree, moves it to coding and starts its
// session. It reports whether the task started. A task that failed recently
// waits out its backoff first.
func (s *Service) maybeStart(ctx context.Context, t store.Task) (bool, error) {
	return s.maybeStartWith(ctx, t, s.start)
}

// maybeStartWith is maybeStart through start, the queued start or the
// checking one.
func (s *Service) maybeStartWith(ctx context.Context, t store.Task, start func(context.Context, store.Task) error) (bool, error) {
	if !s.startDue(t) {
		return false, nil
	}
	err := start(ctx, t)
	if errors.Is(err, errNotQueued) || errors.Is(err, store.ErrHeld) || errors.Is(err, errMoved) || errors.Is(err, errWaits) {
		return false, nil
	}
	if err != nil {
		return false, s.startFailed(ctx, t, err)
	}
	s.forgetStart(t.ID)
	slog.Info("task started", "task", t.ID, "ticket", t.Ticket, "repo", t.Repo)
	return true, nil
}

func (s *Service) start(ctx context.Context, t store.Task) error {
	if s.startSession == nil {
		return errors.New("this daemon cannot start sessions")
	}
	repo, w, err := s.worktreeFor(t)
	if err != nil {
		return err
	}
	if err := worktree.Create(ctx, w); err != nil {
		return err
	}
	if err := worktree.Prepare(ctx, w, repo.Vendor); err != nil {
		return err
	}
	if _, err := s.store.SetAgentsIfAbsent(ctx, agentsFor(t.ID, s.config().Agents)); err != nil {
		return fmt.Errorf("record the task's coder and reviewer: %w", err)
	}
	pl, err := s.planOf(ctx, t)
	if err != nil {
		return err
	}
	_, err = s.store.ClaimTask(ctx, t.ID, holdsTask, func(cur *store.Task) error {
		if cur.Stage != store.StageQueued {
			return errNotQueued
		}
		if cur.Paused() || pl != nil && s.isFiling(pl.ID) {
			return errWaits
		}
		if cur.Repo != t.Repo || cur.Branch != t.Branch {
			return errMoved
		}
		cur.Repo, cur.Worktree, cur.Branch = repo.Name, w.Dir, w.Branch
		cur.Stage = store.StageCoding
		return nil
	})
	if errors.Is(err, errNotQueued) {
		s.dropClosedStartWorktree(ctx, t.ID, w)
	}
	if err != nil {
		return err
	}
	if err := s.queueKickoff(ctx, t); err != nil {
		return err
	}
	// A ticket sent back after a later check failed has its old coders'
	// sessions: only this start's count as launched.
	before, err := s.sessionIDs(ctx, t.ID)
	if err != nil {
		return err
	}
	if _, err := s.startSession(ctx, t.ID); err != nil {
		// tmux may have launched the agent before the error; starting again
		// would put a second agent in the worktree.
		launched, lerr := s.launchedSince(ctx, t.ID, before)
		if lerr != nil {
			return errors.Join(fmt.Errorf("start the session: %w", err), lerr)
		}
		if !launched {
			return fmt.Errorf("start the session: %w", err)
		}
		slog.Warn("the session launched though its start failed", "task", t.ID, "err", err)
	}
	// The failures are cleared only once the session runs, so a failed
	// session start still counts. The task has started whether or not this
	// write lands; reporting it as a failure would put a running task back in
	// line.
	_, err = s.store.UpdateTask(ctx, t.ID, func(t *store.Task) error {
		t.StartError, t.StartAttempts = "", 0
		return nil
	})
	if err != nil {
		slog.Warn("clear the start errors of a started task", "task", t.ID, "err", err)
	}
	s.ticketStarted(ctx, t)
	return nil
}

// errNotChecking means the task left checking while its checker was being
// started.
var errNotChecking = errors.New("the task is no longer checking")

// startChecking gives a closed ticket reopened to run a later check a coder:
// in a scratch worktree, detached at origin's head where the ticket's work
// has landed, with no kickoff, since the check's message is its first, and
// no move in Linear, since the ticket stays done unless the check fails.
func (s *Service) startChecking(ctx context.Context, t store.Task) error {
	if s.startSession == nil {
		return errors.New("this daemon cannot start sessions")
	}
	repo, w, err := s.worktreeFor(t)
	if err != nil {
		return err
	}
	w.Branch = ""
	if err := worktree.CreateDetached(ctx, w); err != nil {
		return err
	}
	if err := worktree.Prepare(ctx, w, repo.Vendor); err != nil {
		return err
	}
	if _, err := s.store.SetAgentsIfAbsent(ctx, agentsFor(t.ID, s.config().Agents)); err != nil {
		return fmt.Errorf("record the task's coder and reviewer: %w", err)
	}
	_, err = s.store.ClaimTask(ctx, t.ID, holdsChecker, func(cur *store.Task) error {
		if cur.Stage != store.StageChecking {
			return errNotChecking
		}
		if cur.Paused() {
			return errWaits
		}
		cur.Repo, cur.Worktree = repo.Name, w.Dir
		return nil
	})
	if errors.Is(err, errNotChecking) {
		// Left checking meanwhile: closed again, which removed no worktree
		// it did not know of, or sent back, whose start makes its own.
		if rerr := worktree.Remove(ctx, w); rerr != nil {
			slog.Warn("remove the scratch worktree of a task that left checking", "task", t.ID, "dir", w.Dir, "err", rerr)
		}
		return errNotQueued
	}
	if err != nil {
		return err
	}
	before, err := s.sessionIDs(ctx, t.ID)
	if err != nil {
		return err
	}
	if _, err := s.startSession(ctx, t.ID); errors.Is(err, store.ErrSessionLive) {
		// The supervisor replaced a checker meanwhile.
		return errNotQueued
	} else if err != nil {
		launched, lerr := s.launchedSince(ctx, t.ID, before)
		if lerr != nil {
			return errors.Join(fmt.Errorf("start the checker: %w", err), lerr)
		}
		if !launched {
			return fmt.Errorf("start the checker: %w", err)
		}
		slog.Warn("the checker launched though its start failed", "task", t.ID, "err", err)
	}
	if _, err := s.store.UpdateTask(ctx, t.ID, func(t *store.Task) error {
		t.StartError, t.StartAttempts = "", 0
		return nil
	}); err != nil {
		slog.Warn("clear the start errors of a started checker", "task", t.ID, "err", err)
	}
	slog.Info("started a checker for a later check", "task", t.ID, "ticket", t.Ticket, "dir", w.Dir)
	return nil
}

// holdsChecker is what keeps a checking task's coder from starting: what
// holds a queued one, but not the card of a check that failed, which is
// Ben's whatever the other checks do.
func holdsChecker(r store.Request) bool {
	if !holdsTask(r) {
		return false
	}
	q, err := questionOf(r)
	return err != nil || !strings.HasPrefix(q.Key, checkCardKey)
}

// dropClosedStartWorktree removes the worktree a start made for a task that
// was closed while it was being made: the close saw no worktree to remove.
// One holding work is left, and logged.
func (s *Service) dropClosedStartWorktree(ctx context.Context, taskID string, w worktree.Worktree) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil || t.Stage != store.StageClosed {
		return
	}
	u, err := worktree.FindUnpushed(ctx, w, "")
	if err != nil || u.Any() {
		slog.Warn("a task closed while it started leaves its worktree", "task", taskID, "dir", w.Dir, "unpushed", u.String(w.Branch), "err", err)
		return
	}
	if err := worktree.Remove(ctx, w); err != nil {
		slog.Warn("remove the worktree of a task closed while it started", "task", taskID, "dir", w.Dir, "err", err)
		return
	}
	slog.Info("removed the worktree of a task closed while it started", "task", taskID, "dir", w.Dir)
}

// agentsFor is the task's coder and reviewer from the config. A reviewer
// with no harness set uses the harness the coder is not using.
func agentsFor(taskID string, a config.Agents) []store.Agent {
	reviewer := a.Reviewer
	if reviewer.Harness == "" {
		reviewer.Harness = config.HarnessCodex
		if a.Coder.Harness == config.HarnessCodex {
			reviewer.Harness = config.HarnessClaude
		}
	}
	return []store.Agent{
		{TaskID: taskID, Role: store.SessionRoleMain, Harness: a.Coder.Harness, Model: a.Coder.Model},
		{TaskID: taskID, Role: store.SessionRoleReview, Harness: reviewer.Harness, Model: reviewer.Model},
	}
}

func (s *Service) worktreeFor(t store.Task) (config.Repo, worktree.Worktree, error) {
	name := t.Repo
	if name == "" {
		name = s.config().DefaultRepo
	}
	if name == "" {
		return config.Repo{}, worktree.Worktree{}, stuck{errors.New("the task has no repo and the config has no default_repo")}
	}
	repo, ok := s.config().Repo(name)
	if !ok {
		return config.Repo{}, worktree.Worktree{}, stuck{fmt.Errorf("repo %q is not in the daemon's config (repos: %v)", name, s.config().RepoNames())}
	}
	dirName := t.Ticket
	if dirName == "" {
		dirName = t.ID
	}
	branch := t.Branch
	if branch == "" {
		branch = worktree.BranchName(t.Ticket, t.Title, t.ID)
	}
	return repo, worktree.Worktree{
		Repo:   repo.Path,
		Dir:    filepath.Join(s.config().WorktreesDir, repo.Name, dirName),
		Branch: branch,
	}, nil
}

// startFailed puts the task back in line with the error. The third failure in
// a row raises a question instead of trying again, in the same transaction as
// the failed state, so the question never shows while the task is still in
// coding and an answer always finds the task queued.
func (s *Service) startFailed(ctx context.Context, t store.Task, cause error) error {
	slog.Warn("task did not start", "task", t.ID, "ticket", t.Ticket, "attempt", t.StartAttempts+1, "err", cause)
	s.noteStart(t.ID)
	_, raised, err := s.store.UpdateTaskRaising(ctx, t.ID, func(t *store.Task) (*store.Request, error) {
		if t.Stage == store.StageCoding {
			t.Stage = store.StageQueued
		}
		t.StartError = cause.Error()
		t.StartAttempts++
		if errors.As(cause, new(stuck)) {
			t.StartAttempts = max(t.StartAttempts, maxStartAttempts)
		}
		if t.StartAttempts < maxStartAttempts {
			return nil, nil
		}
		return startFailedRequest(*t, cause)
	})
	if err != nil {
		return errors.Join(cause, fmt.Errorf("record the start error: %w", err))
	}
	if raised != nil {
		slog.Info("stopped trying to start a task; asked Ben", "task", t.ID, "request", raised.ID)
	}
	return nil
}

func startFailedRequest(t store.Task, cause error) (*store.Request, error) {
	q := request.Question{
		Text:    startFailedText(t, cause),
		Options: []string{"Retry", "Leave it"},
		Context: startFailedContext(cause),
		Action:  request.ActionStartFailed,
	}
	if err := q.Validate(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(&q)
	if err != nil {
		return nil, fmt.Errorf("encode question: %w", err)
	}
	return &store.Request{Type: store.RequestQuestion, Payload: payload, RaisedBy: store.RaisedByDaemon}, nil
}

func startFailedContext(cause error) string {
	if errors.As(cause, new(stuck)) {
		return "Trying again will not help until this is fixed. Retry tries again now; Leave it stops trying."
	}
	return fmt.Sprintf("hopper tried %d times. Retry tries again now; Leave it stops trying.", maxStartAttempts)
}

func startFailedText(t store.Task, cause error) string {
	name := t.Ticket
	if name == "" {
		name = t.ID
	}
	return request.QuestionWithin(fmt.Sprintf("Could not start %s: %s", name, cause))
}

func (s *Service) startDue(t store.Task) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	last, ok := s.lastStart[t.ID]
	if !ok {
		return true
	}
	return !s.now().Before(last.Add(time.Duration(t.StartAttempts) * startBackoff))
}

func (s *Service) noteStart(taskID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastStart[taskID] = s.now()
}

func (s *Service) forgetStart(taskID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.lastStart, taskID)
}

// act carries out the answer to a daemon question with an action.
func (s *Service) act(ctx context.Context, req store.Request, action request.Action, a request.Answer) error {
	switch action {
	case request.ActionStartFailed:
		return s.answerStartFailed(ctx, req.TaskID, a.Option)
	case request.ActionLoopCap:
		return s.answerLoopCap(ctx, req.TaskID, a.Option)
	case request.ActionReviewerSilent:
		return s.answerReviewerSilent(ctx, req.TaskID, a.Option)
	case request.ActionLinearComment:
		return s.answerLinearComment(ctx, req, a.Option)
	case request.ActionConflict:
		return s.answerConflict(ctx, req, a.Option)
	case request.ActionNoPR:
		return s.answerNoPR(ctx, req.TaskID, a.Option)
	case request.ActionPlanFiling:
		return s.answerPlanFiling(ctx, req.TaskID, a.Option)
	case request.ActionPlanPause:
		return s.answerPlanPause(ctx, req, a.Option)
	default:
		return fmt.Errorf("no handler for question action %q", action)
	}
}

// answerStartFailed puts the task back in line on Retry, once the answer is
// recorded and the request no longer holds it out, and keeps it out on Leave
// it. A task that has started since is left alone. A plan's start is retried
// or left the same way.
func (s *Service) answerStartFailed(ctx context.Context, taskID string, option int) error {
	_, err := s.store.UpdateTask(ctx, taskID, func(t *store.Task) error {
		if t.Stage != store.StageQueued && t.Stage != store.StageChecking && t.Kind != store.TaskKindPlan {
			return nil
		}
		switch option {
		case optionRetry:
			t.StartAttempts = 0
		case optionLeave:
			t.StartAttempts = max(t.StartAttempts, maxStartAttempts)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if option == optionRetry {
		s.forgetStart(taskID)
		s.WakePlans()
	}
	return nil
}

// queueKickoff queues the coder's first message, once per task: a start that
// failed and is tried again leaves the first one pending for the session
// that does start.
func (s *Service) queueKickoff(ctx context.Context, t store.Task) error {
	return s.queueFirst(ctx, t.ID, coderKickoff(s.ticketFor(ctx, t)))
}

// queueFirst queues body as the main session's first message, unless the
// task has had one.
func (s *Service) queueFirst(ctx context.Context, taskID, body string) error {
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		queued, err := tx.HasMessage(ctx, taskID, store.SessionRoleMain, store.MessageKickoff)
		if err != nil || queued {
			return err
		}
		return s.Queue(ctx, tx, store.Message{TaskID: taskID, Role: store.SessionRoleMain, Kind: store.MessageKickoff, Body: body})
	})
	if err != nil {
		return fmt.Errorf("queue the first message: %w", err)
	}
	return nil
}
