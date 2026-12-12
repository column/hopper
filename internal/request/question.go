package request

import "github.com/column/hopper/internal/validate"

const (
	questionTextLimit    = 400
	questionContextLimit = 300
	minOptions           = 2
	maxOptions           = 6
	optionLimit          = 120
)

// Action names the daemon handler that takes the answer to a daemon-raised
// question. With one set, the answer goes to that handler and nothing is
// pasted into a session.
type Action string

const (
	// ActionStartFailed asks whether to retry starting a task.
	ActionStartFailed Action = "start_failed"
	// ActionLoopCap asks, after the agent review's last allowed round, for
	// one more round or to send the work to Ben.
	ActionLoopCap Action = "loop_cap"
	// ActionReviewerSilent asks, after a reviewer twice ended a turn with no
	// verdict, to ask it again or to send the work to Ben.
	ActionReviewerSilent Action = "reviewer_silent"
	// ActionLinearComment asks whether to send the agent comments from Linear
	// that hopper held back, which are the question's notes.
	ActionLinearComment Action = "linear_comment"
	// ActionCIFailed asks whether to send a PR's failing checks, the
	// question's notes, to the coder, or to rerun them on the laptop.
	ActionCIFailed Action = "ci_failed"
	// ActionPRComments asks whether to send the coder new PR comments, the
	// question's notes.
	ActionPRComments Action = "pr_comments"
	// ActionConflict asks, when the PR is still in conflict at the head the
	// coder was sent to rebase, whether to send it to rebase again.
	ActionConflict Action = "conflict"
	// ActionNoPR asks, when the coder went idle with no PR on its branch,
	// whether to send it to open one again.
	ActionNoPR Action = "no_pr"
	// ActionPlanFiling asks, when filing a plan's tickets failed, whether to
	// file them again or send the plan back to slicing.
	ActionPlanFiling Action = "plan_filing"
	// ActionPlanPause asks whether to pause a plan's child, as its planner
	// proposed.
	ActionPlanPause Action = "plan_pause"
	// ActionRetroFollowUps asks whether to file the follow-ups a task's
	// retro found, the question's notes, under the task's parent.
	ActionRetroFollowUps Action = "retro_follow_ups"
	// ActionRetroHopper asks whether to file what a task's retro found about
	// hopper, the question's notes, in the hopper project.
	ActionRetroHopper Action = "retro_hopper"
	// ActionCheckFailed asks, when the coder reported a check of the live
	// work failed, whether to send the work back to the coder or accept it.
	// Its key names the check.
	ActionCheckFailed Action = "check_failed"
	// ActionProdLive asks, when a merged PR has gone 3 days without a full
	// prod-live deploy, whether to keep waiting or record the merge as its
	// deploy. Its key names the ship attempt.
	ActionProdLive Action = "prod_live"
)

type Question struct {
	Text    string   `json:"text"`
	Options []string `json:"options"`
	Context string   `json:"context,omitempty"`
	Action  Action   `json:"action,omitempty"`
	// Notes are the IDs of the notes an action's answer acts on.
	Notes []string `json:"notes,omitempty"`
	// Key names the occasion of a daemon question that must not be raised
	// twice for it.
	Key string `json:"key,omitempty"`
}

func (q *Question) Validate() error {
	if err := validate.Text("question", q.Text, questionTextLimit); err != nil {
		return err
	}
	if err := validate.List("option", q.Options, minOptions, maxOptions, optionLimit); err != nil {
		return err
	}
	if err := validate.OptionalText("context", q.Context, questionContextLimit); err != nil {
		return err
	}
	if q.Action == "" && len(q.Notes) > 0 {
		return validate.Errorf("notes are set only on questions the daemon raises")
	}
	switch q.Action {
	case "", ActionStartFailed, ActionLoopCap, ActionReviewerSilent, ActionCIFailed, ActionPRComments, ActionConflict, ActionNoPR,
		ActionLinearComment, ActionPlanFiling, ActionPlanPause, ActionRetroFollowUps, ActionRetroHopper, ActionCheckFailed,
		ActionProdLive:
		return nil
	default:
		return validate.Errorf("unknown question action %q", q.Action)
	}
}

func (q *Question) Title() string { return q.Text }

func (q *Question) Choices() []string { return q.Options }

// QuestionWithin shortens text written elsewhere, such as an error, to fit a
// question.
func QuestionWithin(s string) string {
	return within(s, questionTextLimit)
}

// ContextWithin shortens text written elsewhere to fit a question's context.
func ContextWithin(s string) string {
	return within(s, questionContextLimit)
}

func within(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit-1]) + "…"
}
