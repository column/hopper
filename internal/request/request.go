package request

import (
	"encoding/json"
	"fmt"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const answerTextLimit = 1000

type Answer struct {
	Option int    `json:"option,omitempty"`
	Text   string `json:"text,omitempty"`
}

func (a Answer) validate(options []string) error {
	switch {
	case a.Option != 0 && a.Text != "":
		return validate.Errorf("answer with an option number or with text, not both")
	case a.Text != "":
		return validate.Text("answer", a.Text, answerTextLimit)
	case a.Option < 1 || a.Option > len(options):
		return validate.Errorf("option %d does not exist; choose 1 to %d, or answer with text", a.Option, len(options))
	}
	return nil
}

// Choice is what the answer says, in words: the option picked or the text given.
func (a Answer) Choice(options []string) string {
	if a.Text != "" {
		return a.Text
	}
	return fmt.Sprintf("%d. %s", a.Option, options[a.Option-1])
}

type Shape interface {
	Validate() error
	Title() string
	Choices() []string
}

func Decode(typ store.RequestType, payload json.RawMessage) (Shape, error) {
	var shape Shape
	switch typ {
	case store.RequestQuestion:
		shape = &Question{}
	case store.RequestReview:
		shape = &Review{}
	case store.RequestRun:
		shape = &Run{}
	default:
		return nil, fmt.Errorf("unknown request type %q", typ)
	}
	if err := json.Unmarshal(payload, shape); err != nil {
		return nil, fmt.Errorf("decode %s payload: %w", typ, err)
	}
	return shape, nil
}

func ValidateAnswer(shape Shape, a Answer) error {
	if _, isRun := shape.(*Run); isRun {
		return validate.Errorf("a run is approved or denied on the laptop, which composes the exact commands; it cannot be answered here")
	}
	if q, ok := shape.(*Question); ok && q.Action != "" && a.Text != "" {
		return validate.Errorf("the daemon acts on this question's options; answer with an option number")
	}
	return a.validate(shape.Choices())
}
