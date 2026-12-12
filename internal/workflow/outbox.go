package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	agentharness "github.com/column/hopper/internal/harness"
	"github.com/column/hopper/internal/store"
)

const (
	outboxRetry = 5 * time.Second
	// maxSendAttempts unconfirmed sends leave a message pending for a
	// replacement session, which the supervisor starts. A send that reached
	// no session does not count.
	maxSendAttempts = 3
)

// Queue adds m to the outbox in the caller's transaction, so the message is
// recorded together with whatever caused it. It is delivered once a session
// holding m.Role on m.TaskID is idle.
func (s *Service) Queue(
	ctx context.Context,
	tx store.Tx,
	m store.Message,
) error {
	_, err := s.queue(ctx, tx, m)
	return err
}

func (s *Service) queue(
	ctx context.Context,
	tx store.Tx,
	m store.Message,
) (*store.Message, error) {
	if m.Role != store.SessionRoleMain && m.Role != store.SessionRoleReview {
		return nil, fmt.Errorf("queue message for task %s: unknown role %q", m.TaskID, m.Role)
	}
	queued, err := tx.CreateMessage(ctx, m)
	if err != nil {
		return nil, fmt.Errorf("queue message for task %s: %w", m.TaskID, err)
	}
	slog.Info("message queued", "task", queued.TaskID, "role", queued.Role, "kind", queued.Kind, "message", queued.ID)
	return queued, nil
}

// RunOutbox delivers messages whenever the store changes (a message queued,
// a session started or idle) and on a timer as a backstop.
func (s *Service) RunOutbox(ctx context.Context) error {
	changed, stopWatching := s.store.WatchEvents()
	defer stopWatching()
	ticker := time.NewTicker(outboxRetry)
	defer ticker.Stop()
	var passes sync.WaitGroup
	defer passes.Wait()
	for {
		passes.Go(func() {
			if err := s.Deliver(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("deliver messages", "err", err)
			}
		})
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		case <-s.outboxWake:
		case <-ticker.C:
		}
	}
}

func (s *Service) wakeOutbox() {
	select {
	case s.outboxWake <- struct{}{}:
	default:
	}
}

type outboxKey struct {
	taskID string
	role   store.SessionRole
}

