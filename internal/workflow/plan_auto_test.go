package workflow

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

func (l *livingPlan) setAuto(on bool) {
	l.t.Helper()
	if _, err := l.flow.SetPlanAuto(l.ctx, l.plan.ID, on); err != nil {
		l.t.Fatal(err)
	}
}

func (l *livingPlan) openCards() []store.Request {
	l.t.Helper()
	open, err := l.store.ListRequests(l.ctx, store.RequestFilter{TaskID: l.plan.ID})
	if err != nil {
		l.t.Fatal(err)
	}
	return open
}

func TestInAutoModeThePlannerFilesAnAcceptedTicketWithoutACard(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	_, sess := l.child(0, store.StageCoding)
	l.setAuto(true)
	if msgs := l.pending(l.plan.ID, MessagePlanAuto); len(msgs) != 1 || !strings.Contains(msgs[0].Body, "auto mode on") {
		t.Fatalf("the planner was told %+v", msgs)
	}
	l.plannerRead()
	if _, err := l.flow.Suggest(l.ctx, Suggestion{SessionID: sess.ID, What: "Cache the widgets", Why: "Reads are slow"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.flow.Suggest(l.ctx, Suggestion{SessionID: sess.ID, What: "Rewrite it in Rust", Why: "Fast"}); err != nil {
		t.Fatal(err)
	}
	if wakes := l.pending(l.plan.ID, MessagePlanSuggested); len(wakes) != 1 || !strings.Contains(wakes[0].Body, "Auto mode is on") {
		t.Fatalf("wakes = %+v", wakes)
	}

	doc := l.showDoc("PLAN-2.md", "# Widgets\n\n## Changelog\n\n- sg-1: the cache ticket. sg-2: no.\n")
	revision := ReadyCall{SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "Add the cache", DocID: doc, Tickets: threeTickets, Answers: []string{"sg-1", "sg-2"}}
	if _, err := l.flow.ReadyOutcome(l.ctx, revision); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("auto mode decided suggestions with no reasons: %v", err)
	}
	revision.Answers = nil
	revision.Verdicts = []SuggestionVerdict{
		{ID: "sg-1", Verdict: store.VerdictAccepted, Reason: "Reads are the plan's bottleneck"},
		{ID: "sg-2", Verdict: store.VerdictRejected, Reason: "Out of scope"},
	}
	out, err := l.flow.ReadyOutcome(l.ctx, revision)
	if err != nil || !out.Decided || out.RequestID != "" {
		t.Fatalf("auto revision = %+v, %v", out, err)
	}
	if open := l.openCards(); len(open) != 0 {
		t.Errorf("auto mode raised cards: %+v", open)
	}
	if st := l.task(l.plan.ID).Stage; st != store.StageFiling {
		t.Fatalf("after an auto revision with tickets: %s", st)
	}
	l.pollPlans()
	if st := l.task(l.plan.ID).Stage; st != store.StageImplementing {
		t.Fatalf("after filing the auto revision: %s", st)
	}
	if created := l.fake.Created(); len(created) != 4 {
		t.Errorf("created = %v; want the cache filed too", created)
	}
	p, err := l.store.GetPlan(l.ctx, l.plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, sg := range p.Suggestions {
		if !sg.Decided || sg.DecidedBy != decidedByPlanner || sg.Reason == "" || sg.DecidedAt.IsZero() {
			t.Errorf("suggestion after the auto revision: %+v", sg)
		}
	}
	from := l.tickets[0].Identifier
	for _, want := range []string{
		"Auto mode: the planner decided the revision: Add the cache",
		"The planner accepted sg-1, a new ticket from " + from + ": Cache the widgets. Why: Reads are the plan's bottleneck",
		"The planner rejected sg-2, a new ticket from " + from + ": Rewrite it in Rust. Why: Out of scope",
	} {
		if !slices.Contains(l.changelog(), want) {
			t.Errorf("changelog lacks %q: %q", want, l.changelog())
		}
	}
}

func TestInAutoModeARevisionThatChangesADecisionGoesToBen(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	_, sess := l.child(0, store.StageCoding)
	l.setAuto(true)
	if _, err := l.flow.Suggest(l.ctx, Suggestion{SessionID: sess.ID, Kind: store.SuggestDesign, What: "Drop D-2", Why: "It no longer holds"}); err != nil {
		t.Fatal(err)
	}
	doc := l.showDoc("PLAN-2.md", "# Widgets\n\nD-2 is dropped.\n")
	revision := ReadyCall{
		SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "Drop D-2", DocID: doc,
		Verdicts: []SuggestionVerdict{{ID: "sg-1", Verdict: store.VerdictAccepted, Reason: "The store moved"}}, ChangesDecisions: []string{"x-2"},
	}
	if _, err := l.flow.ReadyOutcome(l.ctx, revision); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a decision that is not a D-n: %v", err)
	}
	revision.ChangesDecisions = []string{"d-2"}
	out, err := l.flow.ReadyOutcome(l.ctx, revision)
	if err != nil || out.Decided || out.RequestID == "" {
		t.Fatalf("revision changing D-2 = %+v, %v", out, err)
	}
	req, err := l.store.GetRequest(l.ctx, out.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(req.Payload), "Changes D-2: Drop D-2") {
		t.Errorf("Ben's card = %s", req.Payload)
	}
	l.approve(out.RequestID)
	p, err := l.store.GetPlan(l.ctx, l.plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sg := p.Suggestions[0]; !sg.Decided || sg.DecidedBy != decidedByBen {
		t.Errorf("suggestion after Ben's approval: %+v", sg)
	}
	if want := "Ben accepted sg-1, a design correction from " + l.tickets[0].Identifier + ": Drop D-2. Why: The store moved"; !slices.Contains(l.changelog(), want) {
		t.Errorf("changelog lacks %q: %q", want, l.changelog())
	}
}

func TestAutoModeOffStillAsksBenAndOnPausesAtOnce(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	child, _ := l.child(1, store.StageCoding)
	ticket := l.tickets[1].Identifier

	asked, err := l.flow.PauseChild(l.ctx, PauseCall{SessionID: l.planner.ID, Ticket: ticket, Reason: "Wait for the schema"})
	if err != nil || asked.RequestID == "" || l.task(child.ID).Paused() {
		t.Fatalf("pause with auto mode off = %+v, %v", asked, err)
	}
	if _, err := l.flow.ResumeChild(l.ctx, PauseCall{Ticket: ticket}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("resumed a child that was not paused: %v", err)
	}

	l.setAuto(true)
	paused, err := l.flow.PauseChild(l.ctx, PauseCall{SessionID: l.planner.ID, Ticket: ticket, Reason: "Wait for the schema"})
	if err != nil || paused.RequestID != "" || !l.task(child.ID).Paused() {
		t.Fatalf("pause in auto mode = %+v, %v", paused, err)
	}
	if want := "Auto mode: the planner paused " + ticket + ": Wait for the schema"; !slices.Contains(l.changelog(), want) {
		t.Errorf("changelog lacks %q: %q", want, l.changelog())
	}

	l.setAuto(false)
	if !slices.Contains(l.changelog(), "Ben turned auto mode off: suggestions go to him on a card") {
		t.Errorf("changelog = %q", l.changelog())
	}
	if _, err := l.flow.SetPlanAuto(l.ctx, child.ID, true); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("auto mode on a task that is not a plan: %v", err)
	}
}

func TestAnAutoRevisionThatRewritesADecisionGoesToBenUnflagged(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	_, sess := l.child(0, store.StageCoding)
	l.setAuto(true)
	if _, err := l.flow.Suggest(l.ctx, Suggestion{SessionID: sess.ID, Kind: store.SuggestDesign, What: "Use Postgres", Why: "SQLite locks"}); err != nil {
		t.Fatal(err)
	}
	v1 := l.showDoc("PLAN-1.md", "# Widgets\n\n## Decisions\n\n- D-1: Go.\n- **D-2**: SQLite, not Postgres,\n  because it is one file.\n")
	first, err := l.flow.ReadyOutcome(l.ctx, ReadyCall{SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "Record the decisions", DocID: v1})
	if err != nil || first.Decided {
		t.Fatalf("a revision recording new decisions = %+v, %v; want Ben's card", first, err)
	}
	l.approve(first.RequestID)
	if got := l.mustPlan().DocID; got != v1 {
		t.Fatalf("plan doc = %s; want %s", got, v1)
	}

	same := l.showDoc("PLAN-2.md", "# Widgets v2\n\n## Decisions\n\n- D-1: Go.\n- **D-2**: SQLite, not Postgres,\n  because it is one file.\n\n## Changelog\n\n- sg-1 rejected: D-2 holds.\n")
	rewritten := l.showDoc("PLAN-3.md", "# Widgets v3\n\n## Decisions\n\n- D-1: Go.\n- **D-2**: Postgres, not SQLite,\n  because it is one file.\n")
	out, err := l.flow.ReadyOutcome(l.ctx, ReadyCall{SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "Use Postgres", DocID: rewritten,
		Verdicts: []SuggestionVerdict{{ID: "sg-1", Verdict: store.VerdictAccepted, Reason: "Locks"}}})
	if err != nil || out.Decided || out.RequestID == "" {
		t.Fatalf("a revision rewriting D-2 without the flag = %+v, %v", out, err)
	}
	req, err := l.store.GetRequest(l.ctx, out.RequestID)
	if err != nil || !strings.Contains(string(req.Payload), "Changes D-2: Use Postgres") {
		t.Fatalf("Ben's card = %s, %v", req.Payload, err)
	}
	if l.mustPlan().DocID != v1 {
		t.Error("the rewritten doc was installed before Ben answered")
	}

	if _, err := l.flow.Suggest(l.ctx, Suggestion{SessionID: sess.ID, What: "Rewrite in Rust", Why: "Speed"}); err != nil {
		t.Fatal(err)
	}
	_, err = l.flow.ReadyOutcome(l.ctx, ReadyCall{SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "No Rust", DocID: same,
		Verdicts: []SuggestionVerdict{{ID: "sg-2", Verdict: store.VerdictRejected, Reason: "Out of scope"}}})
	if !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("an auto revision while Ben's card is open: %v", err)
	}
	if open := l.openCards(); len(open) != 1 || open[0].ID != out.RequestID {
		t.Fatalf("Ben's card did not survive: %+v", open)
	}
	if sg := l.mustPlan().Suggestions[0]; sg.RequestID != out.RequestID {
		t.Errorf("sg-1 left Ben's card: %+v", sg)
	}

	l.approve(out.RequestID)
	if _, err := l.flow.ReadyOutcome(l.ctx, ReadyCall{SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "No Rust", DocID: rewritten,
		Verdicts: []SuggestionVerdict{{ID: "sg-2", Verdict: store.VerdictRejected, Reason: "Out of scope"}}}); err != nil {
		t.Fatalf("an auto revision keeping the decisions Ben approved: %v", err)
	}
	if sg := l.mustPlan().Suggestions[1]; !sg.Decided || sg.DecidedBy != decidedByPlanner {
		t.Errorf("sg-2 = %+v", sg)
	}
}

