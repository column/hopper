package request

import "github.com/column/hopper/internal/validate"

const (
	doneSummaryLimit = 400
	anythingElse     = 20000
)

const (
	OptionDoneClose = 1
	OptionDoneMore  = 2
)

var doneChoices = []string{"Close", "Anything else"}

// Done is a chat's agent saying every todo is finished. Ben closes the chat,
// or says what else to do, which goes to the agent as his message.
type Done struct {
	Summary string `json:"summary"`
}

func (d *Done) Validate() error {
	return validate.Text("summary", d.Summary, doneSummaryLimit)
}

func (d *Done) Title() string { return "All done. Anything else?" }

func (d *Done) Choices() []string { return doneChoices }

// validateAnswer takes Close alone, or Anything else with what else to do.
func (d *Done) validateAnswer(a Answer) error {
	if len(a.Picks) > 0 {
		return validate.Errorf("a done card takes no picks")
	}
	switch a.Option {
	case OptionDoneClose:
		if a.Text != "" {
			return validate.Errorf("close takes no text")
		}
		return nil
	case OptionDoneMore:
		return validate.Text("what else to do", a.Text, anythingElse)
	}
	return validate.Errorf("option %d does not exist; choose 1 to %d", a.Option, len(doneChoices))
}

// DoneSummaryWithin shortens a summary written elsewhere to fit a done card.
func DoneSummaryWithin(s string) string {
	return within(s, doneSummaryLimit)
}
