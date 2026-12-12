package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// MessageSend is text sent with `hopper send`.
const MessageSend store.MessageKind = "send"

var errNotPending = errors.New("message is no longer pending")

// Send queues text for session id's task and role, as Ben's messages from the
// page are queued, so the event log shows it and the turn it starts is the
// outbox's. It waits until the message is delivered and returns the attempts
// the delivery took. A message still pending when ctx ends is withdrawn, so
// a send given up on is not delivered later.
func (s *Service) Send(ctx context.Context, id, text string) (int, error) {
	sess, err := s.store.GetSession(ctx, id)
	if err != nil {
		return 0, err
	}
	if sess.Ended() {
		return 0, validate.Errorf("session %s has ended", id)
	}
	changed, stopWatching := s.store.WatchEvents()
	defer stopWatching()
	var queued *store.Message
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		queued, err = s.queue(ctx, tx, store.Message{TaskID: sess.TaskID, Role: sess.Role, Kind: MessageSend, Body: text})
		if err != nil || sess.Role != store.SessionRoleMain {
			return err
		}
		return holdAll(ctx, tx, sess.TaskID, "Ben sent the coder a message")
	})
	if err != nil {
		return 0, err
	}
	s.wakeOutbox()
	ticker := time.NewTicker(outboxRetry)
	defer ticker.Stop()
	for {
		m, err := s.store.GetMessage(ctx, queued.ID)
		if err != nil {
			return 0, s.withdraw(ctx, queued.ID, err)
		}
		if m.State == store.MessageDelivered {
			return m.Attempts, nil
		}
		if m.State != store.MessagePending {
			return m.Attempts, fmt.Errorf("send %s to %s: %s", m.ID, id, m.LastError)
		}
		if m.Attempts >= maxSendAttempts {
			return m.Attempts, fmt.Errorf("send %s to %s: unconfirmed after %d attempts (%s); it stays queued for a replacement session",
				m.ID, id, m.Attempts, m.LastError)
		}
		select {
		case <-ctx.Done():
			return m.Attempts, s.withdraw(ctx, m.ID, ctx.Err())
		case <-changed:
		case <-ticker.C:
		}
	}
}

// withdraw marks a send's message failed if it is still pending and the
// outbox has not started to deliver it, and returns cause with whatever went
// wrong doing so. One already being typed is left to be delivered.
func (s *Service) withdraw(ctx context.Context, id string, cause error) error {
	s.withdrawMu.Lock()
	defer s.withdrawMu.Unlock()
	if s.isSending(id) {
		return fmt.Errorf("%w; its delivery had already started", cause)
	}
	_, err := s.store.UpdateMessage(context.WithoutCancel(ctx), id, store.EventMessageSendFailed, func(m *store.Message) error {
		if m.State != store.MessagePending {
			return errNotPending
		}
		m.State = store.MessageFailed
		m.LastError = "the sender stopped waiting: " + cause.Error()
		return nil
	})
	if err == nil {
		slog.Info("withdrew a send no one waits for", "message", id, "err", cause)
	}
	if err != nil && !errors.Is(err, errNotPending) {
		return errors.Join(cause, err)
	}
	return cause
}

func (s *Service) isSending(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.sending[id]
	return ok
}

// counted wraps send so delivering knows which sessions are being sent to
// while each send lasts.
func (s *Service) counted(send SendFunc) SendFunc {
	return func(ctx context.Context, sessionID, msg string) (int, error) {
		s.mu.Lock()
		s.delivering[sessionID]++
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.delivering[sessionID]--; s.delivering[sessionID] <= 0 {
				delete(s.delivering, sessionID)
			}
		}()
		return send(ctx, sessionID, msg)
	}
}

// isDelivering reports whether hopper is sending to the session now, so the
// turn starting there is one of its messages, not Ben typing to the agent.
func (s *Service) isDelivering(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.delivering[sessionID] > 0
}
