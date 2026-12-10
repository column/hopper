package request

import "github.com/column/hopper/internal/validate"

const (
	reviewSummaryLimit = 400
	reviewNextLimit    = 160
)

var reviewChoices = []string{"Approve"}

type Review struct {
	Summary string `json:"summary"`
	Next    string `json:"next,omitempty"`
}

func (r *Review) Validate() error {
	if err := validate.Text("summary", r.Summary, reviewSummaryLimit); err != nil {
		return err
	}
	return validate.OptionalText("next step", r.Next, reviewNextLimit)
}

func (r *Review) Title() string { return r.Summary }

func (r *Review) Choices() []string { return reviewChoices }

// Approved reports whether the answer approves rather than redirects.
func (r *Review) Approved(a Answer) bool { return a.Text == "" && a.Option == 1 }

// SummaryWithin shortens a summary written elsewhere, such as a brief's status,
// to fit a review.
func SummaryWithin(s string) string {
	return within(s, reviewSummaryLimit)
}

// NextWithin shortens a next step written elsewhere to fit a review.
func NextWithin(s string) string {
	return within(s, reviewNextLimit)
}
