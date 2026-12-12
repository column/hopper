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

// validateAnswer takes a note for the coder with not yet; a merge takes none.
func (m *Merge) validateAnswer(a Answer) error {
	if len(a.Picks) > 0 {
		return validate.Errorf("a merge card is answered with merge or not yet")
	}
	switch a.Option {
	case OptionMerge:
		if a.Text != "" {
			return validate.Errorf("merge takes no note; answer not yet to send the coder one")
		}
		return nil
	case OptionNotYet:
		return validate.OptionalText("note for the coder", a.Text, cardNoteLimit)
	}
	return validate.Errorf("option %d does not exist; choose 1 to %d", a.Option, len(mergeChoices))
}

// MergeSummaryWithin shortens a summary written elsewhere to fit a merge card.
func MergeSummaryWithin(s string) string {
	return within(s, mergeSummaryLimit)
}
