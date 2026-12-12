package workflow

import (
	"errors"
	"strings"
	"testing"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

func strPtr(s string) *string { return &s }

// TestATicketsLiveIsKeptUntilSetAgain: Next is rewritten every call, Live
// only when given, and an empty Live clears it.
func TestATicketsLiveIsKeptUntilSetAgain(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if _, err := h.flow.SetBrief(h.ctx, h.sess.ID, brief.Fields{Goal: "g"}); !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "--next is required") {
		t.Fatalf("a ticket's brief with no next: %v", err)
	}
	if _, err := h.flow.SetBrief(h.ctx, h.sess.ID, brief.Fields{Goal: "g", Next: "n", Where: "w"}); !errors.Is(err, validate.ErrInvalid) {
		t.Fatalf("a ticket's brief with a plan's where: %v", err)
	}
	set := func(f brief.Fields) {
		t.Helper()
		if _, err := h.flow.SetBrief(h.ctx, h.sess.ID, f); err != nil {
			t.Fatal(err)
		}
	}
	set(brief.Fields{Goal: "g", Next: "Deploy it", Live: strPtr("Briefs with Live on main")})
	set(brief.Fields{Goal: "g", Next: "Run the checks"})
	if b := h.brief(); b.Live != "Briefs with Live on main" || b.Next != "Run the checks" {
		t.Errorf("after a call without --live: live %q, next %q; want live kept and next rewritten", b.Live, b.Next)
	}
	set(brief.Fields{Goal: "g", Next: "Wait", Live: strPtr("")})
	if b := h.brief(); b.Live != "" {
		t.Errorf("--live \"\" left %q", b.Live)
	}
}

// TestAPlansDecisionsAreKeptUnlessGiven: a plan's brief needs where and
// next; its decisions stay until any is given, which replaces the list.
func TestAPlansDecisionsAreKeptUnlessGiven(t *testing.T) {
	t.Parallel()
	r, _, p := newPlanTaskRig(t)
	r.pollPlans()
	sess := r.liveSession(p.ID)
	if _, err := r.flow.SetBrief(r.ctx, sess.ID, brief.Fields{Goal: "g", Next: "n"}); !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "--where is required on a plan") {
		t.Fatalf("a plan's brief with no where: %v", err)
	}
	if _, err := r.flow.SetBrief(r.ctx, sess.ID, brief.Fields{Goal: "g", Where: "w", Next: "n", Live: strPtr("x")}); !errors.Is(err, validate.ErrInvalid) {
		t.Fatalf("a plan's brief with a ticket's live: %v", err)
	}
	set := func(f brief.Fields) {
		t.Helper()
		if _, err := r.flow.SetBrief(r.ctx, sess.ID, f); err != nil {
			t.Fatal(err)
		}
	}
	set(brief.Fields{Goal: "g", Where: "Shaping", Next: "Show the doc", Decisions: []string{"D-1: Plans first", "D-2: Chain every ticket"}})
	set(brief.Fields{Goal: "g", Where: "Slicing", Next: "File the tickets"})
	b, err := r.store.GetBrief(r.ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []brief.Decision{{ID: "D-1", Text: "Plans first"}, {ID: "D-2", Text: "Chain every ticket"}}
	if b.Where != "Slicing" || b.Next != "File the tickets" || len(b.Decisions) != 2 || b.Decisions[0] != want[0] || b.Decisions[1] != want[1] {
		t.Errorf("brief = where %q, next %q, decisions %+v; want the decisions kept", b.Where, b.Next, b.Decisions)
	}
	set(brief.Fields{Goal: "g", Where: "Filing", Next: "Wait", Decisions: []string{"D-3: Home before the plan page"}})
	if b, err = r.store.GetBrief(r.ctx, p.ID); err != nil || len(b.Decisions) != 1 || b.Decisions[0].ID != "D-3" {
		t.Errorf("after giving one decision: %+v, %v; want the list replaced", b.Decisions, err)
	}
}

// TestBensAnswerToAPlansCardAsksForThePlanBrief: an answer to a plan's own
// card is a decision, so it asks the planner for the plan brief; a ticket's
// answer does not.
func TestBensAnswerToAPlansCardAsksForThePlanBrief(t *testing.T) {
	t.Parallel()
	r, _, p := newPlanTaskRig(t)
	r.pollPlans()
	sess := r.liveSession(p.ID)
	q, err := r.flow.Ask(r.ctx, sess.ID, request.Question{Text: "Home before the plan page?", Options: []string{"Yes", "No"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.flow.Answer(r.ctx, q.ID, request.Answer{Option: 1}); err != nil {
		t.Fatal(err)
	}
	if len(r.sent) != 1 || !strings.HasSuffix(r.sent[0], planBriefLine) {
		t.Errorf("sent %q; want the answer to end asking for the plan brief", r.sent)
	}

	h := newHarness(t)
	asked, err := h.flow.Ask(h.ctx, h.sess.ID, request.Question{Text: "Tabs?", Options: []string{"Yes", "No"}})
	if err != nil {
		t.Fatal(err)
	}
	h.answer(asked.ID, 1)
	for _, m := range h.sent {
		if strings.Contains(m, planBriefLine) {
			t.Errorf("a ticket's answer asked for the plan brief: %q", m)
		}
	}
}

// TestAReviewWithNoTodosProposesTheBriefsNext: a review hopper raises from
// a brief with no todos proposes its Next rather than nothing.
func TestAReviewWithNoTodosProposesTheBriefsNext(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.setBrief(brief.Fields{Goal: "g", Status: "Coded it", Next: "Review the diff"})
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	open := h.open()
	if len(open) != 1 {
		t.Fatalf("open = %+v, want one review", open)
	}
	rv := payloadOf[request.Review](t, open[0])
	if rv.Summary != "Coded it" || rv.Next != "Review the diff" {
		t.Errorf("review = summary %q, next %q; want the status and the brief's Next", rv.Summary, rv.Next)
	}
}

// TestCommentsOnAPlansReviewAskForThePlanBrief: Ben's comments on a plan's
// own review are a decision too.
func TestCommentsOnAPlansReviewAskForThePlanBrief(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withDocs()
	h.ready(h.sess.ID)
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.Kind = store.TaskKindPlan
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	doc := h.show("plan.md", []byte("one\ntwo\n"))
	if _, err := h.flow.Review(h.ctx, h.sess.ID, request.Review{Summary: "Plan ready.", Items: []request.Item{{Kind: request.ItemDoc, DocID: doc.ID}}}); err != nil {
		t.Fatal(err)
	}
	h.draft(Draft{DocID: doc.ID, Anchor: store.Anchor{From: 2, To: 2}, Quote: "two", Body: "Drop this."})
	if _, err := h.flow.SendComments(h.ctx, h.task.ID); err != nil {
		t.Fatal(err)
	}
	if len(h.sent) == 0 || !strings.HasSuffix(h.sent[len(h.sent)-1], planBriefLine) {
		t.Errorf("sent %q; want the comments to end asking for the plan brief", h.sent)
	}
}
