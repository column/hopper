package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const (
	// MessageHandoff is the brief, for a session that starts fresh in a role.
	MessageHandoff store.MessageKind = "handoff"
	// MessageInterrupted tells a resumed session its predecessor died mid-turn.
	MessageInterrupted store.MessageKind = "interrupted"

	eventMessageRequeued store.EventType = "message.requeued"
)

// ReplaceFunc stops a task's live sessions in a role and starts a fresh one
// from the brief. It returns nil when the role needs no session.
type ReplaceFunc func(ctx context.Context, taskID string, role store.SessionRole, reason string) (*store.Session, error)

var roles = []store.SessionRole{store.SessionRoleMain, store.SessionRoleReview}

// AgentState is where a role's session stands, as the task page shows it.
type AgentState string

const (
	AgentStarting AgentState = "starting"
	AgentWorking  AgentState = "working"
	AgentIdle     AgentState = "idle"
	AgentStopped  AgentState = "stopped"
	// AgentGaveUp is a role the supervisor stopped restarting: Ben has an
	// error request, or abandoned it.
	AgentGaveUp AgentState = "gave_up"
)

type AgentView struct {
	store.Agent
	State AgentState `json:"state"`
	// Session is the role's live session, if it has one.
	Session *store.Session `json:"session,omitempty"`
}

// Agents is the task's coder and reviewer, each with its session's state.
func (s *Service) Agents(ctx context.Context, taskID string) ([]AgentView, error) {
	agents, err := s.store.ListAgents(ctx, taskID)
	if err != nil {
		return nil, err
	}
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: taskID})
	if err != nil {
		return nil, err
	}
	views := make([]AgentView, 0, len(agents))
	for _, a := range agents {
		views = append(views, agentView(a, sessions, s.config().Supervisor.MaxFailures))
	}
	return views, nil
}

func agentView(a store.Agent, live []store.Session, maxFailures int) AgentView {
	v := AgentView{Agent: a, State: AgentStopped}
	if a.FailCount >= maxFailures {
		v.State = AgentGaveUp
	}
	for i := len(live) - 1; i >= 0; i-- {
		sess := live[i]
		if sess.Role != a.Role {
			continue
		}
		v.Session = &sess
		switch {
		case sess.TurnState == store.TurnRunning:
			v.State = AgentWorking
		case sess.NativeID == "" || sess.TmuxName == "":
			v.State = AgentStarting
		default:
			v.State = AgentIdle
		}
		return v
	}
	return v
}

// AgentSwitch puts another harness or model in a role on a task.
type AgentSwitch struct {
	TaskID  string
	Role    store.SessionRole
	Harness string
	Model   string
}

// SwitchAgent records the role's new harness and model, then replaces the
// role's session with one that starts from the brief: the other harness
// cannot read the old conversation, so a switch never resumes. It returns
// the new session, or nil when the role needs none yet.
func (s *Service) SwitchAgent(ctx context.Context, sw AgentSwitch) (*store.Session, error) {
	if sw.Role != store.SessionRoleMain && sw.Role != store.SessionRoleReview {
		return nil, validate.Errorf("role is main or review, got %q", sw.Role)
	}
	if !slices.Contains(s.Harnesses(), sw.Harness) {
		return nil, validate.Errorf("harness %q is not one the daemon runs (%v)", sw.Harness, s.Harnesses())
	}
	t, err := s.openTask(ctx, sw.TaskID)
	if err != nil {
		return nil, err
	}
	if err := s.seedAgents(ctx, t.ID); err != nil {
		return nil, err
	}
	_, err = s.store.UpdateAgent(ctx, t.ID, sw.Role, func(a *store.Agent) error {
		a.Harness, a.Model = sw.Harness, sw.Model
		a.FailCount = 0
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := s.cancelErrors(ctx, t.ID, sw.Role); err != nil {
		return nil, err
	}
	slog.Info("switched a task's agent", "task", t.ID, "role", sw.Role, "harness", sw.Harness, "model", sw.Model)
	return s.replace(ctx, t.ID, sw.Role, "switched to "+sw.Harness)
}

// RestartTask restarts each role that should have a session, from the brief,
// on the harness and model it has. It clears the failure counts, so a role
// Ben abandoned is supervised again.
func (s *Service) RestartTask(ctx context.Context, taskID string) ([]store.Session, error) {
	t, err := s.openTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if t.Worktree == "" {
		return nil, validate.Errorf("%s has not started; there is no session to restart", t.ID)
	}
	if err := s.seedAgents(ctx, t.ID); err != nil {
		return nil, err
	}
	var started []store.Session
	for _, role := range roles {
		_, err := s.store.UpdateAgent(ctx, t.ID, role, func(a *store.Agent) error {
			a.FailCount = 0
			return nil
		})
		if err != nil {
			return nil, err
		}
		if err := s.cancelErrors(ctx, t.ID, role); err != nil {
			return nil, err
		}
		sess, err := s.replace(ctx, t.ID, role, "restarted")
		if err != nil {
			return started, fmt.Errorf("restart the %s: %w", roleNoun(role), err)
		}
		if sess != nil {
			started = append(started, *sess)
		}
	}
	slog.Info("restarted a task's sessions", "task", t.ID, "sessions", len(started))
	return started, nil
}

// seedAgents writes the rows a task has none for: a role that has run keeps
// the harness and model its last session ran, as a task made in a directory
// started on Claude whatever the config says; any other takes the config's.
func (s *Service) seedAgents(ctx context.Context, taskID string) error {
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: taskID, IncludeEnded: true})
	if err != nil {
		return err
	}
	agents := agentsFor(taskID, s.config().Agents)
	for i := range agents {
		for j := len(sessions) - 1; j >= 0; j-- {
			if sessions[j].Role == agents[i].Role {
				agents[i].Harness, agents[i].Model = sessions[j].Harness, sessions[j].Model
				break
			}
		}
	}
	_, err = s.store.SetAgentsIfAbsent(ctx, agents)
	return err
}

