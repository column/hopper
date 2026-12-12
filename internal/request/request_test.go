package request

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

func TestLimitsNameTheLimit(t *testing.T) {
	options := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = "option"
		}
		return out
	}
	tests := []struct {
		name  string
		shape Shape
		want  string
	}{
		{"good question", &Question{Text: "q?", Options: options(2), Context: "c"}, ""},
		{"six options", &Question{Text: "q?", Options: options(6)}, ""},
		{"seven options", &Question{Text: "q?", Options: options(7)}, "7 options; the limit is 6"},
		{"one option", &Question{Text: "q?", Options: options(1)}, "1 option; at least 2 are required"},
		{"500-character question", &Question{Text: strings.Repeat("x", 500), Options: options(2)}, "question is 500 characters; the limit is 400"},
		{"400-character question", &Question{Text: strings.Repeat("é", 400), Options: options(2)}, ""},
		{"empty question", &Question{Text: " ", Options: options(2)}, "question is required"},
		{"long option", &Question{Text: "q?", Options: []string{"a", strings.Repeat("x", 121)}}, "option 2 is 121 characters; the limit is 120"},
		{"empty option", &Question{Text: "q?", Options: []string{"a", ""}}, "option 2 is required"},
		{"long context", &Question{Text: "q?", Options: options(2), Context: strings.Repeat("x", 301)}, "context is 301 characters; the limit is 300"},
		{"a daemon action", &Question{Text: "q?", Options: options(2), Action: ActionStartFailed}, ""},
		{"an unknown action", &Question{Text: "q?", Options: options(2), Action: "launch"}, `unknown question action "launch"`},
		{"good review", &Review{Summary: "done", Next: "open the PR"}, ""},
		{"good error", &Error{What: "w", Tried: "t", Role: "main"}, ""},
		{"error with no role", &Error{What: "w", Tried: "t"}, `role is main or review, got ""`},
		{"error with nothing tried", &Error{What: "w", Role: "review"}, "what was tried is required"},
		{"long summary", &Review{Summary: strings.Repeat("x", 401)}, "summary is 401 characters; the limit is 400"},
		{"long next step", &Review{Summary: "s", Next: strings.Repeat("x", 161)}, "next step is 161 characters; the limit is 160"},
		{"a daemon card", &Review{Summary: "s", Round: 2, Checkpoint: CheckpointBeforePR, Items: []Item{
			{Kind: ItemDiff, DocID: "d-1"}, {Kind: ItemDoc, DocID: "d-2", Title: "plan"},
			{Kind: ItemPR, URL: "https://github.com/column/hopper/pull/1"}, {Kind: ItemURL, URL: "http://localhost:3000/x"},
		}}, ""},
		{"six items", &Review{Summary: "s", Items: make([]Item, 6)}, "at most 5 items, not 6"},
		{"a diff with no doc", &Review{Summary: "s", Items: []Item{{Kind: ItemDiff}}}, "a diff item names a doc ID"},
		{"a link with a doc", &Review{Summary: "s", Items: []Item{{Kind: ItemURL, URL: "https://x.test", DocID: "d-1"}}}, "has a URL, not a doc ID"},
		{"a script link", &Review{Summary: "s", Items: []Item{{Kind: ItemURL, URL: "javascript:alert(1)"}}}, "is not an http or https link"},
		{"an unknown item", &Review{Summary: "s", Items: []Item{{Kind: "pdf", DocID: "d-1"}}}, `unknown item kind "pdf"`},
		{"a negative round", &Review{Summary: "s", Round: -1}, "round -1 is not a round"},
		{"an unknown checkpoint", &Review{Summary: "s", Checkpoint: "before_lunch"}, `unknown checkpoint "before_lunch"`},
		{"before_merge is not a review", &Review{Summary: "s", Checkpoint: CheckpointBeforeMerge}, `unknown checkpoint "before_merge"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkInvalid(t, tt.shape.Validate(), tt.want)
		})
	}
}

func TestAnswers(t *testing.T) {
	question := &Question{Text: "q?", Options: []string{"Tabs", "Spaces"}}
	review := &Review{Summary: "s"}
	action := &Question{Text: "q?", Options: []string{"Retry", "Leave it"}, Action: ActionStartFailed}
	tests := []struct {
		name   string
		shape  Shape
		answer Answer
		want   string
	}{
		{"an option", question, Answer{Option: 2}, ""},
		{"text", question, Answer{Text: "neither"}, ""},
		{"no option", question, Answer{}, "option 0 does not exist; choose 1 to 2, or answer with text"},
		{"option out of range", question, Answer{Option: 3}, "option 3 does not exist"},
		{"both", question, Answer{Option: 1, Text: "x"}, "not both"},
		{"long text", question, Answer{Text: strings.Repeat("x", 1001)}, "answer is 1001 characters; the limit is 1000"},
		{"an option to a daemon action", action, Answer{Option: 1}, ""},
		{"text to a daemon action", action, Answer{Text: "try harder"}, "answer with an option number"},
		{"approve a review", review, Answer{Option: 1}, ""},
		{"send comments on a review", review, Answer{Option: 2}, ""},
		{"no option 3 on a review", review, Answer{Option: 3}, "choose 1 to 2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkInvalid(t, ValidateAnswer(tt.shape, tt.answer), tt.want)
		})
	}
	if got := (Answer{Option: 2}).Choice(question.Options); got != "2. Spaces" {
		t.Errorf("choice = %q", got)
	}
	if !review.Approved(Answer{Option: 1}) || review.Approved(Answer{Text: "redo it"}) {
		t.Error("only option 1 approves a review")
	}
}

func TestSummaryWithinFitsAReview(t *testing.T) {
	long := strings.Repeat("é", 600)
	r := Review{Summary: SummaryWithin(long)}
	if err := r.Validate(); err != nil || !strings.HasSuffix(r.Summary, "…") {
		t.Errorf("shortened summary: %v, ends %q", err, r.Summary[len(r.Summary)-6:])
	}
	if SummaryWithin("short") != "short" {
		t.Error("a short summary changed")
	}
}

func checkInvalid(t *testing.T, err error, want string) {
	t.Helper()
	if want == "" {
		if err != nil {
			t.Errorf("got %v, want no error", err)
		}
		return
	}
	if !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), want) {
		t.Errorf("got %v, want an invalid-input error containing %q", err, want)
	}
}

func TestNextIsForBen(t *testing.T) {
	for next, want := range map[string]bool{
		"Ben: Move ENG-39152 to Done in Linear with the summary given": true,
		"ben, merge it when CI is green":                               true,
		"For Ben: run the migration":                                   true,
		"Ben — check the box":                                          true,
		"Open the PR":                                                  false,
		"Benchmark the new query":                                      false,
		"Ask Ben whether to merge":                                     false,
		"":                                                             false,
	} {
		if got := NextIsForBen(next); got != want {
			t.Errorf("NextIsForBen(%q) = %v, want %v", next, got, want)
		}
	}
}

func TestPRCards(t *testing.T) {
	pr := PR{Number: 7, URL: "https://github.com/column/hopper/pull/7", Title: "Do it"}
	landed := Landed{SHA: "0123456789abcdef0123456789abcdef01234567", URL: "https://github.com/column/hopper/commit/0123456789abcdef0123456789abcdef01234567"}
	shapes := []struct {
		name  string
		shape Shape
		want  string
	}{
		{"reviewers", &Reviewers{PR: pr, CI: "passing", Suggested: []string{"column-reviewbot", "column/core-eng"}, Reviewbot: true, Why: WhyFirst, Key: "k"}, ""},
		{"reviewers with a bad login", &Reviewers{PR: pr, Suggested: []string{"no spaces"}, Why: WhyFirst, Key: "k"}, `"no spaces" is not a GitHub login`},
		{"reviewers with no reason", &Reviewers{PR: pr, Key: "k"}, "unknown reason"},
		{"reviewers with no PR", &Reviewers{Why: WhyFirst, Key: "k"}, "PR number 0"},
		{"merge", &Merge{PR: pr, CI: "passing", Approvals: []string{"a"}, Summary: "s", Head: "abc", Key: "k"}, ""},
		{"merge with a long summary", &Merge{PR: pr, Summary: strings.Repeat("x", 301), Key: "k"}, "summary is 301 characters; the limit is 300"},
		{"close", &Close{PR: pr, Ticket: "ENG-1", Comment: "Merged.", Key: "k"}, ""},
		{"close with a long comment", &Close{PR: pr, Comment: strings.Repeat("x", 801), Key: "k"}, "comment is 801 characters; the limit is 800"},
		{"close a landed commit", &Close{Landed: &landed, Ticket: "ENG-1", Key: "k"}, ""},
		{"close a landed commit and a PR", &Close{PR: pr, Landed: &landed, Key: "k"}, "not both"},
		{"close a short commit ID", &Close{Landed: &Landed{SHA: "abc1234"}, Key: "k"}, `"abc1234" is not a full commit ID`},
		{"close with neither", &Close{Key: "k"}, "PR number 0"},
	}
	for _, tt := range shapes {
		err := tt.shape.Validate()
		if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: Validate() = %v, want %q", tt.name, err, tt.want)
		}
	}

	reviewers := &Reviewers{PR: pr, Why: WhyFirst, Key: "k"}
	merge := &Merge{PR: pr, Key: "k"}
	closeCard := &Close{PR: pr, Comment: "Merged in #7.", Key: "k"}
	question := &Question{Text: "q?", Options: []string{"a", "b"}}
	answers := []struct {
		name  string
		shape Shape
		a     Answer
		want  string
	}{
		{"picks", reviewers, Answer{Option: 1, Picks: []string{"column-reviewbot", "column/core-eng"}}, ""},
		{"no picks to request", reviewers, Answer{Option: 1}, "pick 1 to 10 reviewers, not 0"},
		{"eleven picks", reviewers, Answer{Option: 1, Picks: strings.Fields("a b c d e f g h i j k")}, "pick 1 to 10 reviewers, not 11"},
		{"a picked twice", reviewers, Answer{Option: 1, Picks: []string{"a", "a"}}, "a is picked twice"},
		{"a bad pick", reviewers, Answer{Option: 1, Picks: []string{"-x"}}, `"-x" is not a GitHub login`},
		{"nobody", reviewers, Answer{Option: 2}, ""},
		{"nobody with picks", reviewers, Answer{Option: 2, Picks: []string{"a"}}, "takes no picks"},
		{"reviewers in words", reviewers, Answer{Text: "alice"}, "option 0 does not exist"},
		{"request with a note", reviewers, Answer{Option: 1, Picks: []string{"a"}, Text: "hi"}, "takes picks, not a note"},
		{"nobody with a note", reviewers, Answer{Option: 2, Text: "Fix the tests first."}, ""},
		{"merge", merge, Answer{Option: 1}, ""},
		{"not yet", merge, Answer{Option: 2}, ""},
		{"not yet with a note", merge, Answer{Option: 2, Text: "Did you apply it?"}, ""},
		{"not yet with a long note", merge, Answer{Option: 2, Text: strings.Repeat("x", 1001)}, "note for the coder is 1001 characters"},
		{"merge with text", merge, Answer{Option: 1, Text: "go"}, "merge takes no note"},
		{"close", closeCard, Answer{Option: 1}, ""},
		{"close with an edited comment", closeCard, Answer{Option: 1, Text: "Shipped."}, ""},
		{"close with a long comment", closeCard, Answer{Option: 1, Text: strings.Repeat("x", 801)}, "comment is 801 characters"},
		{"keep open with a reason", closeCard, Answer{Option: 2, Text: "Waiting on the deploy."}, ""},
		{"keep open without a reason", closeCard, Answer{Option: 2}, "reason to keep it open is required"},
		{"picks on a question", question, Answer{Option: 1, Picks: []string{"a"}}, "picks answer a reviewers card only"},
	}
	for _, tt := range answers {
		err := ValidateAnswer(tt.shape, tt.a)
		if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: ValidateAnswer = %v, want %q", tt.name, err, tt.want)
		}
	}
	titles := map[string]*Close{
		"Close ENG-1: PR #7 merged":                           {PR: pr, Ticket: "ENG-1"},
		"Close ENG-1: landed 0123456 on main":                 {Landed: &landed, Ticket: "ENG-1"},
		"Close the task: landed 0123456 on main and deployed": {Landed: &Landed{SHA: landed.SHA, Deployed: true}},
	}
	for want, c := range titles {
		if got := c.Title(); got != want {
			t.Errorf("Title() = %q, want %q", got, want)
		}
	}
	if got := closeCard.CommentFor(Answer{Option: 1}); got != "Merged in #7." {
		t.Errorf("prefilled comment = %q", got)
	}
	if got := closeCard.CommentFor(Answer{Option: 1, Text: "Shipped."}); got != "Shipped." {
		t.Errorf("edited comment = %q", got)
	}
	for _, typ := range []store.RequestType{store.RequestReviewers, store.RequestMerge, store.RequestClose} {
		if _, err := Decode(typ, []byte(`{}`)); err != nil {
			t.Errorf("Decode(%s) = %v", typ, err)
		}
	}
	if got := (&Reviewers{PR: pr, Why: WhyDeferred}).Title(); got != "Pick reviewers for PR #7: reviewbot deferred to a person" {
		t.Errorf("title = %q", got)
	}
}

func TestAReviewsOptionsSayWhatAnAnswerDoes(t *testing.T) {
	plain := &Review{Summary: "s"}
	if !plain.Approved(Answer{Option: 1}) || !plain.SendsComments(Answer{Option: 2}) || plain.Approved(Answer{Text: "no"}) {
		t.Error("a card with no options approves with 1 and sends comments with 2")
	}
	if o, _ := (&Review{Summary: "s", Lands: true}).Chosen(Answer{Option: 1}); o.Action != DoLand {
		t.Errorf("Approve on a card from before options that lands = %q, want land", o.Action)
	}
	if a, ok := plain.CommentsAnswer(); !ok || a.Option != 2 {
		t.Errorf("comments answer = %+v, %v; want option 2", a, ok)
	}
	ready := &Review{Summary: "s", Stage: StageBen, Options: []Option{
		{Label: "Send comments", Action: DoComments},
		{Label: "Approve → land on main", Action: DoLand},
		{Label: "Try it on staging", Action: "staging"},
	}}
	if err := ready.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := ready.Choices(); !slices.Equal(got, []string{"Send comments", "Approve → land on main", "Try it on staging"}) {
		t.Errorf("choices = %q", got)
	}
	if !ready.Approved(Answer{Option: 2}) || ready.Approved(Answer{Option: 3}) || !ready.SendsComments(Answer{Option: 1}) {
		t.Error("the land option approves, the agent's own option does not, and comments sends comments")
	}
	if o, ok := ready.Chosen(Answer{Option: 3}); !ok || o.Action != "staging" {
		t.Errorf("chosen = %+v, %v", o, ok)
	}
	if a, ok := ready.CommentsAnswer(); !ok || a.Option != 1 {
		t.Errorf("comments answer = %+v, %v; want option 1", a, ok)
	}
	if _, ok := (&Review{Options: []Option{{Label: "Land", Action: DoLand}}}).CommentsAnswer(); ok {
		t.Error("a card with no comments option has no comments answer")
	}
	for name, r := range map[string]Review{
		"stage":      {Summary: "s", Stage: "deploy"},
		"action":     {Summary: "s", Options: []Option{{Label: "x", Action: "Land It"}}},
		"any":        {Summary: "s", Options: []Option{{Label: "x", Action: DoAny}}},
		"label":      {Summary: "s", Options: []Option{{Label: "", Action: DoLand}}},
		"too many":   {Summary: "s", Options: []Option{{"a", "a"}, {"b", "b"}, {"c", "c"}, {"d", "d"}, {"e", "e"}}},
		"long label": {Summary: "s", Options: []Option{{Label: strings.Repeat("x", 41), Action: DoLand}}},
	} {
		if err := r.Validate(); !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("%s: Validate = %v, want a validation error", name, err)
		}
	}
}
