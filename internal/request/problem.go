package request

import (
	"github.com/column/hopper/internal/validate"
)

const (
	problemLimit       = 200
	problemDetailLimit = 2000
	problemFixLimit    = 600
)

var problemChoices = []string{"Dismiss"}

// Problem is the daemon telling Ben what it cannot do without him, such as a
// GitHub token missing a permission: the problem, what the service said, and
// what would fix it. It closes itself once the problem is gone; dismissing
// it keeps it closed until then. Gone marks a dismissed card whose problem
// went away, so the problem coming back raises a new one.
type Problem struct {
	Problem string `json:"problem"`
	Detail  string `json:"detail,omitempty"`
	Fix     string `json:"fix,omitempty"`
	Key     string `json:"key"`
	Gone    bool   `json:"gone,omitempty"`
}

func (e *Problem) Validate() error {
	if err := validate.Text("problem", e.Problem, problemLimit); err != nil {
		return err
	}
	if err := validate.OptionalText("detail", e.Detail, problemDetailLimit); err != nil {
		return err
	}
	if err := validate.OptionalText("fix", e.Fix, problemFixLimit); err != nil {
		return err
	}
	return validate.Text("key", e.Key, 200)
}

func (e *Problem) Title() string { return e.Problem }

func (e *Problem) Choices() []string { return problemChoices }

// ProblemDetailWithin cuts what a service said to fit a problem card.
func ProblemDetailWithin(s string) string { return within(s, problemDetailLimit) }