// answerTarget is the session an answer goes to: the one that raised the
// request, or, once a switch or the supervisor replaced it, the live session
// holding its role.
func (s *Service) answerTarget(ctx context.Context, req store.Request) (string, error) {
	raised, err := s.store.GetSession(ctx, req.SessionID)
	if err != nil {
		return "", err
	}
	if !raised.Ended() {
		return raised.ID, nil
	}
	live, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: req.TaskID})
	if err != nil {
		return "", err
	}
	for i := len(live) - 1; i >= 0; i-- {
		if live[i].Role == raised.Role {
			return live[i].ID, nil
		}
	}
	return raised.ID, nil
}

func (s *Service) replace(ctx context.Context, taskID string, role store.SessionRole, reason string) (*store.Session, error) {
	if s.restart == nil {
		return nil, errors.New("this daemon cannot start sessions")
	}
	s.mu.Lock()
	s.replacing[taskID]++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.replacing[taskID]--; s.replacing[taskID] == 0 {
			delete(s.replacing, taskID)
		}
	}()
	return s.restart(ctx, taskID, role, reason)
}

func (s *Service) isReplacing(taskID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replacing[taskID] > 0
}

func (s *Service) openTask(ctx context.Context, taskID string) (*store.Task, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if !t.ClosedAt.IsZero() || t.Stage == store.StageClosed {
		return nil, validate.Errorf("%s is closed", t.ID)
	}
	return t, nil
}