func TestAutoModeTurnedOffMeanwhileStopsAnAutoRevisionAndPause(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	child, _ := l.child(1, store.StageCoding)
	l.setAuto(true)
	doc := l.showDoc("PLAN-2.md", "# Widgets v2\n")
	c := ReadyCall{SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "Nothing", DocID: doc}
	auto, err := l.flow.decidesItself(l.ctx, *l.task(l.plan.ID), &c)
	if err != nil || !auto {
		t.Fatalf("decidesItself = %v, %v", auto, err)
	}
	items := []request.Item{{Kind: request.ItemDoc, Title: "PLAN-2.md", DocID: doc}}
	l.setAuto(false)
	if err := l.flow.decideRevision(l.ctx, *l.task(l.plan.ID), c, items, nil); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("an auto revision after Ben turned auto mode off: %v", err)
	}
	if l.mustPlan().DocID == doc {
		t.Error("the revision was installed")
	}
	if _, err := l.flow.pause(l.ctx, child.ID, l.plan, "x", autoPaused); !errors.Is(err, validate.ErrInvalid) || l.task(child.ID).Paused() {
		t.Errorf("an auto pause after Ben turned auto mode off: %v", err)
	}
}

func TestThePlannerRecordsARedirect(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	_, sess := l.child(1, store.StageCoding)
	ticket := l.tickets[1].Identifier
	if _, err := l.flow.RedirectChild(l.ctx, PauseCall{SessionID: sess.ID, Ticket: ticket, Reason: "x"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a child redirected itself: %v", err)
	}
	l.setAuto(true)
	if _, err := l.flow.RedirectChild(l.ctx, PauseCall{SessionID: l.planner.ID, Ticket: ticket, Reason: "Serve JSON: the schema landed as JSON"}); err != nil {
		t.Fatal(err)
	}
	if want := "Auto mode: the planner redirected " + ticket + ": Serve JSON: the schema landed as JSON"; !slices.Contains(l.changelog(), want) {
		t.Errorf("changelog lacks %q: %q", want, l.changelog())
	}
}

func (l *livingPlan) mustPlan() *store.Plan {
	l.t.Helper()
	p, err := l.store.GetPlan(l.ctx, l.plan.ID)
	if err != nil {
		l.t.Fatal(err)
	}
	return p
}

func TestRecordedDecisionsKeepTheirWholeText(t *testing.T) {
	t.Parallel()
	doc := func(db string) string {
		return "# Plan\n\n## Decisions\n\n### D-1: Language\n\nGo.\n\n### D-2: Database choice\n\n" + db + "\n\n#### Why\n\nOne file.\n\n" +
			"- D-3: one ticket per endpoint,\n\n  because reviews stay small.\n\n## Risks\n\nNone.\n"
	}
	was, now := recordedDecisions(doc("Use SQLite for storage.")), recordedDecisions(doc("Use Postgres for storage."))
	if was["D-1"] != now["D-1"] || was["D-3"] != now["D-3"] {
		t.Errorf("unchanged decisions differ: %q / %q", was, now)
	}
	if was["D-2"] == now["D-2"] || !strings.Contains(now["D-2"], "Postgres") || !strings.Contains(now["D-2"], "One file.") {
		t.Errorf("D-2 = %q; want its body and subheading", now["D-2"])
	}
	if strings.Contains(was["D-3"], "None.") || !strings.Contains(was["D-3"], "reviews stay small") {
		t.Errorf("D-3 = %q", was["D-3"])
	}
}
