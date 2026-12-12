package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/column/hopper/internal/harness"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/skills"
)

var errAlreadyEnded = errors.New("session already ended")

// TurnGate decides what happens around the end of a turn. BeforeTurnEnd
// returns a reason to keep the turn going, or "" to let it end.
type TurnGate interface {
	AfterTurnStart(ctx context.Context, sessionID string) error
	BeforeTurnEnd(ctx context.Context, sessionID string) (string, error)
	AfterTurnEnd(ctx context.Context, sessionID string) error
}

// ReplyKeeper keeps what an agent said at the end of a turn. reply reads it,
// from the harness's transcript when the hook did not carry it.
type ReplyKeeper interface {
	KeepReply(ctx context.Context, sessionID string, reply func() (string, error)) error
}

type Service struct {
	store   *store.Store
	runner  Runner
	gate    TurnGate
	replies ReplyKeeper
	now     func() time.Time
	// claudeProjects is where Claude Code's transcripts may be read from.
	claudeProjects func() (string, error)
	supervision
}

// NewService takes a nil gate when turn ends need no checks.
func NewService(
	st *store.Store,
	runner Runner,
	gate TurnGate,
) *Service {
	s := &Service{store: st, runner: runner, gate: gate, now: time.Now, claudeProjects: harness.ClaudeProjectsDir}
	s.sleep = sleepCtx
	return s
}

// WithReplies hands the reply each turn ends with to k.
func (s *Service) WithReplies(k ReplyKeeper) *Service {
	s.replies = k
	return s
}

// Start describes a session to start. Every session starts through it,
// whatever its role, harness, model or resume point.
type Start struct {
	TaskID  string
	Role    store.SessionRole
	Harness string
	Model   string
	Dir     string
	// ResumeID is the harness's own conversation ID; empty starts a new one.
	ResumeID string
}

// StartForTask starts the task's main session in its worktree, on the
// coder's harness and model. A task with no coder row runs Claude.
func (s *Service) StartForTask(ctx context.Context, taskID string) (*store.Session, error) {
	// A closed ticket reopened to run a later check, or sent back from one,
	// has a coder again: the supervisor looks after it as before the close.
	s.setClosing(taskID, false)
	return s.startInWorktree(ctx, taskID, store.SessionRoleMain)
}

// StartReviewer starts the task's reviewer session in the coder's worktree,
// on the reviewer's harness and model. A task with no reviewer row runs
// Claude.
func (s *Service) StartReviewer(ctx context.Context, taskID string) (*store.Session, error) {
	return s.startInWorktree(ctx, taskID, store.SessionRoleReview)
}

func (s *Service) startInWorktree(
	ctx context.Context,
	taskID string,
	role store.SessionRole,
) (*store.Session, error) {
	// A switch or restart of the role holds the same claim, so it never ends
	// this session's row while its launch is still under way.
	release, err := s.claimRole(ctx, roleKey{taskID, role})
	if err != nil {
		return nil, err
	}
	defer release()
	task, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	// The supervisor may have replaced a checker while the start loop's
	// start of one waited for the claim.
	if task.Stage == store.StageChecking {
		sessions, err := s.roleSessions(ctx, taskID, role)
		if err != nil {
			return nil, err
		}
		if live := liveOnly(sessions); len(live) > 0 {
			return nil, fmt.Errorf("start the %s of %s: %s is running: %w", roleName(role), taskID, live[0].ID, store.ErrSessionLive)
		}
	}
	spec := Start{TaskID: task.ID, Role: role, Harness: harness.Claude, Dir: task.Worktree}
	agent, err := s.store.GetAgent(ctx, task.ID, role)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, err
	default:
		spec.Harness, spec.Model = agent.Harness, agent.Model
	}
	return s.Start(ctx, spec)
}

// Start launches a session. It never carries a first message: that is queued
// in the outbox and delivered once the session is idle.
func (s *Service) Start(ctx context.Context, spec Start) (*store.Session, error) {
	if spec.TaskID == "" {
		return nil, errors.New("start session: missing task ID")
	}
	if spec.Role == "" {
		spec.Role = store.SessionRoleMain
	}
	if spec.Harness == "" {
		spec.Harness = harness.Claude
	}
	if _, err := harness.Lookup(spec.Harness); err != nil {
		return nil, fmt.Errorf("start session: %w", err)
	}
	resumedFrom, err := s.resumedFrom(ctx, spec)
	if err != nil {
		return nil, err
	}
	ws, err := s.runner.CreateWorkspace(ctx, WorkspaceSpec{Dir: spec.Dir})
	if err != nil {
		return nil, err
	}
	sess, err := s.store.CreateSession(ctx, store.Session{
		TaskID:      spec.TaskID,
		Role:        spec.Role,
		Harness:     spec.Harness,
		Model:       spec.Model,
		ResumedFrom: resumedFrom,
	})
	if err != nil {
		return nil, err
	}

	ref, err := s.runner.StartSession(ctx, Spec{
		ID:       sess.ID,
		Dir:      ws.Dir,
		Harness:  spec.Harness,
		Model:    spec.Model,
		ResumeID: spec.ResumeID,
	})
	if err != nil {
		startErr := fmt.Errorf("start session %s: %w", sess.ID, err)
		if endErr := s.end(ctx, sess.ID, "launch failed"); endErr != nil {
			return nil, errors.Join(startErr, endErr)
		}
		return nil, startErr
	}
	return s.store.UpdateSession(ctx, sess.ID, store.EventSessionLaunched, func(sess *store.Session) error {
		sess.TmuxName = ref.TmuxName
		return nil
	})
}