// cancelErrors closes the role's open error requests, which a switch or a
// restart answers.
func (s *Service) cancelErrors(ctx context.Context, taskID string, role store.SessionRole) error {
	open, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestError})
	if err != nil {
		return err
	}
	for _, r := range open {
		var e request.Error
		if err := json.Unmarshal(r.Payload, &e); err != nil || e.Role != role {
			continue
		}
		_, err := s.store.UpdateRequest(ctx, r.ID, store.EventRequestCancelled, func(r *store.Request) error {
			if r.State == store.RequestOpen {
				r.State = store.RequestCancelled
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Replacing hands the messages a dead session could not take to its
// replacement, then queues what the replacement reads first: the brief when
// it starts fresh, or a note when it resumes a conversation that stopped
// mid-turn. Neither is queued twice while one waits.
func (s *Service) Replacing(
	ctx context.Context,
	taskID string,
	role store.SessionRole,
	fresh, interrupted bool,
) error {
	pending, err := s.store.ListMessages(ctx, store.MessageFilter{TaskID: taskID, Role: role, State: store.MessagePending})
	if err != nil {
		return err
	}
	for _, m := range pending {
		if m.Attempts < maxSendAttempts {
			continue
		}
		_, err := s.store.UpdateMessage(ctx, m.ID, eventMessageRequeued, func(m *store.Message) error {
			m.Attempts = 0
			return nil
		})
		if err != nil {
			return fmt.Errorf("hand message %s to the replacement: %w", m.ID, err)
		}
	}
	if !fresh && !interrupted {
		return nil
	}
	kind := MessageInterrupted
	if fresh {
		kind = MessageHandoff
	}
	if slices.ContainsFunc(pending, func(m store.Message) bool { return m.Kind == kind }) {
		return nil
	}
	body := interruptedText
	if fresh {
		t, err := s.store.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		b, err := s.briefOrEmpty(ctx, taskID)
		if err != nil {
			return err
		}
		body = handoff(*t, b, role, interrupted)
	}
	return s.store.InTx(ctx, func(tx store.Tx) error {
		return s.Queue(ctx, tx, store.Message{TaskID: taskID, Role: role, Kind: kind, Body: body})
	})
}

// SessionFailed adds one to the role's failure count. The failure that
// reaches max_failures raises an error request in the same write, and the
// supervisor stops trying until Ben answers it.
func (s *Service) SessionFailed(
	ctx context.Context,
	taskID string,
	role store.SessionRole,
	what, tried string,
) (bool, error) {
	limit := s.config().Supervisor.MaxFailures
	_, raised, err := s.store.UpdateAgentRaising(ctx, taskID, role, func(a *store.Agent) (*store.Request, error) {
		if a.FailCount >= limit {
			return nil, nil
		}
		a.FailCount++
		if a.FailCount < limit {
			return nil, nil
		}
		return errorRequest(role, what, fmt.Sprintf("%s That was %d times in a row.", tried, limit))
	})
	if err != nil {
		return false, fmt.Errorf("count a failure of the %s: %w", roleNoun(role), err)
	}
	if raised != nil {
		slog.Warn("stopped restarting a session; asked Ben", "task", taskID, "role", role, "request", raised.ID)
	}
	return raised != nil, nil
}

// SessionBlocked gives up on the role at once, as its last failure would,
// for a session that cannot go on by itself, such as one waiting at a dialog
// on its screen. It reports whether that raised the error request; one is
// raised only once.
func (s *Service) SessionBlocked(
	ctx context.Context,
	taskID string,
	role store.SessionRole,
	what, tried string,
) (bool, error) {
	limit := s.config().Supervisor.MaxFailures
	_, raised, err := s.store.UpdateAgentRaising(ctx, taskID, role, func(a *store.Agent) (*store.Request, error) {
		if a.FailCount >= limit {
			return nil, nil
		}
		a.FailCount = limit
		return errorRequest(role, what, tried)
	})
	if err != nil {
		return false, fmt.Errorf("give up on the %s: %w", roleNoun(role), err)
	}
	if raised != nil {
		slog.Warn("a session is blocked; asked Ben", "task", taskID, "role", role, "request", raised.ID)
	}
	return raised != nil, nil
}

func errorRequest(role store.SessionRole, what, tried string) (*store.Request, error) {
	e := request.Error{What: request.ErrorWithin(what), Tried: request.ErrorWithin(tried), Role: role}
	if err := e.Validate(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(&e)
	if err != nil {
		return nil, fmt.Errorf("encode error: %w", err)
	}
	return &store.Request{Type: store.RequestError, Payload: payload, RaisedBy: store.RaisedByDaemon}, nil
}

// Stuck reports whether the role's next message went unconfirmed
// maxSendAttempts times: the outbox holds it, and the session that would not
// take it is dead.
func (s *Service) Stuck(ctx context.Context, taskID string, role store.SessionRole) (bool, error) {
	pending, err := s.store.ListMessages(ctx, store.MessageFilter{TaskID: taskID, Role: role, State: store.MessagePending})
	if err != nil {
		return false, err
	}
	return len(pending) > 0 && pending[0].Attempts >= maxSendAttempts, nil
}

// turnCompleted clears the role's failure count: its session works.
func (s *Service) turnCompleted(ctx context.Context, sess *store.Session) error {
	a, err := s.store.GetAgent(ctx, sess.TaskID, sess.Role)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil || a.FailCount == 0 {
		return err
	}
	_, err = s.store.UpdateAgent(ctx, sess.TaskID, sess.Role, func(a *store.Agent) error {
		if a.FailCount < s.config().Supervisor.MaxFailures {
			a.FailCount = 0
		}
		return nil
	})
	return err
}

// answerError acts on Ben's answer to an error: Retry clears the count, and
// the supervisor starts the role again; Abandon leaves it stopped until a
// restart.
func (s *Service) answerError(ctx context.Context, req store.Request, e request.Error, option int) error {
	_, err := s.store.UpdateAgent(ctx, req.TaskID, e.Role, func(a *store.Agent) error {
		switch option {
		case request.ErrorRetry:
			a.FailCount = 0
		case request.ErrorAbandon:
			a.FailCount = max(a.FailCount, s.config().Supervisor.MaxFailures)
		}
		return nil
	})
	return err
}

// Harnesses are the harnesses a role can be switched to.
func (s *Service) Harnesses() []string {
	return slices.DeleteFunc([]string{config.HarnessClaude, config.HarnessCodex}, func(name string) bool {
		_, ok := s.config().Harness(name)
		return !ok
	})
}