// Deliver is one pass: for each task and role with a pending message and an
// idle session, it sends the oldest message with the verified send. Sessions
// are sent to in parallel; a task and role has one send in flight at a time.
func (s *Service) Deliver(ctx context.Context) error {
	pending, err := s.store.ListMessages(ctx, store.MessageFilter{State: store.MessagePending})
	if err != nil {
		return err
	}
	if pending, err = s.unpaused(ctx, pending); err != nil {
		return err
	}
	if pending, err = s.withoutHeldWakes(ctx, pending); err != nil {
		return err
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for _, m := range nextMessages(pending) {
		// A message that could not be sent holds back the ones after it, so
		// a replacement session reads them in order.
		if m.Attempts >= maxSendAttempts {
			continue
		}
		wg.Go(func() {
			if err := s.deliverMessage(ctx, m.ID); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

// unpaused leaves out the messages a pause holds back.
func (s *Service) unpaused(ctx context.Context, pending []store.Message) ([]store.Message, error) {
	if len(pending) == 0 {
		return pending, nil
	}
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return nil, err
	}
	paused := map[string]*store.Task{}
	for i := range tasks {
		if tasks[i].Paused() {
			paused[tasks[i].ID] = &tasks[i]
		}
	}
	return slices.DeleteFunc(pending, func(m store.Message) bool {
		t, ok := paused[m.TaskID]
		return ok && heldByPause(t, &m)
	}), nil
}

// withoutHeldWakes leaves out a planner's wake for suggestions while its
// plan's revision card is open: the planner could not bring Ben another, and
// the wake waits for his answer. Checked here, at delivery, since the planner
// may raise the revision after the wake was queued. Other messages go ahead.
func (s *Service) withoutHeldWakes(ctx context.Context, pending []store.Message) ([]store.Message, error) {
	revising := map[string]bool{}
	for _, m := range pending {
		if m.Kind != MessagePlanSuggested {
			continue
		}
		if _, seen := revising[m.TaskID]; seen {
			continue
		}
		cards, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: m.TaskID, Type: store.RequestReview})
		if err != nil {
			return nil, err
		}
		revising[m.TaskID] = revisionOpen(cards)
	}
	return slices.DeleteFunc(pending, func(m store.Message) bool {
		return m.Kind == MessagePlanSuggested && revising[m.TaskID]
	}), nil
}

// nextMessages is the message each task's role reads next: its oldest
// pending one, or the handoff or interrupted note a replacement session
// reads before anything queued for its predecessor, the kickoff a task
// starts with, or the resume note a paused task reads before what its
// pause held back.
func nextMessages(pending []store.Message) []store.Message {
	next := map[outboxKey]int{}
	var out []store.Message
	for _, m := range pending {
		key := outboxKey{taskID: m.TaskID, role: m.Role}
		i, ok := next[key]
		switch {
		case !ok:
			next[key] = len(out)
			out = append(out, m)
		case readsFirst(m) > readsFirst(out[i]):
			out[i] = m
		}
	}
	return out
}

// readsFirst ranks the messages that go ahead of older ones.
func readsFirst(m store.Message) int {
	switch m.Kind {
	case MessageHandoff, MessageInterrupted:
		return 3
	case store.MessageKickoff:
		return 2
	case MessageResumed:
		return 1
	}
	return 0
}

// stillNext reports whether m is still what its task's role reads next,
// read again under the role's claim: a pass that listed the messages before
// a resume must not send what the pause held ahead of the resume note. The
// task is read before its messages, and a resume writes both at once, so a
// task seen unpaused comes with its resume note.
func (s *Service) stillNext(ctx context.Context, m *store.Message) (bool, error) {
	t, err := s.store.GetTask(ctx, m.TaskID)
	if err != nil || heldByPause(t, m) {
		return false, err
	}
	pending, err := s.store.ListMessages(ctx, store.MessageFilter{TaskID: m.TaskID, Role: m.Role, State: store.MessagePending})
	if err != nil {
		return false, err
	}
	pending = slices.DeleteFunc(pending, func(p store.Message) bool { return heldByPause(t, &p) })
	if pending, err = s.withoutHeldWakes(ctx, pending); err != nil {
		return false, err
	}
	next := nextMessages(pending)
	if len(next) == 1 && next[0].ID == m.ID {
		return true, nil
	}
	s.wakeOutbox()
	return false, nil
}

func (s *Service) deliverMessage(ctx context.Context, id string) error {
	m, err := s.store.GetMessage(ctx, id)
	if err != nil {
		return err
	}
	claim := "outbox:" + m.TaskID + "/" + string(m.Role)
	if !s.claim(claim) {
		return nil
	}
	defer s.release(claim)

	// Another pass may have delivered it since the list.
	if m, err = s.store.GetMessage(ctx, id); err != nil {
		return err
	}
	if m.State != store.MessagePending || m.Attempts >= maxSendAttempts {
		return nil
	}
	if next, err := s.stillNext(ctx, m); err != nil || !next {
		return err
	}
	sess, err := s.idleSession(ctx, m.TaskID, m.Role)
	if err != nil || sess == nil {
		return err
	}

	// Until the delivery is recorded, deliverNext must not hold the turn this
	// message starts for it. It still holds the turn that was ending when the
	// send began: the outbox can wake between a turn's end and its steps.
	// Marked and read again under withdrawMu, so a send withdrawn meanwhile
	// is not typed.
	s.withdrawMu.Lock()
	s.markSending(m.ID, sending{sessionID: sess.ID, fromTurn: sess.Turn})
	m, err = s.store.GetMessage(ctx, id)
	s.withdrawMu.Unlock()
	defer s.unmarkSending(id)
	if err != nil || m.State != store.MessagePending {
		return err
	}
	attempts, sendErr := s.send(ctx, sess.ID, m.Body)
	if sendErr != nil && ctx.Err() != nil {
		return nil
	}
	if sendErr != nil && attempts == 0 {
		slog.Warn("message not sent; nothing reached the session", "message", m.ID, "session", sess.ID, "err", sendErr)
		return fmt.Errorf("deliver %s to %s: %w", m.ID, sess.ID, sendErr)
	}
	if sendErr != nil {
		failed, err := s.store.UpdateMessage(ctx, m.ID, store.EventMessageSendFailed, func(m *store.Message) error {
			m.Attempts++
			m.LastError = sendErr.Error()
			return nil
		})
		if err != nil {
			return errors.Join(sendErr, err)
		}
		if failed.Attempts >= maxSendAttempts {
			slog.Warn("message left pending after unconfirmed sends; the session is treated as dead",
				"message", m.ID, "task", m.TaskID, "role", m.Role, "session", sess.ID, "attempts", failed.Attempts)
		}
		return fmt.Errorf("deliver %s to %s: %w", m.ID, sess.ID, sendErr)
	}
	now := s.now()
	_, err = s.store.UpdateMessage(ctx, m.ID, store.EventMessageDelivered, func(m *store.Message) error {
		m.Attempts++
		m.State = store.MessageDelivered
		m.DeliveredAt = now
		return nil
	})
	if err != nil {
		return fmt.Errorf("record delivery of %s, which %s confirmed: %w", m.ID, sess.ID, err)
	}
	slog.Info("message delivered", "message", m.ID, "task", m.TaskID, "role", m.Role, "session", sess.ID)
	return nil
}

// sending is an outbox send that has not been recorded: the session it went
// to and that session's turn when it began. The message starts the next turn.
type sending struct {
	sessionID string
	fromTurn  int
}

func (s *Service) markSending(id string, at sending) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sending[id] = at
}

func (s *Service) unmarkSending(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sending, id)
}

// startedTurn reports whether message id is being sent and is what started
// sess's current turn.
func (s *Service) startedTurn(id string, sess *store.Session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, ok := s.sending[id]
	return ok && at.sessionID == sess.ID && sess.Turn == at.fromTurn+1
}

// idleSession is the newest live session holding role on the task, once it
// has a tmux session and its harness has reported that it started, and while
// no turn runs; otherwise nil. A harness that reports its start only with the
// first turn is not waited for: the send waits until its screen is ready.
func (s *Service) idleSession(
	ctx context.Context,
	taskID string,
	role store.SessionRole,
) (*store.Session, error) {
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: taskID})
	if err != nil {
		return nil, err
	}
	for i := len(sessions) - 1; i >= 0; i-- {
		sess := sessions[i]
		if sess.Role != role {
			continue
		}
		// SessionStart can arrive before Start records the tmux session.
		if sess.TmuxName == "" || sess.TurnState != store.TurnIdle {
			return nil, nil
		}
		if sess.NativeID == "" && !startsOnFirstTurn(sess.Harness) {
			return nil, nil
		}
		return &sess, nil
	}
	return nil, nil
}

func startsOnFirstTurn(harnessName string) bool {
	kind, err := agentharness.Lookup(harnessName)
	return err == nil && kind.StartsOnFirstTurn()
}