// resumedFrom is the task's session whose conversation spec resumes, or ""
// when hopper never recorded that conversation.
func (s *Service) resumedFrom(ctx context.Context, spec Start) (string, error) {
	if spec.ResumeID == "" {
		return "", nil
	}
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: spec.TaskID, IncludeEnded: true})
	if err != nil {
		return "", err
	}
	for i := len(sessions) - 1; i >= 0; i-- {
		if sessions[i].NativeID == spec.ResumeID && sessions[i].Harness == spec.Harness {
			return sessions[i].ID, nil
		}
	}
	return "", nil
}

func (s *Service) Send(
	ctx context.Context,
	id, msg string,
) (int, error) {
	sess, err := s.store.GetSession(ctx, id)
	if err != nil {
		return 0, err
	}
	if sess.Ended() {
		return 0, fmt.Errorf("send to %s: %w", id, ErrEnded)
	}
	return s.runner.Send(ctx, Ref{ID: sess.ID, TmuxName: sess.TmuxName}, msg)
}

// Hook applies one harness hook report to the session and hands it to the
// runner. Reports for a session that has already ended are dropped. For a turn
// end the harness lets hopper refuse, it returns what the hook prints to keep
// the turn going, in the session's harness's own format.
func (s *Service) Hook(
	ctx context.Context,
	id, event string,
	payload json.RawMessage,
) (string, error) {
	sess, err := s.store.GetSession(ctx, id)
	if err != nil {
		return "", err
	}
	kind, err := harness.Lookup(sess.Harness)
	if err != nil {
		return "", fmt.Errorf("session %s: %w", id, err)
	}
	sig, err := kind.ParseHook(event, payload)
	if err != nil {
		return "", err
	}
	if sig.Kind == harness.SignalIgnored {
		return "", nil
	}
	said := sync.OnceValues(func() (string, error) { return s.reply(sig) })
	if block := s.maybeBlockTurnEnd(ctx, id, sig); block != "" {
		out, err := kind.StopBlock(block)
		if err != nil {
			return "", err
		}
		return string(out), nil
	}
	now := s.now()
	eventType, apply := transition(sig, now)
	_, err = s.store.UpdateSession(ctx, id, eventType, func(sess *store.Session) error {
		if sess.Ended() {
			return errAlreadyEnded
		}
		apply(sess)
		sess.LastEventAt = now
		return nil
	})
	if errors.Is(err, errAlreadyEnded) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if sig.Kind == harness.SignalPermissionRequested {
		slog.Warn("permission request in a bypass-permissions session", "session", id)
	}
	// Before the runner sees it: a send of hopper's that this turn confirms
	// returns once it does, and the gate tells its turn from Ben's by it.
	if sig.Kind == harness.SignalTurnStarted && s.gate != nil {
		if err := s.gate.AfterTurnStart(ctx, id); err != nil {
			slog.Warn("after a turn started", "session", id, "err", err)
		}
	}
	s.runner.Observe(Event{SessionID: id, Signal: sig})
	if sig.Kind == harness.SignalTurnEnded && s.replies != nil {
		if err := s.replies.KeepReply(ctx, id, said); err != nil {
			slog.Warn("keep the reply a turn ended with", "session", id, "err", err)
		}
	}
	if sig.Kind == harness.SignalTurnEnded && s.gate != nil {
		if err := s.gate.AfterTurnEnd(ctx, id); err != nil {
			return "", fmt.Errorf("after the turn of %s ended: %w", id, err)
		}
	}
	if sig.Kind == harness.SignalSessionStarted && kind.StartContext != nil {
		return startContext(kind)
	}
	return "", nil
}

