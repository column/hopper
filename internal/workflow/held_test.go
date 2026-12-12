package workflow

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
)

// turn starts or ends the coder's turn, ending it as the session does.
func (r *prRig) turn(state store.TurnState) {
	r.t.Helper()
	sess := r.sessionOf(r.task.ID)
	if _, err := r.store.UpdateSession(r.ctx, sess, store.EventSessionTurnEnded, func(s *store.Session) error {
		s.TurnState = state
		return nil
	}); err != nil {
		r.t.Fatal(err)
	}
	if state == store.TurnIdle {
		if err := r.flow.AfterTurnEnd(r.ctx, sess); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *prRig) state(id string) store.RequestState {
	r.t.Helper()
	req, err := r.store.GetRequest(r.ctx, id)
	if err != nil {
		r.t.Fatal(err)
	}
	return req.State
}

// TestBensReviewCardWaitsForTheCoderToStop: the reviewer approving while
// the coder's turn runs raises Ben's card held; the turn's end brings it.
func TestBensReviewCardWaitsForTheCoderToStop(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	rev := h.inAgentReview()
	h.startTurn(h.sess.ID)
	if _, err := h.flow.Approve(h.ctx, rev.ID, "Looks good."); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if open := h.open(); len(open) != 0 {
		t.Fatalf("open = %+v while the coder works; want Ben's card held", open)
	}
	h.coderTurn()
	if open := h.open(); len(open) != 1 || open[0].Type != store.RequestReview {
		t.Fatalf("open = %+v once the coder stopped; want Ben's review card", open)
	}
}

// TestAPRCardRaisedWhileTheCoderWorksWaits: a reviewers card the PR asks
// for while the coder's turn runs is held, and raised at the turn's end.
func TestAPRCardRaisedWhileTheCoderWorksWaits(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "")
	r.turn(store.TurnRunning)
	r.apply(openPR(nil))
	r.apply(openPR(nil))
	if open := r.open(); len(open) != 0 {
		t.Fatalf("open = %+v while the coder works", open)
	}
	r.turn(store.TurnIdle)
	card := r.lone(store.RequestReviewers)
	if got := r.state(card); got != store.RequestHeld {
		t.Fatalf("card is %s at the turn's end, want held until GitHub is read again", got)
	}
	r.apply(openPR(nil))
	r.only(store.RequestReviewers)
}

// lone is the ID of the task's only request of typ, open or held.
func (r *prRig) lone(typ store.RequestType) string {
	r.t.Helper()
	reqs, err := r.store.ListRequests(r.ctx, store.RequestFilter{TaskID: r.task.ID, Type: typ, Held: true})
	if err != nil || len(reqs) != 1 {
		r.t.Fatalf("%s requests = %+v, %v; want one", typ, reqs, err)
	}
	return reqs[0].ID
}

// TestAHeldMergeCardWaitsWhileThePRIsBlocked: a merge card held while the
// coder works comes back only when GitHub has the PR mergeable again, at
// the same head.
func TestAHeldMergeCardWaitsWhileThePRIsBlocked(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	clean := func(s *pr.Status) { s.CI, s.MergeState = pr.CIPassing, "CLEAN" }
	blocked := func(s *pr.Status) { s.CI, s.MergeState = pr.CIPassing, "BLOCKED" }
	r.apply(openPR(clean))
	card := r.only(store.RequestMerge)
	r.turn(store.TurnRunning)
	if err := r.flow.AfterTurnStart(r.ctx, r.sessionOf(r.task.ID)); err != nil {
		t.Fatal(err)
	}
	if got := r.state(card.ID); got != store.RequestHeld {
		t.Fatalf("merge card is %s once the coder's turn started, want held", got)
	}
	r.apply(openPR(blocked))
	r.turn(store.TurnIdle)
	r.apply(openPR(blocked))
	if got := r.state(card.ID); got != store.RequestHeld {
		t.Fatalf("merge card is %s while the PR is blocked, want held", got)
	}
	r.apply(openPR(clean))
	if got := r.state(card.ID); got != store.RequestOpen {
		t.Errorf("merge card is %s once the PR is clean again, want open", got)
	}
}

