package request

import (
	"fmt"
	"regexp"
	"time"

	"github.com/column/hopper/internal/validate"
)

const (
	closeCommentLimit = 800
	keepOpenLimit     = 1000
	// cardNoteLimit is a note for the coder on a PR card's other option.
	cardNoteLimit = 1000
)

const (
	OptionClose    = 1
	OptionKeepOpen = 2
)

var closeChoices = []string{"Close", "Keep open"}

// Close is raised once the PR has merged, or for a repo that lands on main
// once the work has landed and, when the repo deploys, been deployed: then
// Landed is set and PR is not. Closing stops the task's sessions, removes its
// worktree and local branch, posts Comment on the ticket and moves it to
// CloseState.
type Close struct {
	PR         PR        `json:"pr,omitzero"`
	Landed     *Landed   `json:"landed,omitempty"`
	Ticket     string    `json:"ticket,omitempty"`
	MergedAt   time.Time `json:"merged_at,omitzero"`
	Comment    string    `json:"comment,omitempty"`
	CloseState string    `json:"close_state,omitempty"`
	Key        string    `json:"key"`
}

// Landed is the commit the task landed as on main; URL is its page on
// GitHub, if the repo is there.
type Landed struct {
	SHA      string `json:"sha"`
	URL      string `json:"url,omitempty"`
	Deployed bool   `json:"deployed,omitempty"`
}

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

func (l Landed) validate() error {
	if !fullSHA.MatchString(l.SHA) {
		return validate.Errorf("landed commit %q is not a full commit ID", l.SHA)
	}
	return validate.OptionalText("landed commit URL", l.URL, itemURLLimit)
}

func (c *Close) Validate() error {
	if c.Landed != nil {
		if c.PR != (PR{}) {
			return validate.Errorf("a close card is for a merged PR or a landed commit, not both")
		}
		if err := c.Landed.validate(); err != nil {
			return err
		}
	} else if err := c.PR.validate(); err != nil {
		return err
	}
	if err := validate.OptionalText("comment", c.Comment, closeCommentLimit); err != nil {
		return err
	}
	return validate.Text("key", c.Key, 200)
}

func (c *Close) Title() string {
	what := fmt.Sprintf("PR #%d merged", c.PR.Number)
	if l := c.Landed; l != nil {
		what = "landed " + l.SHA[:7] + " on main"
		if l.Deployed {
			what += " and deployed"
		}
	}
	if c.Ticket == "" {
		return "Close the task: " + what
	}
	return fmt.Sprintf("Close %s: %s", c.Ticket, what)
}

func (c *Close) Choices() []string { return closeChoices }

// validateAnswer takes text with either option: with Close it is the comment
// as Ben edited it, and with Keep open, required, the reason.
func (c *Close) validateAnswer(a Answer) error {
	if len(a.Picks) > 0 {
		return validate.Errorf("a close card takes no picks")
	}
	switch a.Option {
	case OptionClose:
		return validate.OptionalText("comment", a.Text, closeCommentLimit)
	case OptionKeepOpen:
		return validate.Text("reason to keep it open", a.Text, keepOpenLimit)
	}
	return validate.Errorf("option %d does not exist; choose 1 to %d", a.Option, len(closeChoices))
}

// CommentFor is the comment to post when the answer closes the task: Ben's
// edit, or the prefilled one.
func (c *Close) CommentFor(a Answer) string {
	if a.Text != "" {
		return a.Text
	}
	return c.Comment
}

// CommentWithin shortens a comment written elsewhere, such as from a brief,
// to fit a close card.
func CommentWithin(s string) string {
	return within(s, closeCommentLimit)
}
