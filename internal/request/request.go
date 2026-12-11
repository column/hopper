package request

import (
	"encoding/json"
	"fmt"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const answerTextLimit = 1000

// Answer is an option, text, or both where the card allows it. Picks are
// the logins a reviewers card's answer requests.
type Answer struct {
	Option int      `json:"option,omitempty"`
	Text   string   `json:"text,omitempty"`
	Picks  []string `json:"picks,omitempty"`
	// By is the session of the agent that answered, from `hopper answer`
	// in a hopper session; empty is Ben, on his page or his own terminal.
	By string `json:"by,omitempty"`
}

func (a Answer) validate(options []string) error {
	switch {
	case len(a.Picks) > 0:
		return validate.Errorf("picks answer a reviewers card only")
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
	case store.RequestReviewers:
		shape = &Reviewers{}
	case store.RequestMerge:
		shape = &Merge{}
	case store.RequestClose:
		shape = &Close{}
	case store.RequestDone:
		shape = &Done{}
	case store.RequestError:
		shape = &Error{}
	case store.RequestProblem:
		shape = &Problem{}
	case store.RequestRunGrant:
		shape = &Grant{}
	default:
		return nil, fmt.Errorf("unknown request type %q", typ)
	}
	if err := json.Unmarshal(payload, shape); err != nil {
		return nil, fmt.Errorf("decode %s payload: %w", typ, err)
	}
	return shape, nil
}

// answerValidator is a shape whose answers are not the plain "an option or
// text".
type answerValidator interface {
	validateAnswer(Answer) error
}

func ValidateAnswer(shape Shape, a Answer) error {
	if v, ok := shape.(answerValidator); ok {
		return v.validateAnswer(a)
	}
	switch shape.(type) {
	case *Run:
		return validate.Errorf("a run is approved or denied on the laptop, which composes the exact commands; it cannot be answered here")
	case *Grant:
		return validate.Errorf("a grant is approved or denied on the laptop, which keeps it; it cannot be answered here")
	}
	if _, isError := shape.(*Error); isError && a.Text != "" {
		return validate.Errorf("the daemon acts on an error's options; answer with an option number")
	}
	if q, ok := shape.(*Question); ok && q.Action != "" && a.Text != "" {
		return validate.Errorf("the daemon acts on this question's options; answer with an option number")
	}
	return a.validate(shape.Choices())
}