// TestAHeldReviewShowsTheDiffAsItIsNow: Ben's review held while the coder
// works comes back showing what the coder changed meanwhile.
func TestAHeldReviewShowsTheDiffAsItIsNow(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.inWorktree()
	h.change(o)
	rev := h.inAgentReview()
	h.startTurn(h.sess.ID)
	if _, err := h.flow.Approve(h.ctx, rev.ID, "Looks good."); err != nil {
		t.Fatalf("approve: %v", err)
	}
	held, err := h.store.ListRequests(h.ctx, store.RequestFilter{TaskID: h.task.ID, Type: store.RequestReview, Held: true})
	if err != nil || len(held) != 1 || held[0].State != store.RequestHeld {
		t.Fatalf("reviews = %+v, %v; want Ben's held", held, err)
	}
	before := payloadOf[request.Review](t, held[0])
	if err := os.WriteFile(filepath.Join(o.Clone, "feature.txt"), []byte("x\nand more\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.coderTurn()
	open := h.open()
	if len(open) != 1 || open[0].ID != held[0].ID {
		t.Fatalf("open = %+v; want the held review back", open)
	}
	after := payloadOf[request.Review](t, open[0])
	if after.Patch == "" || after.Patch == before.Patch {
		t.Errorf("patch %q before, %q after the coder changed the diff; want a new one", before.Patch, after.Patch)
	}
}

// TestALandedCloseCardIsHeldAndComesBack: the close card of work landed on
// main is held when Ben messages the coder, and comes back at the turn's end
// while the task is still landed as that commit.
func TestALandedCloseCardIsHeldAndComesBack(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsOnly)
	h.toLanding()
	sha := o.Commit("main", "ENG-1: t", map[string]string{"feature.txt": "x\n"})
	if _, err := h.flow.Landed(h.ctx, h.sess.ID, sha); err != nil {
		t.Fatalf("landed: %v", err)
	}
	takeRetro(t, h.store, h.flow, h.task.ID, nil)
	open := h.open()
	if len(open) != 1 || open[0].Type != store.RequestClose {
		t.Fatalf("open = %+v, want the close card", open)
	}
	if _, err := h.flow.Say(h.ctx, h.task.ID, "Did the deploy finish?"); err != nil {
		t.Fatal(err)
	}
	if len(h.open()) != 0 {
		t.Fatalf("open = %+v after Ben's message; want the close card held", h.open())
	}
	h.coderTurn()
	if back := h.open(); len(back) != 1 || back[0].ID != open[0].ID {
		t.Errorf("open = %+v at the turn's end; want the close card back", back)
	}
}

// TestBenTypingToTheCoderHoldsItsCards: a turn Ben starts in the terminal
// holds Ben's daemon cards as a message from the page does.
func TestBenTypingToTheCoderHoldsItsCards(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "")
	r.apply(openPR(nil))
	card := r.only(store.RequestReviewers)
	r.turn(store.TurnRunning)
	if err := r.flow.AfterTurnStart(r.ctx, r.sessionOf(r.task.ID)); err != nil {
		t.Fatal(err)
	}
	if got := r.state(card.ID); got != store.RequestHeld {
		t.Fatalf("card is %s once Ben typed, want held", got)
	}
	r.turn(store.TurnIdle)
	r.apply(openPR(nil))
	if got := r.state(card.ID); got != store.RequestOpen {
		t.Errorf("card is %s once the coder is idle and GitHub read, want open", got)
	}
}

