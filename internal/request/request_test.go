package request

import (
	"errors"
	"strings"
	"testing"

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
		{"no option 2 on a review", review, Answer{Option: 2}, "choose 1 to 1"},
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
