package request

import (
	"fmt"
	"time"

	"github.com/column/hopper/internal/validate"
)

const (
	closeCommentLimit = 800
	keepOpenLimit     = 1000
)

const (
	OptionClose    = 1
	OptionKeepOpen = 2
)

var closeChoices = []string{"Close", "Keep open"}

// Close is raised once the PR has merged. Closing stops the task's sessions,
// removes its worktree and local branch, posts Comment on the ticket and
// moves it to CloseState.
type Close struct {
	PR         PR        `json:"pr"`
	Ticket     string    `json:"ticket,omitempty"`
	MergedAt   time.Time `json:"merged_at,omitzero"`
	Comment    string    `json:"comment,omitempty"`
	CloseState string    `json:"close_state,omitempty"`
	Key        string    `json:"key"`
}

func (c *Close) Validate() error {
	if err := c.PR.validate(); err != nil {
		return err
	}
	if err := validate.OptionalText("comment", c.Comment, closeCommentLimit); err != nil {
		return err
	}
	return validate.Text("key", c.Key, 200)
}

func (c *Close) Title() string {
	if c.Ticket == "" {
		return fmt.Sprintf("Close the task: PR #%d merged", c.PR.Number)
	}
	return fmt.Sprintf("Close %s: PR #%d merged", c.Ticket, c.PR.Number)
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
