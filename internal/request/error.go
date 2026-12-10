package request

import (
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const (
	errorWhatLimit  = 400
	errorTriedLimit = 400

	ErrorRetry   = 1
	ErrorAbandon = 2
)

var errorChoices = []string{"Retry", "Abandon"}

// Error is the daemon telling Ben it stopped trying something: what failed
// and what it tried. The daemon acts on the answer; nothing is pasted into a
// session.
type Error struct {
	What  string `json:"what"`
	Tried string `json:"tried"`
	// Role is the task's role whose session would not stay up.
	Role store.SessionRole `json:"role"`
}

func (e *Error) Validate() error {
	if err := validate.Text("what failed", e.What, errorWhatLimit); err != nil {
		return err
	}
	if err := validate.Text("what was tried", e.Tried, errorTriedLimit); err != nil {
		return err
	}
	if e.Role != store.SessionRoleMain && e.Role != store.SessionRoleReview {
		return validate.Errorf("role is main or review, got %q", e.Role)
	}
	return nil
}

func (e *Error) Title() string { return e.What }

func (e *Error) Choices() []string { return errorChoices }

// ErrorWithin shortens text written elsewhere, such as a start error, to fit
// an error request.
func ErrorWithin(s string) string {
	runes := []rune(s)
	if len(runes) <= errorWhatLimit {
		return s
	}
	return string(runes[:errorWhatLimit-1]) + "…"
}
