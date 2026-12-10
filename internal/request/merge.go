package request

import (
	"fmt"

	"github.com/column/hopper/internal/validate"
)

const mergeSummaryLimit = 300

const (
	OptionMerge  = 1
	OptionNotYet = 2
)

var mergeChoices = []string{"Merge", "Not yet"}

// Merge is the before_merge card, raised when GitHub says the PR can merge.
// The daemon merges it on Ben's key; nothing merges on its own.
type Merge struct {
	PR        PR       `json:"pr"`
	CI        string   `json:"ci"`
	Approvals []string `json:"approvals"`
	Summary   string   `json:"summary"`
	// Head is the commit GitHub said could merge.
	Head string `json:"head"`
	Key  string `json:"key"`
}

func (m *Merge) Validate() error {
	if err := m.PR.validate(); err != nil {
		return err
	}
	if err := validate.OptionalText("summary", m.Summary, mergeSummaryLimit); err != nil {
		return err
	}
	return validate.Text("key", m.Key, 200)
}

func (m *Merge) Title() string { return fmt.Sprintf("Merge PR #%d?", m.PR.Number) }

func (m *Merge) Choices() []string { return mergeChoices }

func (m *Merge) validateAnswer(a Answer) error {
	if a.Text != "" || len(a.Picks) > 0 {
		return validate.Errorf("a merge card is answered with merge or not yet")
	}
	return a.validate(mergeChoices)
}

// MergeSummaryWithin shortens a summary written elsewhere to fit a merge card.
func MergeSummaryWithin(s string) string {
	return within(s, mergeSummaryLimit)
}
