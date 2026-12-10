package workflow

import (
	"context"
	"strings"

	"github.com/column/hopper/internal/store"
)

// proseQuestion keeps the coder's turn going once when its last message asks
// Ben something in prose and it raised no question or review card that turn: he
// reads hopper's cards, not the terminal. A chat's agent is answered in the
// chat.
func (s *Service) proseQuestion(ctx context.Context, sess *store.Session, said func() (string, error)) (string, error) {
	if said == nil || sess.Role != store.SessionRoleMain {
		return "", nil
	}
	if chat, err := s.isChat(ctx, sess); err != nil || chat {
		return "", err
	}
	text, err := said()
	if err != nil || !asksInProse(text) {
		return "", err
	}
	started, err := s.store.TurnStartedAt(ctx, sess.TaskID, sess.ID, sess.Turn)
	if err != nil {
		return "", err
	}
	raised, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: sess.TaskID, IncludeClosed: true, Since: started})
	if err != nil {
		return "", err
	}
	for _, r := range raised {
		if r.SessionID == sess.ID && r.RaisedBy == store.RaisedByAgent && (r.Type == store.RequestQuestion || r.Type == store.RequestReview) {
			return "", nil
		}
	}
	var block string
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		blocked, err := tx.ProseQuestionBlockedIn(ctx, sess.TaskID, sess.ID, sess.Turn)
		if err != nil || blocked {
			return err
		}
		block = proseQuestionAsked
		return tx.MarkProseQuestionBlocked(ctx, sess.TaskID, sess.ID, sess.Turn)
	})
	return block, err
}

// asksInProse is whether a turn's last message waits on Ben: it ends in a
// question, or asks him to confirm or for a go-ahead.
func asksInProse(text string) bool {
	text = strings.TrimRight(strings.TrimSpace(text), "*_`\"')]> ")
	lower := strings.ToLower(text)
	return strings.HasSuffix(text, "?") || strings.Contains(lower, "please confirm") || strings.Contains(lower, "go-ahead")
}
