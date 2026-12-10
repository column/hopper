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
	// approving lands the work rather than opening a PR.
	Lands bool `json:"lands,omitempty"`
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
	}
	return ""
}

func (r *Review) Title() string { return r.Summary }

func (r *Review) Choices() []string { return reviewChoices }

// Approved reports whether the answer approves rather than redirects.
func (r *Review) Approved(a Answer) bool { return a.Text == "" && a.Option == 1 }

// SendsComments reports whether the answer sends Ben's draft comments.
func (r *Review) SendsComments(a Answer) bool { return a.Text == "" && a.Option == commentsOption }

// CommentsAnswer is the answer that sends Ben's draft comments.
func CommentsAnswer() Answer { return Answer{Option: commentsOption} }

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
