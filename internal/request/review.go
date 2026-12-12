package request

import (
	"net/url"
	"regexp"

	"github.com/column/hopper/internal/validate"
)

const (
	reviewSummaryLimit = 400
	reviewNextLimit    = 160
	reviewItemLimit    = 5
	itemTitleLimit     = 120
	itemURLLimit       = 2000
)

// Option 2 sends Ben's draft comments to the agent as one batch.
var reviewChoices = []string{"Approve", "Send comments"}

const commentsOption = 2

// ItemKind is what a review item points at.
type ItemKind string

const (
	ItemDoc  ItemKind = "doc"
	ItemDiff ItemKind = "diff"
	ItemPR   ItemKind = "pr"
	ItemURL  ItemKind = "url"
)

// Item is something Ben reviews: a doc or a diff the daemon keeps, or a PR or
// a page by its link.
type Item struct {
	Kind  ItemKind `json:"kind"`
	Title string   `json:"title,omitempty"`
	DocID string   `json:"doc_id,omitempty"`
	URL   string   `json:"url,omitempty"`
}

// Checkpoint names the point in the flow a daemon-raised review is. With one
// set, the daemon acts on the answer and nothing is pasted into a session.
type Checkpoint string

const (
	CheckpointBeforePR        Checkpoint = "before_pr"
	CheckpointBeforeReviewers Checkpoint = "before_reviewers"
	CheckpointBeforeMerge     Checkpoint = "before_merge"
)

type Review struct {
	Summary    string     `json:"summary"`
	Next       string     `json:"next,omitempty"`
	Items      []Item     `json:"items,omitempty"`
	Round      int        `json:"round,omitempty"`
	Checkpoint Checkpoint `json:"checkpoint,omitempty"`
	// Lands is set on a before_pr card of a repo that lands on main, where
	// approving lands the work rather than opening a PR. Cards raised with
	// Options say so in their approve option instead.
	Lands bool `json:"lands,omitempty"`
	// Look is set on a before_pr card of a plan's look ticket: Ben looks at
	// it on its dev server, which the task links, before it ships.
	Look bool `json:"look,omitempty"`
	// Stage is what the task is ready for; Options are Ben's choices on it.
	// A card with no options offers Approve and Send comments.
	Stage   ReadyStage `json:"stage,omitempty"`
	Options []Option   `json:"options,omitempty"`
	// Patch is the patch ID of the diff the card shows: what Ben's answer
	// grants.
	Patch string `json:"patch,omitempty"`
}

// ReadyStage is a stage an agent says its task is ready for.
type ReadyStage string

const (
	StageCoding ReadyStage = "coding"
	StageReview ReadyStage = "review"
	StageBen    ReadyStage = "ben"
	StageMerge  ReadyStage = "merge"
	StageClose  ReadyStage = "close"
	// A plan is ready for slicing once its plan doc is, and for filing once
	// its tickets are.
	StageSlicing ReadyStage = "slicing"
	StageFiling  ReadyStage = "filing"
	// StageRevision is a revision of an implementing plan: a new plan doc,
	// and the tickets to file or change, for the suggestions it answers.
	StageRevision ReadyStage = "revision"
)

func (st ReadyStage) validate() error {
	switch st {
	case StageCoding, StageReview, StageBen, StageMerge, StageClose, StageSlicing, StageFiling, StageRevision:
		return nil
	}
	return validate.Errorf("unknown stage %q; use coding, review, ben, merge or close, or slicing, filing or revision for a plan", st)
}

// ForPlan reports whether the stage is a plan's.
func (st ReadyStage) ForPlan() bool {
	return st == StageSlicing || st == StageFiling || st == StageRevision
}

// OptionAction is what choosing an option does. land and pr approve that step
// on the diff Ben saw, comments sends his draft comments, merge and close are
// the daemon's; any other action only goes back to the agent with his choice.
type OptionAction string

const (
	DoLand     OptionAction = "land"
	DoPR       OptionAction = "pr"
	DoComments OptionAction = "comments"
	DoMerge    OptionAction = "merge"
	DoClose    OptionAction = "close"
	// DoApprove moves a plan on to the stage its card is for.
	DoApprove OptionAction = "approve"
	// DoAny is the approval a free-text answer gives: Ben's words say which step.
	DoAny OptionAction = "any"
)

// Option is one of Ben's choices on a card.
type Option struct {
	Label  string       `json:"label"`
	Action OptionAction `json:"action"`
}

const (
	cardOptionLimit  = 4
	optionLabelLimit = 40
)

var optionAction = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func (o Option) validate() error {
	if err := validate.Text("option label", o.Label, optionLabelLimit); err != nil {
		return err
	}
	if o.Action == DoAny || !optionAction.MatchString(string(o.Action)) {
		return validate.Errorf("option action %q is not a lowercase word like land, pr or comments", o.Action)
	}
	return nil
}

