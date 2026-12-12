package request

import (
	"fmt"
	"regexp"
	"slices"

	"github.com/column/hopper/internal/validate"
)

const (
	maxPicks       = 10
	MaxSuggestions = 50
	prTitleLimit   = 200
)

// login is a GitHub user, or a team as org/team.
var login = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})(?:/[A-Za-z0-9._-]{1,100})?$`)

const (
	OptionRequestReviewers = 1
	OptionNoReviewers      = 2
)

var reviewersChoices = []string{"Request the picked reviewers", "Nobody for now"}

// PR is the pull request a card is about.
type PR struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	Title  string `json:"title,omitempty"`
}

func (p PR) validate() error {
	if p.Number <= 0 {
		return validate.Errorf("PR number %d is not a PR", p.Number)
	}
	if err := validate.Text("PR URL", p.URL, itemURLLimit); err != nil {
		return err
	}
	return validate.OptionalText("PR title", p.Title, prTitleLimit)
}

// PRTitleWithin shortens a PR's title to fit a card.
func PRTitleWithin(s string) string {
	return within(s, prTitleLimit)
}

// Why words why a reviewers card is raised.
type Why string

const (
	WhyFirst    Why = "first"
	WhyDeferred Why = "reviewbot_deferred"
	WhyRequired Why = "review_required"
	WhyAgain    Why = "reviewbot_again"
	WhyStuck    Why = "reviewbot_stuck"
)

// Reviewers is the before_reviewers card: Ben picks who reviews the PR, from
// the suggestions or anyone else, or nobody for now.
type Reviewers struct {
	PR        PR       `json:"pr"`
	CI        string   `json:"ci"`
	Suggested []string `json:"suggested"`
	// Reviewbot is whether reviewbot reviews this repo's PRs; it is then the
	// first suggestion, unless People.
	Reviewbot bool `json:"reviewbot"`
	// People is a card raised because reviewbot cannot settle the PR: it
	// suggests people only.
	People bool `json:"people,omitempty"`
	Why    Why  `json:"why"`
	// Key names the occasion, so the same card is not raised twice.
	Key string `json:"key"`
}

func (r *Reviewers) Validate() error {
	if err := r.PR.validate(); err != nil {
		return err
	}
	if len(r.Suggested) > MaxSuggestions {
		return validate.Errorf("at most %d suggested reviewers, not %d", MaxSuggestions, len(r.Suggested))
	}
	for _, s := range r.Suggested {
		if !login.MatchString(s) {
			return validate.Errorf("suggested reviewer %q is not a GitHub login or org/team", s)
		}
	}
	switch r.Why {
	case WhyFirst, WhyDeferred, WhyRequired, WhyAgain, WhyStuck:
	default:
		return validate.Errorf("unknown reason %q for a reviewers card", r.Why)
	}
	return validate.Text("key", r.Key, 200)
}

func (r *Reviewers) Title() string {
	t := r.reasonTitle()
	if r.People && len(r.Suggested) == 0 {
		t += "; no review team or code owners to suggest, so type a login"
	}
	return t
}

func (r *Reviewers) reasonTitle() string {
	switch r.Why {
	case WhyDeferred:
		return fmt.Sprintf("Pick reviewers for PR #%d: reviewbot deferred to a person", r.PR.Number)
	case WhyRequired:
		return fmt.Sprintf("Pick reviewers for PR #%d: GitHub still wants a review", r.PR.Number)
	case WhyAgain:
		return fmt.Sprintf("Pick reviewers for PR #%d: the coder pushed since reviewbot's review", r.PR.Number)
	case WhyStuck:
		return fmt.Sprintf("Pick reviewers for PR #%d: reviewbot still requests changes", r.PR.Number)
	}
	return fmt.Sprintf("Pick reviewers for PR #%d", r.PR.Number)
}

func (r *Reviewers) Choices() []string { return reviewersChoices }

// validateAnswer takes a note for the coder with nobody for now.
func (r *Reviewers) validateAnswer(a Answer) error {
	switch a.Option {
	case OptionRequestReviewers:
		if a.Text != "" {
			return validate.Errorf("requesting reviewers takes picks, not a note; answer nobody for now to send the coder one")
		}
		if len(a.Picks) == 0 || len(a.Picks) > maxPicks {
			return validate.Errorf("pick 1 to %d reviewers, not %d", maxPicks, len(a.Picks))
		}
		for i, p := range a.Picks {
			if !login.MatchString(p) {
				return validate.Errorf("%q is not a GitHub login or org/team", p)
			}
			if slices.Contains(a.Picks[:i], p) {
				return validate.Errorf("%s is picked twice", p)
			}
		}
		return nil
	case OptionNoReviewers:
		if len(a.Picks) > 0 {
			return validate.Errorf("nobody for now takes no picks")
		}
		return validate.OptionalText("note for the coder", a.Text, cardNoteLimit)
	}
	return validate.Errorf("option %d does not exist; choose 1 to %d", a.Option, len(reviewersChoices))
}