// TestAPRCardUpIsHeldWhenTheCoderGoesBackToWork: a card already up is
// held when the coder raises a run, when the PR's head moves under a working
// coder, and when Ben messages the coder; each comes back at the first look
// at GitHub once it is idle.
func TestAPRCardUpIsHeldWhenTheCoderGoesBackToWork(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		trigger func(r *prRig)
		head    string
	}{
		{"a run", func(r *prRig) {
			r.turn(store.TurnRunning)
			if _, err := r.flow.RaiseRun(r.ctx, r.sessionOf(r.task.ID), run.Request{
				Site: run.SiteLaptop, Summary: "Check the logs",
				Steps: []run.Step{{Title: "Read the logs", Tool: run.ToolAWS, Target: run.Target{Profile: "staging", Region: "us-west-2"}, Args: run.Args{"logs", "tail"}}},
			}); err != nil {
				r.t.Fatal(err)
			}
		}, "abc"},
		{"the head moving", func(r *prRig) {
			r.turn(store.TurnRunning)
			r.apply(openPR(func(s *pr.Status) { s.HeadSHA = "def" }))
		}, "def"},
		{"Ben's message", func(r *prRig) {
			if _, err := r.flow.Say(r.ctx, r.task.ID, "Did you apply it?"); err != nil {
				r.t.Fatal(err)
			}
			r.deliverAll()
			r.turn(store.TurnRunning)
		}, "abc"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newPRRig(t, "")
			r.apply(openPR(nil))
			card := r.only(store.RequestReviewers)
			tt.trigger(r)
			if got := r.state(card.ID); got != store.RequestHeld {
				t.Fatalf("card is %s after %s, want held", got, tt.name)
			}
			r.apply(openPR(func(s *pr.Status) { s.HeadSHA = tt.head }))
			if got := r.state(card.ID); got != store.RequestHeld {
				t.Fatalf("card is %s at a look while the coder works, want held", got)
			}
			r.turn(store.TurnIdle)
			r.apply(openPR(func(s *pr.Status) { s.HeadSHA = tt.head }))
			if got := r.state(card.ID); got != store.RequestOpen {
				t.Errorf("card is %s once the coder is idle and GitHub read, want open again", got)
			}
		})
	}
}

// TestAHeldCardMadeMootIsCancelled: a held merge card whose head the PR
// has left is cancelled, not brought back.
func TestAHeldCardMadeMootIsCancelled(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	clean := func(s *pr.Status) { s.CI, s.MergeState = pr.CIPassing, "CLEAN" }
	r.apply(openPR(clean))
	card := r.only(store.RequestMerge)
	r.turn(store.TurnRunning)
	r.apply(openPR(func(s *pr.Status) { clean(s); s.HeadSHA = "def" }))
	if got := r.state(card.ID); got != store.RequestCancelled {
		t.Fatalf("merge card for the old head is %s, want cancelled", got)
	}
	r.turn(store.TurnIdle)
	if got := r.state(card.ID); got != store.RequestCancelled {
		t.Errorf("old card came back: %s", got)
	}
	r.apply(openPR(func(s *pr.Status) { clean(s); s.HeadSHA = "def" }))
	if m := payloadOf[request.Merge](t, r.only(store.RequestMerge)); m.Head != "def" {
		t.Errorf("merge card at %s, want def", m.Head)
	}
}

// TestAHeldReviewersCardGoesOnceSomeonePicksReviewers: reviewers requested
// on GitHub while the card is held settle it, though GitHub still wants the
// review: the card is cancelled, not brought back, and none is raised.
func TestAHeldReviewersCardGoesOnceSomeonePicksReviewers(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "")
	r.apply(openPR(nil))
	card := r.only(store.RequestReviewers)
	r.turn(store.TurnRunning)
	if err := r.flow.AfterTurnStart(r.ctx, r.sessionOf(r.task.ID)); err != nil {
		t.Fatal(err)
	}
	picked := openPR(func(s *pr.Status) { s.Requested, s.ReviewDecision = []string{"alice"}, "REVIEW_REQUIRED" })
	r.apply(picked)
	r.turn(store.TurnIdle)
	r.apply(picked)
	if got := r.state(card.ID); got != store.RequestCancelled {
		t.Errorf("reviewers card is %s once alice was requested on GitHub, want cancelled", got)
	}
	if open := r.open(); len(open) != 0 {
		t.Errorf("open = %+v; want nothing while alice reviews", open)
	}
}