func (r *Review) Validate() error {
	if err := validate.Text("summary", r.Summary, reviewSummaryLimit); err != nil {
		return err
	}
	if err := validate.OptionalText("next step", r.Next, reviewNextLimit); err != nil {
		return err
	}
	if len(r.Items) > reviewItemLimit {
		return validate.Errorf("a review lists at most %d items, not %d", reviewItemLimit, len(r.Items))
	}
	for _, it := range r.Items {
		if err := it.validate(); err != nil {
			return err
		}
	}
	if r.Round < 0 {
		return validate.Errorf("round %d is not a round", r.Round)
	}
	if r.Stage != "" {
		if err := r.Stage.validate(); err != nil {
			return err
		}
	}
	if len(r.Options) > cardOptionLimit {
		return validate.Errorf("a card has at most %d options, not %d", cardOptionLimit, len(r.Options))
	}
	for _, o := range r.Options {
		if err := o.validate(); err != nil {
			return err
		}
	}
	switch r.Checkpoint {
	case "", CheckpointBeforePR:
		return nil
	default:
		return validate.Errorf("unknown checkpoint %q", r.Checkpoint)
	}
}

func (it Item) validate() error {
	if err := validate.OptionalText("item title", it.Title, itemTitleLimit); err != nil {
		return err
	}
	switch it.Kind {
	case ItemDoc, ItemDiff:
		if it.DocID == "" || it.URL != "" {
			return validate.Errorf("a %s item names a doc ID and no URL", it.Kind)
		}
	case ItemPR, ItemURL:
		if it.DocID != "" {
			return validate.Errorf("a %s item has a URL, not a doc ID", it.Kind)
		}
		if err := validate.Text("item URL", it.URL, itemURLLimit); err != nil {
			return err
		}
		u, err := url.Parse(it.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return validate.Errorf("item URL %q is not an http or https link", it.URL)
		}
	default:
		return validate.Errorf("unknown item kind %q; use doc, diff, pr or url", it.Kind)
	}
	return nil
}

// FromDaemonOnly reports a field only daemon-raised reviews carry. An agent
// may list docs it showed.
func (r *Review) FromDaemonOnly() string {
	for _, it := range r.Items {
		if it.Kind != ItemDoc {
			return "an item of kind " + string(it.Kind)
		}
	}
	switch {
	case r.Round != 0:
		return "round"
	case r.Checkpoint != "":
		return "checkpoint"
	case r.Patch != "":
		return "patch"
	}
	return ""
}

func (r *Review) Title() string { return r.Summary }

func (r *Review) Choices() []string {
	if len(r.Options) == 0 {
		return reviewChoices
	}
	labels := make([]string, len(r.Options))
	for i, o := range r.Options {
		labels[i] = o.Label
	}
	return labels
}

// Chosen is the option the answer picks; a text answer picks none.
func (r *Review) Chosen(a Answer) (Option, bool) {
	if a.Text != "" || a.Option < 1 || a.Option > len(r.Choices()) {
		return Option{}, false
	}
	if len(r.Options) == 0 {
		approve := DoPR
		if r.Lands {
			approve = DoLand
		}
		return Option{Label: reviewChoices[a.Option-1], Action: [...]OptionAction{approve, DoComments}[a.Option-1]}, true
	}
	return r.Options[a.Option-1], true
}

// Approved reports whether the answer approves rather than redirects: it
// picks an option that lands or opens the PR, or Approve on a card with none.
func (r *Review) Approved(a Answer) bool {
	o, ok := r.Chosen(a)
	return ok && (o.Action == DoLand || o.Action == DoPR)
}

// SendsComments reports whether the answer sends Ben's draft comments.
func (r *Review) SendsComments(a Answer) bool {
	o, ok := r.Chosen(a)
	return ok && o.Action == DoComments
}

// CommentsAnswer is the answer that sends Ben's draft comments, if the card
// has an option for it.
func (r *Review) CommentsAnswer() (Answer, bool) {
	if len(r.Options) == 0 {
		return Answer{Option: commentsOption}, true
	}
	for i, o := range r.Options {
		if o.Action == DoComments {
			return Answer{Option: i + 1}, true
		}
	}
	return Answer{}, false
}

// SummaryWithin shortens a summary written elsewhere, such as a brief's status,
// to fit a review.
func SummaryWithin(s string) string {
	return within(s, reviewSummaryLimit)
}

// NextWithin shortens a next step written elsewhere to fit a review.
func NextWithin(s string) string {
	return within(s, reviewNextLimit)
}

var forBen = regexp.MustCompile(`(?i)^\s*(for\s+)?ben\s*[:,\-\x{2013}\x{2014}]`)

// NextIsForBen reports whether a review's next step is addressed to Ben
// ("Ben: move ENG-1 to Done"), and so is not the agent's to go ahead with.
func NextIsForBen(next string) bool {
	return forBen.MatchString(next)
}

// ItemTitleWithin shortens a title written elsewhere, such as a file name, to
// fit an item.
func ItemTitleWithin(s string) string {
	return within(s, itemTitleLimit)
}
