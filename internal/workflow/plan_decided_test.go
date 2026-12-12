package workflow

import (
	"errors"
	"testing"
	"time"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

func TestDecidedListsWhatHopperAnsweredForBenOnAPlanNewestFirst(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	l.setAuto(true)
	child, sess := l.child(0, store.StageCoding)
	asked, err := l.flow.Ask(l.ctx, sess.ID, request.Question{Text: "Which channel?", Options: []string{"#security (recommended)", "A new one"}})
	if err != nil {
		t.Fatal(err)
	}
	bens, err := l.flow.Ask(l.ctx, sess.ID, request.Question{Text: "Ben's own?", Options: []string{"Yes", "No"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := l.flow.Answer(l.ctx, bens.ID, request.Answer{Option: 2}); err != nil {
		t.Fatal(err)
	}
	l.now = time.Now().Add(2 * time.Minute)
	if err := l.flow.autoAnswer(l.ctx); err != nil {
		t.Fatal(err)
	}
	decidedAt := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	if _, err := l.store.UpdatePlan(l.ctx, l.plan.ID, "test", func(p *store.Plan) error {
		p.Suggestions = append(p.Suggestions,
			store.PlanSuggestion{ID: "sg-1", Kind: store.SuggestTicket, FromTask: child.ID, FromTicket: child.Ticket, What: "Cache the widgets", At: time.Now(),
				Verdict: store.VerdictRejected, Reason: "Out of scope", Decided: true, DecidedBy: decidedByPlanner, DecidedAt: decidedAt},
			store.PlanSuggestion{ID: "sg-2", Kind: store.SuggestTicket, FromTask: child.ID, What: "Ben decided this", At: time.Now(),
				Verdict: store.VerdictAccepted, Decided: true, DecidedBy: decidedByBen, DecidedAt: decidedAt},
		)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	want := []Decided{
		{At: decidedAt, Ticket: l.plan.Ticket, TaskID: l.plan.ID, Card: CardSuggestion,
			Asked: "New ticket from " + child.Ticket + ": Cache the widgets", Chose: "Rejected: Out of scope", Link: "/tasks/" + l.plan.ID},
		{Ticket: child.Ticket, TaskID: child.ID, RequestID: asked.ID, Card: string(store.RequestQuestion),
			Asked: "Which channel?", Chose: "#security (recommended)", Link: "/tasks/" + child.ID},
	}
	check := func(how string, got []Decided) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %+v; want %d rows", how, got, len(want))
		}
		for i := range got {
			g := got[i]
			if i == 1 {
				if g.At.IsZero() {
					t.Errorf("%s: the answered card has no time", how)
				}
				g.At = time.Time{}
			}
			if !g.At.Equal(want[i].At) {
				t.Errorf("%s: row %d at %v, want %v", how, i, g.At, want[i].At)
			}
			g.At = want[i].At
			if g.Seq <= 0 {
				t.Errorf("%s: row %d has no event seq", how, i)
			}
			g.Seq, g.suggestionID = 0, ""
			if g != want[i] {
				t.Errorf("%s: row %d = %+v\nwant %+v", how, i, g, want[i])
			}
		}
	}

	byTicket, err := l.flow.PlanDecided(l.ctx, DecidedCall{Plan: l.plan.Ticket})
	if err != nil {
		t.Fatal(err)
	}
	check("by ticket", byTicket)
	fromPlanner, err := l.flow.PlanDecided(l.ctx, DecidedCall{SessionID: l.planner.ID})
	if err != nil {
		t.Fatal(err)
	}
	check("from the planner's session", fromPlanner)
	view, err := l.flow.PlanView(l.ctx, *l.task(l.plan.ID))
	if err != nil {
		t.Fatal(err)
	}
	check("on the page", view.Decided)

	recent, err := l.flow.PlanDecided(l.ctx, DecidedCall{Plan: l.plan.ID, Since: decidedAt.Add(-time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 1 || recent[0].Card != CardSuggestion {
		t.Errorf("since the suggestion: %+v; want it alone", recent)
	}

	if _, err := l.flow.PlanDecided(l.ctx, DecidedCall{Plan: child.Ticket}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a ticket's task as the plan: %v", err)
	}
	if _, err := l.flow.PlanDecided(l.ctx, DecidedCall{SessionID: sess.ID}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a ticket's session, with no --plan: %v", err)
	}
}

func TestChoiceWordsSaysWhatEachKindOfAnswerChose(t *testing.T) {
	t.Parallel()
	options := []string{"Merge", "Not yet"}
	for _, c := range []struct {
		a        request.Answer
		decision string
		want     string
	}{
		{a: request.Answer{Option: 1}, want: "Merge"},
		{a: request.Answer{Option: 2, Text: "after lunch"}, want: "Not yet: after lunch"},
		{a: request.Answer{Text: "ship it"}, want: "ship it"},
		{a: request.Answer{Option: 7}, want: "Option 7"},
		{a: request.Answer{Option: 1, Picks: []string{"ana", "bo"}}, want: "Merge: ana, bo"},
		{decision: "approved", want: "Approved"},
	} {
		if got := choiceWords(options, c.a, c.decision); got != c.want {
			t.Errorf("choiceWords(%+v, %q) = %q, want %q", c.a, c.decision, got, c.want)
		}
	}
}

// A verdict recorded before DecidedAt was kept counts from the first plan
// event that shows it decided, not from when it was suggested.
func TestDecidedDatesAnOldVerdictFromThePlansEvents(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	child, _ := l.child(0, store.StageCoding)
	suggested := time.Now().Add(-48 * time.Hour)
	if _, err := l.store.UpdatePlan(l.ctx, l.plan.ID, "", func(p *store.Plan) error {
		p.Suggestions = append(p.Suggestions, store.PlanSuggestion{ID: "sg-1", Kind: store.SuggestTicket, FromTask: child.ID, What: "Cache", At: suggested})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	for range 2 {
		if _, err := l.store.UpdatePlan(l.ctx, l.plan.ID, "", func(p *store.Plan) error {
			p.Suggestions[0].Verdict, p.Suggestions[0].Reason = store.VerdictAccepted, "Needed"
			p.Suggestions[0].Decided, p.Suggestions[0].DecidedBy = true, decidedByPlanner
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	after := time.Now()

	got, err := l.flow.PlanDecided(l.ctx, DecidedCall{Plan: l.plan.ID, Since: suggested.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Card != CardSuggestion || got[0].At.Before(before.Add(-time.Second)) || got[0].At.After(after) {
		t.Fatalf("since after it was suggested: %+v; want the verdict, at when it was decided (%v to %v)", got, before, after)
	}
	later, err := l.flow.PlanDecided(l.ctx, DecidedCall{Plan: l.plan.ID, Since: after.Add(time.Second)})
	if err != nil || len(later) != 0 {
		t.Errorf("since after it was decided: %+v, %v; want none", later, err)
	}
}
