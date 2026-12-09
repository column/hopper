package request

import "github.com/column/hopper/internal/validate"

const (
	questionTextLimit    = 400
	questionContextLimit = 300
	minOptions           = 2
	maxOptions           = 6
	optionLimit          = 120
)

type Question struct {
	Text    string   `json:"text"`
	Options []string `json:"options"`
	Context string   `json:"context,omitempty"`
}

func (q *Question) Validate() error {
	if err := validate.Text("question", q.Text, questionTextLimit); err != nil {
		return err
	}
	if err := validate.List("option", q.Options, minOptions, maxOptions, optionLimit); err != nil {
		return err
	}
	return validate.OptionalText("context", q.Context, questionContextLimit)
}

func (q *Question) Title() string { return q.Text }

func (q *Question) Choices() []string { return q.Options }
