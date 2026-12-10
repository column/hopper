package workflow

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/column/hopper/internal/store"
)

// maxReplyLength bounds a reply kept for a chat's conversation.
const maxReplyLength = 20000

// Speaker is who said a line of a chat's conversation.
type Speaker string

const (
	SpeakerBen   Speaker = "ben"
	SpeakerAgent Speaker = "agent"
)

// Said is one line of a chat's conversation: a message from Ben, queued
// until the agent takes it, or the last thing the agent said in a turn.
type Said struct {
	ID     string    `json:"id"`
	By     Speaker   `json:"by"`
	Body   string    `json:"body"`
	At     time.Time `json:"at"`
	Queued bool      `json:"queued,omitempty"`
}

// KeepReply records what a chat's agent said at the end of its turn. A
// task's turns are not kept, nor a reviewer's, nor a turn that said nothing.
func (s *Service) KeepReply(ctx context.Context, sessionID string, reply func() (string, error)) error {
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil || sess.Role != store.SessionRoleMain {
		return err
	}
	if chat, err := s.isChat(ctx, sess); err != nil || !chat {
		return err
	}
	body, err := reply()
	if err != nil {
		return err
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return nil
	}
	if r := []rune(body); len(r) > maxReplyLength {
		body = string(r[:maxReplyLength-1]) + "…"
	}
	return s.store.InTx(ctx, func(tx store.Tx) error {
		_, err := tx.CreateReply(ctx, store.Reply{TaskID: sess.TaskID, SessionID: sess.ID, Turn: sess.Turn, Body: body})
		return err
	})
}

// Conversation is a chat's messages from Ben, from the page or hopper send,
// and its agent's replies, in
// the order the agent saw them: a message by when the agent took it, so a
// message sent mid-turn follows that turn's reply, and those still queued
// last.
func (s *Service) Conversation(ctx context.Context, taskID string) ([]Said, error) {
	messages, err := s.store.ListMessages(ctx, store.MessageFilter{TaskID: taskID, Role: store.SessionRoleMain})
	if err != nil {
		return nil, err
	}
	replies, err := s.store.ListReplies(ctx, taskID)
	if err != nil {
		return nil, err
	}
	type line struct {
		Said
		queued bool
		seen   time.Time
	}
	lines := make([]line, 0, len(messages)+len(replies))
	for _, m := range messages {
		if !fromBen(m) {
			continue
		}
		l := line{Said: Said{ID: m.ID, By: SpeakerBen, Body: m.Body, At: m.CreatedAt}, seen: m.CreatedAt}
		switch {
		case m.State == store.MessagePending:
			l.Queued, l.queued = true, true
		case !m.DeliveredAt.IsZero():
			l.seen = m.DeliveredAt
		}
		lines = append(lines, l)
	}
	for _, r := range replies {
		lines = append(lines, line{Said: Said{ID: r.ID, By: SpeakerAgent, Body: r.Body, At: r.CreatedAt}, seen: r.CreatedAt})
	}
	slices.SortStableFunc(lines, func(a, b line) int {
		if a.queued != b.queued {
			if a.queued {
				return 1
			}
			return -1
		}
		return a.seen.Compare(b.seen)
	})
	said := make([]Said, len(lines))
	for i, l := range lines {
		said[i] = l.Said
	}
	return said, nil
}

// fromBen is whether a message is Ben's to the chat's agent: one from the
// page, or one sent with hopper send and not withdrawn.
func fromBen(m store.Message) bool {
	return m.Kind == MessageSay || (m.Kind == MessageSend && m.State != store.MessageFailed)
}

// titleFrom is a chat's title taken from Ben's first message: its first
// line, at most maxSaidTitle characters.
func titleFrom(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.Join(strings.Fields(line), " ")
	if r := []rune(line); len(r) > maxSaidTitle {
		line = strings.TrimSpace(string(r[:maxSaidTitle-1])) + "…"
	}
	return line
}
