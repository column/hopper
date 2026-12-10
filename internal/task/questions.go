package task

import "time"

type QuestionEventKind string

const (
	QuestionAsked    QuestionEventKind = "asked"
	QuestionAnswered QuestionEventKind = "answered"
	QuestionReminded QuestionEventKind = "reminded"
)

// QuestionChange is one question event. Text is the question when asked and
// the answer when answered.
type QuestionChange struct {
	Kind      QuestionEventKind
	ID        string
	Text      string
	MessageID string
	At        time.Time
}

// Question is one of Ben's questions to the task's agent and its answer, if
// there is one yet.
type Question struct {
	ID         string    `json:"id"`
	Text       string    `json:"text"`
	AskedAt    time.Time `json:"asked_at"`
	Answer     string    `json:"answer,omitempty"`
	AnsweredAt time.Time `json:"answered_at,omitzero"`
	// MessageID is the outbox message that carries the question.
	MessageID string `json:"-"`
	// Reminded is set once a turn that ended with it unanswered was kept going.
	Reminded bool `json:"reminded"`
}

func (q Question) Answered() bool { return !q.AnsweredAt.IsZero() }

// FoldQuestions folds the task's question events, oldest first, into its
// questions in the order they were asked. A later answer replaces an earlier
// one; an event for a question never asked is passed over.
func FoldQuestions(changes []QuestionChange) []Question {
	var questions []Question
	index := map[string]int{}
	for _, c := range changes {
		if c.Kind == QuestionAsked {
			if _, ok := index[c.ID]; !ok {
				index[c.ID] = len(questions)
				questions = append(questions, Question{ID: c.ID, Text: c.Text, AskedAt: c.At, MessageID: c.MessageID})
			}
			continue
		}
		i, ok := index[c.ID]
		if !ok {
			continue
		}
		switch c.Kind {
		case QuestionAnswered:
			questions[i].Answer, questions[i].AnsweredAt = c.Text, c.At
		case QuestionReminded:
			questions[i].Reminded = true
		}
	}
	return questions
}
