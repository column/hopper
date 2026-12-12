package workflow

import (
	"testing"
	"time"

	"github.com/column/hopper/internal/checks"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

// TestPlanRecentListsWhatHappenedToItsTickets: the plan page's Since you
// last looked reads each ticket's deploys, its checks that passed or failed,
// with Ben's answer to a failure, and its close, newest first.
func TestPlanRecentListsWhatHappenedToItsTickets(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	schema, _ := l.child(0, store.StageCoding)
	api, _ := l.child(1, store.StageCoding)
	var failed *store.Check
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error {
		if _, _, err := tx.RecordDeploy(l.ctx, store.Deploy{TaskID: schema.ID, Kind: store.DeployLand, SHA: "a1b2c3d4e5"}); err != nil {
			return err
		}
		passed, err := tx.CreateCheck(l.ctx, store.Check{TaskID: schema.ID, What: "the table exists"}, store.Timer{AfterEvent: "deploy", Reason: "check"})
		if err != nil {
			return err
		}
		if _, err := tx.UpdateCheck(l.ctx, passed.ID, func(c *store.Check) error { c.State = checks.Passed; return nil }); err != nil {
			return err
		}
		if failed, err = tx.CreateCheck(l.ctx, store.Check{TaskID: api.ID, What: "the API answers"}, store.Timer{AfterEvent: "deploy", Reason: "check"}); err != nil {
			return err
		}
		_, err = tx.UpdateCheck(l.ctx, failed.ID, func(c *store.Check) error {
			c.State, c.Evidence = checks.Failed, "curl said 502\nand more"
			return nil
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.store.UpdateTask(l.ctx, schema.ID, func(t *store.Task) error { t.Stage = store.StageClosed; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error {
		_, err := tx.UpdateCheck(l.ctx, failed.ID, func(c *store.Check) error { c.State = checks.SentBack; return nil })
		return err
	}); err != nil {
		t.Fatal(err)
	}

	view, err := l.flow.PlanView(l.ctx, *l.task(l.plan.ID))
	if err != nil {
		t.Fatal(err)
	}
	type line struct {
		kind   PlanEventKind
		ticket string
		text   string
	}
	var got []line
	for _, e := range view.Recent {
		got = append(got, line{e.Kind, e.Ticket, e.Text})
	}
	want := []line{
		{PlanDone, schema.Ticket, schema.Title},
		{PlanFailed, api.Ticket, "the API answers: curl said 502 (sent back)"},
		{PlanValidated, schema.Ticket, "the table exists"},
		{PlanShipped, schema.Ticket, "land a1b2c3d"},
	}
	if len(got) != len(want) {
		t.Fatalf("recent = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("recent[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// TestAPlansConversationHasBenHopperAndItsAgent: the plan page's chat is
// the plan agent's own session. Ben's messages, the agent's last words of
// each turn and hopper's messages that woke it are all in it, in order.
func TestAPlansConversationHasBenHopperAndItsAgent(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	if _, err := l.flow.Say(l.ctx, l.plan.ID, "Why is home first?"); err != nil {
		t.Fatal(err)
	}
	l.plannerRead()
	if err := l.flow.KeepReply(l.ctx, l.planner.ID, func() (string, error) { return "Because the rail needs it.", nil }); err != nil {
		t.Fatal(err)
	}
	said, err := l.flow.Conversation(l.ctx, *l.task(l.plan.ID))
	if err != nil {
		t.Fatal(err)
	}
	var by []Speaker
	for _, s := range said {
		by = append(by, s.By)
		if s.By == SpeakerHopper && (s.Kind == "" || s.Body == "") {
			t.Errorf("hopper's line = %+v", s)
		}
	}
	n := len(by)
	if n < 3 || by[0] != SpeakerHopper || by[n-2] != SpeakerBen || by[n-1] != SpeakerAgent {
		t.Errorf("speakers = %v; want hopper's kickoff first, then Ben and the agent's reply", by)
	}
	if said[n-1].Body != "Because the rail needs it." {
		t.Errorf("reply = %q", said[n-1].Body)
	}
}

// TestADecisionBetweenTheSnapshotAndTheLookIsStillNew: the page posts the
// seq of the snapshot it showed. A card auto mode answers after that
// snapshot but before the post carries a later seq than the mark, so the
// next visit still shows it, whatever the clock said when the post landed.
func TestADecisionBetweenTheSnapshotAndTheLookIsStillNew(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	l.setAuto(true)
	_, sess := l.child(0, store.StageCoding)
	if _, err := l.flow.Ask(l.ctx, sess.ID, request.Question{Text: "Which channel?", Options: []string{"#security", "A new one"}}); err != nil {
		t.Fatal(err)
	}
	shown, err := l.store.LastEventSeq(l.ctx)
	if err != nil {
		t.Fatal(err)
	}
	l.now = time.Now().Add(2 * time.Minute)
	if err := l.flow.autoAnswer(l.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := l.store.MarkPlanLooked(l.ctx, l.plan.ID, shown); err != nil {
		t.Fatal(err)
	}
	view, err := l.flow.PlanView(l.ctx, *l.task(l.plan.ID))
	if err != nil {
		t.Fatal(err)
	}
	if view.LookedSeq != shown || len(view.Decided) != 1 {
		t.Fatalf("looked %d (want %d), decided %+v", view.LookedSeq, shown, view.Decided)
	}
	if d := view.Decided[0]; d.Seq <= view.LookedSeq {
		t.Errorf("the decision's seq %d is not after the look %d", d.Seq, view.LookedSeq)
	}
}
