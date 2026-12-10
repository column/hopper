package request

import "github.com/column/hopper/internal/validate"

const (
	questionTextLimit    = 400
	questionContextLimit = 300
	minOptions           = 2
	maxOptions           = 6
	optionLimit          = 120
)

// Action names the daemon handler that takes the answer to a daemon-raised
// question. With one set, the answer goes to that handler and nothing is
// pasted into a session.
type Action string

const (
	// ActionStartFailed asks whether to retry starting a task.
	ActionStartFailed Action = "start_failed"
	// ActionLoopCap asks, after the agent review's last allowed round, for
	// one more round or to send the work to Ben.
	ActionLoopCap Action = "loop_cap"
	// ActionReviewerSilent asks, after a reviewer twice ended a turn with no
	// verdict, to ask it again or to send the work to Ben.
	ActionReviewerSilent Action = "reviewer_silent"
)

type Question struct {
	Text    string   `json:"text"`
	Options []string `json:"options"`
	Context string   `json:"context,omitempty"`
	Action  Action   `json:"action,omitempty"`
}

func (q *Question) Validate() error {
	if err := validate.Text("question", q.Text, questionTextLimit); err != nil {
		return err
	}
	if err := validate.List("option", q.Options, minOptions, maxOptions, optionLimit); err != nil {
		return err
	}
	if err := validate.OptionalText("context", q.Context, questionContextLimit); err != nil {
		return err
	}
	switch q.Action {
	case "", ActionStartFailed, ActionLoopCap, ActionReviewerSilent:
		return nil
	default:
		return validate.Errorf("unknown question action %q", q.Action)
	}
}

func (q *Question) Title() string { return q.Text }

func (q *Question) Choices() []string { return q.Options }

// QuestionWithin shortens text written elsewhere, such as an error, to fit a
// question.
func QuestionWithin(s string) string {
	return within(s, questionTextLimit)
}

// ContextWithin shortens text written elsewhere to fit a question's context.
func ContextWithin(s string) string {
	return within(s, questionContextLimit)
}

func within(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit-1]) + "…"
}
