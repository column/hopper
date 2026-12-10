package workflow

import (
	"context"
	"log/slog"
	"strings"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
)

const (
	QuestionLimit = 4000
	AnswerLimit   = 20000
)

const MessageQuestion store.MessageKind = "question"

// QuestionState is where one of Ben's questions is: queued until the coder's
// turn is free, with the coder, or answered.
type QuestionState string

const (
	QuestionQueued   QuestionState = "queued"
	QuestionAsked    QuestionState = "asked"
	QuestionAnswered QuestionState = "answered"
)

// QuestionView is a question as the page shows it.
type QuestionView struct {
	task.Question
	State QuestionState `json:"state"`
}

// AskCoder queues Ben's question for the task's coder, delivered once its turn is
// free, and records it on the task.
func (s *Service) AskCoder(ctx context.Context, taskID, text string) (*store.Task, error) {
	text = strings.TrimSpace(text)
	if err := validate.Text("question", text, QuestionLimit); err != nil {
		return nil, err
	}
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if !t.ClosedAt.IsZero() {
		return nil, validate.Errorf("task %s is closed", t.ID)
	}
	id := store.NewQuestionID()
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		m, err := s.queue(ctx, tx, store.Message{TaskID: t.ID, Role: store.SessionRoleMain, Kind: MessageQuestion, Body: questionAsked(id, text)})
		if err != nil {
			return err
		}
		return tx.AskQuestion(ctx, t.ID, store.QuestionChange{ID: id, Text: text, MessageID: m.ID})
	})
	if err != nil {
		return nil, err
	}
	slog.Info("Ben asked the coder", "task", t.ID, "question", id)
	s.wakeOutbox()
	return t, nil
}

// AnswerQuestion records the session's answer to a question on its task. A
// later answer replaces an earlier one.
func (s *Service) AnswerQuestion(ctx context.Context, sessionID, questionID, text string) (*task.Question, error) {
	if err := validate.Text("answer", text, AnswerLimit); err != nil {
		return nil, err
	}
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	var answered *task.Question
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		events, err := tx.QuestionEvents(ctx, sess.TaskID)
		if err != nil {
			return err
		}
		for _, q := range task.FoldQuestions(questionChanges(events)) {
			if q.ID == questionID {
				answered = &q
				break
			}
		}
		if answered == nil {
			return validate.Errorf("task %s has no question %s", sess.TaskID, questionID)
		}
		return tx.AnswerQuestion(ctx, sess.TaskID, store.QuestionChange{ID: questionID, Text: text, SessionID: sess.ID})
	})
	if err != nil {
		return nil, err
	}
	answered.Answer, answered.AnsweredAt = text, s.now()
	slog.Info("the coder answered Ben's question", "task", sess.TaskID, "question", questionID, "session", sess.ID)
	return answered, nil
}

// Questions is the task's questions in the order Ben asked them.
func (s *Service) Questions(ctx context.Context, taskID string) ([]QuestionView, error) {
	events, err := s.store.QuestionEvents(ctx, taskID)
	if err != nil {
		return nil, err
	}
	views := []QuestionView{}
	for _, q := range task.FoldQuestions(questionChanges(events)) {
		state := QuestionAnswered
		if !q.Answered() {
			m, err := s.store.GetMessage(ctx, q.MessageID)
			if err != nil {
				return nil, err
			}
			state = QuestionQueued
			if m.State == store.MessageDelivered {
				state = QuestionAsked
			}
		}
		views = append(views, QuestionView{Question: q, State: state})
	}
	return views, nil
}

// questionsAnswered keeps the coder's turn going when a question of Ben's
// that reached it has no answer, once for each such question: a coder that
// still does not answer is let go, and the question keeps waiting on the page.
func (s *Service) questionsAnswered(ctx context.Context, sess *store.Session) (string, error) {
	if sess.Role != store.SessionRoleMain {
		return "", nil
	}
	events, err := s.store.QuestionEvents(ctx, sess.TaskID)
	if err != nil || len(events) == 0 {
		return "", err
	}
	var due []task.Question
	for _, q := range task.FoldQuestions(questionChanges(events)) {
		if q.Answered() || q.Reminded {
			continue
		}
		reached, err := s.questionReached(ctx, q, sess)
		if err != nil {
			return "", err
		}
		if reached {
			due = append(due, q)
		}
	}
	if len(due) == 0 {
		return "", nil
	}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		for _, q := range due {
			if err := tx.RemindQuestion(ctx, sess.TaskID, store.QuestionChange{ID: q.ID, SessionID: sess.ID, Turn: sess.Turn}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	slog.Info("kept the coder's turn going for Ben's questions", "task", sess.TaskID, "session", sess.ID, "questions", len(due))
	return questionsUnanswered(due), nil
}

// questionReached reports whether the question's message reached the coder:
// it is delivered, or its send is what started sess's turn.
func (s *Service) questionReached(ctx context.Context, q task.Question, sess *store.Session) (bool, error) {
	if s.startedTurn(q.MessageID, sess) {
		return true, nil
	}
	m, err := s.store.GetMessage(ctx, q.MessageID)
	if err != nil {
		return false, err
	}
	return m.State == store.MessageDelivered, nil
}

func questionChanges(events []store.QuestionEvent) []task.QuestionChange {
	kinds := map[store.EventType]task.QuestionEventKind{
		store.EventQuestionAsked:    task.QuestionAsked,
		store.EventQuestionAnswered: task.QuestionAnswered,
		store.EventQuestionReminded: task.QuestionReminded,
	}
	changes := make([]task.QuestionChange, 0, len(events))
	for _, e := range events {
		changes = append(changes, task.QuestionChange{
			Kind: kinds[e.Type], ID: e.Change.ID, Text: e.Change.Text, MessageID: e.Change.MessageID, At: e.At,
		})
	}
	return changes
}