// startContext puts the hopper skill in a starting session's context, and
// again after a resume or a compaction, which start it anew.
func startContext(kind harness.Kind) (string, error) {
	primer, err := skills.Primer()
	if err != nil {
		return "", err
	}
	out, err := kind.StartContext(primer)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// reply is what the turn said last: carried by the hook, or read from the
// transcript it names.
func (s *Service) reply(sig harness.Signal) (string, error) {
	if sig.Reply != "" || sig.Transcript == "" {
		return sig.Reply, nil
	}
	dir, err := s.claudeProjects()
	if err != nil {
		return "", err
	}
	return harness.ClaudeReply(dir, sig.Transcript)
}

// maybeBlockTurnEnd lets the turn end when the check fails: a turn the daemon
// never sees end would show as working forever.
func (s *Service) maybeBlockTurnEnd(
	ctx context.Context,
	id string,
	sig harness.Signal,
) string {
	if sig.Kind != harness.SignalTurnEnded || !sig.CanBlock || s.gate == nil {
		return ""
	}
	block, err := s.gate.BeforeTurnEnd(ctx, id)
	if err != nil {
		slog.Error("check before turn end", "session", id, "err", err)
		return ""
	}
	switch {
	case block == "":
	case sig.Continuation:
		slog.Info("let a continued turn end without blocking it again", "session", id)
		return ""
	default:
		slog.Info("kept a turn going", "session", id)
	}
	return block
}

func transition(sig harness.Signal, now time.Time) (store.EventType, func(*store.Session)) {
	switch sig.Kind {
	case harness.SignalSessionStarted:
		return store.EventSessionStarted, func(sess *store.Session) {
			sess.NativeID = sig.NativeID
		}
	case harness.SignalTurnStarted:
		return store.EventSessionTurnStarted, func(sess *store.Session) {
			sess.Turn++
			sess.TurnState = store.TurnRunning
		}
	case harness.SignalTurnEnded:
		return store.EventSessionTurnEnded, func(sess *store.Session) {
			sess.TurnState = store.TurnIdle
		}
	case harness.SignalSessionEnded:
		return store.EventSessionEnded, func(sess *store.Session) {
			sess.TurnState = store.TurnIdle
			sess.EndedAt = now
		}
	default:
		return store.EventSessionPermissionRequested, func(*store.Session) {}
	}
}

// Stop kills a session's tmux session and records that it ended. A session
// whose launch was never recorded is looked for under the name StartSession
// gives it. Stopping one that has ended does nothing.
func (s *Service) Stop(ctx context.Context, id, reason string) error {
	sess, err := s.store.GetSession(ctx, id)
	if err != nil {
		return err
	}
	if sess.Ended() {
		return nil
	}
	ref := Ref{ID: sess.ID, TmuxName: sess.TmuxName}
	if ref.TmuxName == "" {
		found, ok, err := s.runner.Find(ctx, sess.ID)
		if err != nil {
			return err
		}
		if ok {
			ref = found
		}
	}
	if ref.TmuxName != "" {
		if err := s.runner.Stop(ctx, ref); err != nil {
			return fmt.Errorf("stop session %s: %w", id, err)
		}
	}
	return s.end(ctx, id, reason)
}

// StopTask stops every live session of the task and records each as ended.
// The supervisor replaces none of them: the task is closing. It holds each
// role's claim while it stops them, so a replacement under way finishes
// first and is stopped too.
func (s *Service) StopTask(ctx context.Context, taskID string) error {
	s.setClosing(taskID, true)
	for _, role := range []store.SessionRole{store.SessionRoleMain, store.SessionRoleReview} {
		release, err := s.claimRole(ctx, roleKey{taskID, role})
		if err != nil {
			return err
		}
		defer release()
	}
	live, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: taskID})
	if err != nil {
		return err
	}
	for _, sess := range live {
		if err := s.Stop(ctx, sess.ID, "the task was closed"); err != nil {
			return err
		}
	}
	return nil
}

// Run adopts the sessions an earlier daemon left running, then records the
// sessions the runner sees end. With supervision on, it supervises them too.
func (s *Service) Run(ctx context.Context) error {
	live, err := s.store.ListSessions(ctx, store.SessionFilter{})
	if err != nil {
		// A daemon stopped as it starts has nothing to adopt.
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("list live sessions: %w", err)
	}
	for _, sess := range live {
		if sess.TmuxName == "" {
			continue
		}
		s.runner.Watch(Ref{ID: sess.ID, TmuxName: sess.TmuxName}, adopted(sess))
	}
	if s.sup != nil {
		var supervising sync.WaitGroup
		defer supervising.Wait()
		supervising.Go(func() { s.runSupervisor(ctx) })
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev := <-s.runner.Events():
			if err := s.end(ctx, ev.SessionID, ev.Signal.Reason); err != nil {
				slog.Error("record session end", "session", ev.SessionID, "err", err)
			}
		}
	}
}

func (s *Service) end(
	ctx context.Context,
	id, reason string,
) error {
	now := s.now()
	_, err := s.store.UpdateSession(ctx, id, store.EventSessionEnded, func(sess *store.Session) error {
		if sess.Ended() {
			return errAlreadyEnded
		}
		// The turn state stays as it was, so the supervisor can tell a
		// session that died mid-turn.
		sess.EndedAt = now
		sess.LastEventAt = now
		return nil
	})
	if errors.Is(err, errAlreadyEnded) {
		return nil
	}
	if err != nil {
		return err
	}
	slog.Info("session ended", "session", id, "reason", reason)
	return nil
}

func adopted(sess store.Session) Adopted {
	return Adopted{Harness: sess.Harness, Started: sess.NativeID != "", Running: sess.TurnState == store.TurnRunning}
}
