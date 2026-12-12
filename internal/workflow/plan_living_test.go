package workflow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/plan"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/validate"
)

// livingPlan is a plan whose two tickets are filed, its planner's session,
// and the tracked parent its tickets' tasks go under.
type livingPlan struct {
	*startRig
	fake    *fakelinear.Server
	plan    *store.Task
	planner *store.Session
	parent  string
	tickets []PlanTicketView
}

func newLivingPlan(t *testing.T) *livingPlan {
	t.Helper()
	return newLivingPlanOf(t, twoTickets)
}

// newLivingPlanOf is a living plan that filed tickets, a ticket file.
func newLivingPlanOf(t *testing.T, tickets string) *livingPlan {
	t.Helper()
	r, fake, p := newPlanTaskRig(t)
	r.pollPlans()
	sess := r.liveSession(p.ID)
	r.approve(r.raiseSlicing(sess))
	id, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageFiling, Summary: "Two tickets", Tickets: tickets})
	if err != nil {
		t.Fatal(err)
	}
	r.approve(id)
	r.pollPlans()
	if st := r.task(p.ID).Stage; st != store.StageImplementing {
		t.Fatalf("after filing: %s", st)
	}
	parents, err := r.store.ListParents(r.ctx, store.ParentFilter{})
	if err != nil {
		t.Fatal(err)
	}
	view, err := r.flow.PlanView(r.ctx, *r.task(p.ID))
	if err != nil {
		t.Fatal(err)
	}
	parent := parents[slices.IndexFunc(parents, func(pa store.Parent) bool { return pa.Ticket == p.Ticket })]
	l := &livingPlan{startRig: r, fake: fake, plan: p, planner: sess, parent: parent.ID, tickets: view.Tickets}
	l.plannerRead()
	return l
}

// plannerRead has the planner read every message waiting for it.
func (l *livingPlan) plannerRead() {
	l.t.Helper()
	msgs, err := l.store.ListMessages(l.ctx, store.MessageFilter{TaskID: l.plan.ID, State: store.MessagePending})
	if err != nil {
		l.t.Fatal(err)
	}
	for _, m := range msgs {
		if _, err := l.store.UpdateMessage(l.ctx, m.ID, store.EventMessageDelivered, func(m *store.Message) error {
			m.State = store.MessageDelivered
			return nil
		}); err != nil {
			l.t.Fatal(err)
		}
	}
}

// child makes the task of the plan's ticket i, in stage, with an idle
// session.
func (l *livingPlan) child(i int, stage store.Stage) (*store.Task, *store.Session) {
	l.t.Helper()
	tk := l.tickets[i]
	c, err := l.store.CreateTask(l.ctx, store.Task{Ticket: tk.Identifier, Title: tk.Title, ParentID: l.parent, Stage: stage, Repo: "hopper", Worktree: l.t.TempDir()})
	if err != nil {
		l.t.Fatal(err)
	}
	sess, err := l.store.CreateSession(l.ctx, store.Session{TaskID: c.ID, Role: store.SessionRoleMain, Harness: "fake", TmuxName: "tmux-" + c.ID, NativeID: "native-" + c.ID})
	if err != nil {
		l.t.Fatal(err)
	}
	return c, sess
}

func (l *livingPlan) showDoc(name, body string) string {
	l.t.Helper()
	path := filepath.Join(l.t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		l.t.Fatal(err)
	}
	doc, err := l.flow.Show(l.ctx, l.planner.ID, path, "")
	if err != nil {
		l.t.Fatal(err)
	}
	return doc.ID
}

func (l *livingPlan) pending(taskID string, kind store.MessageKind) []store.Message {
	l.t.Helper()
	msgs, err := l.store.ListMessages(l.ctx, store.MessageFilter{TaskID: taskID, Kind: kind, State: store.MessagePending})
	if err != nil {
		l.t.Fatal(err)
	}
	return msgs
}

func (l *livingPlan) changelog() []string {
	l.t.Helper()
	changes, err := l.store.ListPlanChanges(l.ctx, l.plan.ID)
	if err != nil {
		l.t.Fatal(err)
	}
	var notes []string
	for _, c := range changes {
		notes = append(notes, c.Note)
	}
	return notes
}

const threeTickets = twoTickets + `  - id: cache
    title: The cache
    blocked_by: [api]
    acceptance_criteria: [it caches]
`

func TestSuggestionsWakeThePlannerOnceAndAnApprovedRevisionFilesTheirTickets(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	_, sess := l.child(0, store.StageCoding)

	if _, err := l.flow.Suggest(l.ctx, Suggestion{SessionID: sess.ID, Kind: store.SuggestChange, What: "x", Why: "y"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a change naming no ticket: %v", err)
	}
	if _, err := l.flow.Suggest(l.ctx, Suggestion{SessionID: l.planner.ID, What: "x", Why: "y"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("the planner suggested to itself: %v", err)
	}
	first, err := l.flow.Suggest(l.ctx, Suggestion{SessionID: sess.ID, What: "Cache the widgets", Why: "Reads are slow"})
	if err != nil || first.ID != "sg-1" || first.Kind != store.SuggestTicket || first.FromTicket != l.tickets[0].Identifier {
		t.Fatalf("suggest: %+v, %v", first, err)
	}
	if _, err := l.flow.Suggest(l.ctx, Suggestion{SessionID: sess.ID, Kind: store.SuggestChange, Ticket: strings.ToLower(l.tickets[1].Identifier), What: "Serve JSON", Why: "The schema is JSON"}); err != nil {
		t.Fatal(err)
	}
	if wakes := l.pending(l.plan.ID, MessagePlanSuggested); len(wakes) != 1 || !strings.Contains(wakes[0].Body, "hopper plan suggestions") {
		t.Fatalf("wakes = %+v; want one for both suggestions", wakes)
	}
	open, err := l.flow.OpenSuggestions(l.ctx, l.planner.ID)
	if err != nil || len(open) != 2 || open[1].Ticket != l.tickets[1].Identifier {
		t.Fatalf("open suggestions = %+v, %v", open, err)
	}
	if _, err := l.flow.OpenSuggestions(l.ctx, sess.ID); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a child listed the plan's suggestions: %v", err)
	}
	if !slices.Contains(l.changelog(), l.tickets[0].Identifier+" suggested a new ticket: Cache the widgets") {
		t.Errorf("changelog = %q", l.changelog())
	}

	f, err := plan.Parse([]byte(threeTickets))
	if err != nil {
		t.Fatal(err)
	}
	f.Parent = l.plan.Ticket
	if _, err := l.flow.FilePlan(l.ctx, PlanFiling{File: f}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("filed under the plan's ticket by hand: %v", err)
	}

	doc := l.showDoc("PLAN-2.md", "# Widgets\n\n## Changelog\n\n- sg-1: the cache ticket. sg-2: API ticket serves JSON.\n")
	renamed := strings.Replace(threeTickets, "name: widgets", "name: gadgets", 1)
	if _, err := l.flow.ReadyFor(l.ctx, ReadyCall{SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "x", DocID: doc, Tickets: renamed}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a revision under another name: %v", err)
	}
	if _, err := l.flow.ReadyFor(l.ctx, ReadyCall{SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "x", Tickets: threeTickets}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a revision with no plan doc: %v", err)
	}
	serveJSON := strings.Replace(threeTickets, "title: The API", "title: The JSON API", 1)
	card, err := l.flow.ReadyFor(l.ctx, ReadyCall{SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "Add the cache; the API serves JSON", DocID: doc, Tickets: serveJSON, Answers: []string{"sg-1", "sg-2"}})
	if err != nil {
		t.Fatal(err)
	}
	late, err := l.flow.Suggest(l.ctx, Suggestion{SessionID: sess.ID, Kind: store.SuggestDesign, What: "Drop D-2", Why: "It no longer holds"})
	if err != nil {
		t.Fatal(err)
	}

	l.approve(card)
	if st := l.task(l.plan.ID).Stage; st != store.StageFiling {
		t.Fatalf("after approving a revision with tickets: %s", st)
	}
	l.pollPlans()
	if st := l.task(l.plan.ID).Stage; st != store.StageImplementing {
		t.Fatalf("after filing the revision: %s", st)
	}
	created := l.fake.Created()
	if len(created) != 4 {
		t.Fatalf("created = %v; want the plan's ticket, its two, and the cache", created)
	}
	if cache, _ := l.fake.Issue(created[3]); cache.Title != "The cache" || cache.Parent != l.plan.Ticket {
		t.Errorf("the new ticket = %+v", cache)
	}
	if issue, _ := l.fake.Issue(l.tickets[1].Identifier); issue.Title != "The JSON API" {
		t.Errorf("the API ticket, in Todo with no task started, was not revised: %+v", issue)
	}
	p, err := l.store.GetPlan(l.ctx, l.plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.DocID != doc || !p.Suggestions[0].Decided || !p.Suggestions[1].Decided || p.Suggestions[2].Decided || p.Suggestions[2].RequestID != "" {
		t.Errorf("plan after the revision: doc %s, suggestions %+v", p.DocID, p.Suggestions)
	}
	if late.ID != "sg-3" {
		t.Errorf("late suggestion = %+v", late)
	}
	if !slices.Contains(l.changelog(), "Ben approved the revision; filing its tickets: Add the cache; the API serves JSON") {
		t.Errorf("changelog = %q", l.changelog())
	}

	// A revision with only a doc answers the late suggestion and stays
	// implementing.
	doc3 := l.showDoc("PLAN-3.md", "# Widgets\n\n## Changelog\n\n- sg-3: turned down; D-2 holds.\n")
	card, err = l.flow.ReadyFor(l.ctx, ReadyCall{SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "D-2 stays", DocID: doc3, Answers: []string{"sg-3"}})
	if err != nil {
		t.Fatal(err)
	}
	l.approve(card)
	if st := l.task(l.plan.ID).Stage; st != store.StageImplementing || !strings.Contains(l.lastPending(l.plan.ID), "Ben approved the revision of "+l.plan.Ticket) {
		t.Errorf("after a doc-only revision: %s, %q", st, l.lastPending(l.plan.ID))
	}
	if open, _ := l.flow.OpenSuggestions(l.ctx, l.planner.ID); len(open) != 0 {
		t.Errorf("open after both revisions: %+v", open)
	}
}

func TestThePlannerHearsOfEachTicketThatLands(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	schema, _ := l.child(0, store.StageCoding)
	if _, err := l.flow.PlanRetro(l.ctx, l.planner.ID, l.showDoc("RETRO.md", "# Retro\n")); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a retro with tickets open: %v", err)
	}
	l.pollPlans()
	if landed := l.pending(l.plan.ID, MessagePlanLanded); len(landed) != 0 {
		t.Fatalf("told of a landing before one: %+v", landed)
	}
	l.setStage(schema.ID, store.StageLanded)
	shipTask(t, l.store, schema.ID)
	l.pollPlans()
	l.pollPlans()
	landed := l.pending(l.plan.ID, MessagePlanLanded)
	if len(landed) != 1 || !strings.Contains(landed[0].Body, l.tickets[0].Identifier+" is done") || !strings.Contains(landed[0].Body, "Still open: "+l.tickets[1].Identifier) ||
		!strings.HasSuffix(landed[0].Body, planBriefLine) {
		t.Fatalf("landed messages = %+v", landed)
	}
	if p, _ := l.store.GetPlan(l.ctx, l.plan.ID); !slices.Equal(p.Heard, []string{l.tickets[0].Identifier}) || p.RetroAsked {
		t.Errorf("plan = %+v", p)
	}
}

func TestAPausedChildIsSentNothingUntilItIsResumed(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	child, sess := l.child(0, store.StageCoding)
	ticket := l.tickets[0].Identifier
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error {
		return l.flow.Queue(l.ctx, tx, store.Message{TaskID: child.ID, Role: store.SessionRoleMain, Kind: MessageNudge, Body: nudgeText(ticket)})
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := l.flow.PauseChild(l.ctx, PauseCall{SessionID: sess.ID, Ticket: ticket, Reason: "x"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a child paused itself: %v", err)
	}
	asked, err := l.flow.PauseChild(l.ctx, PauseCall{SessionID: l.planner.ID, Ticket: ticket, Reason: "The schema changed under it"})
	if err != nil || asked.RequestID == "" || l.task(child.ID).Paused() {
		t.Fatalf("the planner's pause: %+v, %v", asked, err)
	}
	if _, _, err := l.flow.Answer(l.ctx, asked.RequestID, request.Answer{Option: optionPause}); err != nil {
		t.Fatal(err)
	}
	paused := l.task(child.ID)
	if !paused.Paused() || paused.PauseReason != "The schema changed under it" || !strings.Contains(l.lastPending(l.plan.ID), "Ben paused "+ticket) {
		t.Fatalf("after Ben's Pause: %+v, planner told %q", paused, l.lastPending(l.plan.ID))
	}
	if v := l.view(child.ID); v.Reason != "Paused: The schema changed under it" {
		t.Errorf("the page's reason = %q", v.Reason)
	}
	if handled, err := l.flow.pausedHere(l.ctx, sess); err != nil || !handled {
		t.Errorf("the paused task's turn end went on: %v, %v", handled, err)
	}

	if err := l.flow.Deliver(l.ctx); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(l.sent, func(s string) bool { return strings.HasPrefix(s, sess.ID) }) {
		t.Fatalf("sent to a paused task: %q", l.sent)
	}
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error {
		return l.flow.Queue(l.ctx, tx, store.Message{TaskID: child.ID, Role: store.SessionRoleMain, Kind: MessageSend, Body: "Ben here"})
	}); err != nil {
		t.Fatal(err)
	}
	if err := l.flow.Deliver(l.ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(l.sent, sess.ID+": Ben here") || len(l.sent) != 1 {
		t.Errorf("Ben's own message, past the held nudge: %q", l.sent)
	}

	if _, err := l.flow.ResumeChild(l.ctx, PauseCall{SessionID: l.planner.ID, Ticket: l.tickets[1].Identifier}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("resumed a ticket with no task: %v", err)
	}
	// A pass that listed the messages while the task was paused, and sends
	// after the resume, must not get ahead of the resume note.
	stale, err := l.store.ListMessages(l.ctx, store.MessageFilter{TaskID: child.ID, State: store.MessagePending})
	if err != nil || len(stale) != 1 || stale[0].Kind != MessageNudge {
		t.Fatalf("pending while paused: %+v, %v", stale, err)
	}
	resumed, err := l.flow.ResumeChild(l.ctx, PauseCall{SessionID: l.planner.ID, Ticket: ticket, Reason: "Use the v2 schema"})
	if err != nil || resumed.Paused() {
		t.Fatalf("resume: %+v, %v", resumed, err)
	}
	if err := l.flow.deliverMessage(l.ctx, stale[0].ID); err != nil {
		t.Fatal(err)
	}
	if len(l.sent) != 1 {
		t.Fatalf("a stale pass sent the held nudge ahead of the resume note: %q", l.sent)
	}
	if msgs := l.pending(child.ID, MessageResumed); len(msgs) != 1 || !strings.Contains(msgs[0].Body, "Use the v2 schema") || !strings.Contains(msgs[0].Body, "The schema changed under it") {
		t.Errorf("resumed message = %+v", msgs)
	}
	if err := l.flow.Deliver(l.ctx); err != nil {
		t.Fatal(err)
	}
	if first := l.sent[len(l.sent)-1]; !strings.HasPrefix(first, sess.ID+": hopper resumed "+ticket) || !strings.Contains(first, "The planner says:\n\nUse the v2 schema") {
		t.Errorf("the first turn after resuming starts with %q", first)
	}
	if slices.Contains(l.sent, sess.ID+": "+nudgeText(ticket)) {
		t.Errorf("the held nudge went ahead of the resume note: %q", l.sent)
	}
	notes := l.changelog()
	if !slices.Contains(notes, "Ben paused "+ticket+": The schema changed under it") || !slices.Contains(notes, "The planner resumed "+ticket+": Use the v2 schema") {
		t.Errorf("changelog = %q", notes)
	}

	// Ben pauses at once; a paused queued task stays out of the start line.
	queued, _ := l.child(1, store.StageQueued)
	if res, err := l.flow.PauseChild(l.ctx, PauseCall{Ticket: l.tickets[1].Identifier, Reason: "Hold on"}); err != nil || res.RequestID != "" || !res.Task.Paused() {
		t.Fatalf("Ben's pause: %+v, %v", res, err)
	}
	line, err := l.flow.startQueue(l.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := line.place[queued.ID]; ok {
		t.Errorf("a paused queued task is in line to start")
	}
	// A pause that lands after the queue was read still stops the start.
	if started, err := l.flow.maybeStart(l.ctx, *queued); err != nil || started || l.task(queued.ID).Stage != store.StageQueued {
		t.Errorf("a paused task started: %v, %v, %s", started, err, l.task(queued.ID).Stage)
	}
	if _, err := l.flow.ResumeChild(l.ctx, PauseCall{Ticket: l.tickets[1].Identifier, Reason: "Go ahead"}); err != nil {
		t.Fatal(err)
	}
	if msgs := l.pending(queued.ID, MessageResumed); len(msgs) != 1 || !strings.Contains(msgs[0].Body, "Ben says:\n\nGo ahead") {
		t.Errorf("the note for a queued ticket: %+v", msgs)
	}
}

func TestAStartWaitsOutItsPlansFilingAndFilingLeavesAStartedTicket(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	schema, _ := l.child(0, store.StageQueued)
	l.flow.setFiling(l.plan.ID, true)
	if started, err := l.flow.maybeStart(l.ctx, *schema); err != nil || started {
		t.Errorf("started while its plan was filing: %v, %v", started, err)
	}
	l.flow.setFiling(l.plan.ID, false)
	if started, err := l.flow.maybeStart(l.ctx, *schema); err != nil || !started {
		t.Fatalf("after the filing: %v, %v", started, err)
	}
	// Linear's move to In Progress failed: the ticket is still in Todo.
	l.fake.SetState(l.tickets[0].Identifier, "Todo")
	f, err := plan.Parse([]byte(strings.Replace(twoTickets, "title: The schema", "title: The new schema", 1)))
	if err != nil {
		t.Fatal(err)
	}
	f.Parent = l.plan.Ticket
	if _, err := l.flow.FilePlan(l.ctx, PlanFiling{File: f, ByPlan: true}); err != nil {
		t.Fatal(err)
	}
	if issue, _ := l.fake.Issue(l.tickets[0].Identifier); issue.Title != l.tickets[0].Title {
		t.Errorf("filing rewrote a started ticket: %+v", issue)
	}
}

func TestALandedTicketUnblocksTheNextBeforeItsCloseCard(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	schema, _ := l.child(0, store.StageCoding)
	api, _ := l.child(1, store.StageQueued)
	l.fake.SetState(l.tickets[0].Identifier, "In Progress")
	l.fake.SetState(l.tickets[1].Identifier, "Todo")
	blockedBy := func() []store.Wait {
		t.Helper()
		parent, err := l.store.GetParent(l.ctx, l.parent)
		if err != nil {
			t.Fatal(err)
		}
		lp, issues, err := l.flow.linear.IssueChildren(l.ctx, l.plan.Ticket, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.flow.ApplyIssues(l.ctx, Seen{Parent: *parent, Linear: lp, Issues: issues}); err != nil {
			t.Fatal(err)
		}
		waits, err := l.store.ListWaits(l.ctx, store.WaitFilter{TaskID: api.ID, Kind: store.WaitBlockedBy})
		if err != nil {
			t.Fatal(err)
		}
		return waits
	}
	if waits := blockedBy(); len(waits) != 1 || waits[0].Key != l.tickets[0].Identifier {
		t.Fatalf("while its blocker is coding: %+v", waits)
	}
	l.setStage(schema.ID, store.StageLanded)
	if waits := blockedBy(); len(waits) != 0 {
		t.Errorf("after its blocker landed on main, with Linear still In Progress: %+v", waits)
	}
}

// TestSuggestionsWakeThePlannerInBatches: a burst of suggestions is one
// wake; one after it waits until 15 minutes after the planner was given that
// wake, however late it was delivered; a wake queued before the planner
// raised its revision is held at delivery until Ben answers it, and one
// while the revision card is open is not queued.
func TestSuggestionsWakeThePlannerInBatches(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	_, sess := l.child(0, store.StageCoding)
	suggest := func(what string) {
		t.Helper()
		if _, err := l.flow.Suggest(l.ctx, Suggestion{SessionID: sess.ID, What: what, Why: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	wakes := func(state store.MessageState) int {
		t.Helper()
		msgs, err := l.store.ListMessages(l.ctx, store.MessageFilter{TaskID: l.plan.ID, Kind: MessagePlanSuggested, State: state})
		if err != nil {
			t.Fatal(err)
		}
		return len(msgs)
	}
	if _, err := l.store.UpdateSession(l.ctx, l.planner.ID, store.EventSessionStarted, func(s *store.Session) error {
		s.TmuxName, s.NativeID, s.TurnState = "tmux-planner", "native-planner", store.TurnIdle
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	deliver := func() {
		t.Helper()
		if err := l.flow.Deliver(l.ctx); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 5 {
		suggest(fmt.Sprintf("idea %d", i))
		l.now = l.now.Add(10 * time.Second)
	}
	if n := wakes(""); n != 1 {
		t.Fatalf("five suggestions in a minute woke the planner %d times", n)
	}

	// The first wake reaches the planner 14 minutes after it was queued.
	l.now = l.now.Add(14 * time.Minute)
	deliver()
	if n := wakes(store.MessageDelivered); n != 1 {
		t.Fatalf("delivered wakes = %d, want 1", n)
	}
	delivered, err := l.store.ListMessages(l.ctx, store.MessageFilter{TaskID: l.plan.ID, Kind: MessagePlanSuggested, State: store.MessageDelivered})
	if err != nil || len(delivered) != 1 {
		t.Fatalf("delivered = %+v, %v", delivered, err)
	}
	read := delivered[0].DeliveredAt
	suggest("a sixth, after the planner read the first")
	l.now = l.now.Add(2 * time.Minute)
	l.pollPlans()
	suggest("a seventh")
	if n := wakes(""); n != 1 {
		t.Fatalf("woke again %d times, 16 minutes after the first was queued but 2 after it was read", n)
	}
	planWakes := func(state store.TimerState) []store.Timer {
		t.Helper()
		timers, err := l.store.ListTimers(l.ctx, store.TimerFilter{OwnerID: l.plan.ID, Kind: store.TimerPlanWake, State: state})
		if err != nil {
			t.Fatal(err)
		}
		return timers
	}
	if pending := planWakes(store.TimerPending); len(pending) != 1 || !pending[0].DueAt.Equal(read.Add(suggestionWakeEvery)) ||
		pending[0].OwnerKind != store.TimerOwnerPlan || pending[0].Reason != "Wake the planner for 2 suggestions" {
		t.Fatalf("plan_wake timers = %+v; want one, due 15 minutes after the first wake was read", pending)
	}
	// The timer, not the plans loop, wakes the planner when they are up,
	// even when the plans loop gets there first.
	l.now = read.Add(suggestionWakeEvery)
	l.pollPlans()
	if n := wakes(store.MessagePending); n != 0 {
		t.Fatalf("the plans loop queued %d wakes for a batch its timer owns", n)
	}
	l.pollTimers()
	if n := wakes(store.MessagePending); n != 1 {
		t.Fatalf("pending wakes = %d; want the sixth's 15 minutes after the first was read", n)
	}
	if fired := planWakes(store.TimerFired); len(fired) != 1 || len(planWakes(store.TimerPending)) != 0 {
		t.Errorf("plan_wake timers after it fired = %+v", planWakes(""))
	}

	// Before that wake is delivered, Ben's turn has the planner raise its
	// revision: the wake waits for his answer.
	doc := l.showDoc("PLAN-2.md", "# Widgets\n\n## Changelog\n\n- sg-1 to sg-6: none taken.\n")
	card, err := l.flow.ReadyFor(l.ctx, ReadyCall{SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "None taken", DocID: doc,
		Answers: []string{"sg-1", "sg-2", "sg-3", "sg-4", "sg-5", "sg-6"}})
	if err != nil {
		t.Fatal(err)
	}
	deliver()
	if n := wakes(store.MessagePending); n != 1 {
		t.Fatalf("pending wakes = %d with the revision card open; want the wake held", n)
	}
	suggest("one while the revision card is up")
	l.now = l.now.Add(time.Hour)
	l.pollPlans()
	if n := wakes(""); n != 2 {
		t.Fatalf("wakes = %d while the revision card was open; want no new one", n)
	}
	l.approve(card)
	deliver()
	if n := wakes(store.MessageDelivered); n != 2 {
		t.Fatalf("delivered wakes = %d once Ben answered the revision; want the held one", n)
	}
}

// TestAMergedTicketInRolloutStillBlocksTheNext: a merge with rollout left
// does not settle the ticket, whatever Linear says, until the coder's
// hopper done moves it on.
func TestAMergedTicketInRolloutStillBlocksTheNext(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	schema, _ := l.child(0, store.StageCoding)
	api, _ := l.child(1, store.StageQueued)
	l.fake.SetState(l.tickets[0].Identifier, "Done")
	l.fake.SetState(l.tickets[1].Identifier, "Todo")
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error {
		_, err := tx.SavePR(l.ctx, store.PR{TaskID: schema.ID, Number: 7, URL: "https://github.com/column/hopper/pull/7", State: store.PRMerged})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	l.setStage(schema.ID, store.StageRollout)
	blockedBy := func() []store.Wait {
		t.Helper()
		parent, err := l.store.GetParent(l.ctx, l.parent)
		if err != nil {
			t.Fatal(err)
		}
		lp, issues, err := l.flow.linear.IssueChildren(l.ctx, l.plan.Ticket, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.flow.ApplyIssues(l.ctx, Seen{Parent: *parent, Linear: lp, Issues: issues}); err != nil {
			t.Fatal(err)
		}
		waits, err := l.store.ListWaits(l.ctx, store.WaitFilter{TaskID: api.ID, Kind: store.WaitBlockedBy})
		if err != nil {
			t.Fatal(err)
		}
		return waits
	}
	if waits := blockedBy(); len(waits) != 1 || waits[0].Key != l.tickets[0].Identifier {
		t.Fatalf("while its blocker rolls out: %+v", waits)
	}
	p, err := l.store.GetPlan(l.ctx, l.plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ended, err := l.flow.planTicketsState(l.ctx, *l.plan, p); err != nil || slices.Contains(ended, l.tickets[0].Identifier) {
		t.Errorf("ended = %v, %v; a ticket rolling out is not ended", ended, err)
	}
	l.setStage(schema.ID, store.StagePR)
	if waits := blockedBy(); len(waits) != 0 {
		t.Errorf("after its rollout: %+v", waits)
	}
}

func TestTheRetroWaitsOnBensDecisionsAndANewTicketCallsItOff(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	schema, sess := l.child(0, store.StageCoding)
	api, _ := l.child(1, store.StageCoding)
	// A card of the daemon's own, such as a turn that ended with no brief,
	// is no decision the retro waits on.
	if _, err := l.store.CreateRequest(l.ctx, store.Request{TaskID: l.plan.ID, SessionID: l.planner.ID, Type: store.RequestReview,
		Payload: []byte(`{"summary":"The turn ended with nothing asked"}`), RaisedBy: store.RaisedByDaemon}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.flow.Suggest(l.ctx, Suggestion{SessionID: sess.ID, What: "Cache the widgets", Why: "Reads are slow"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*store.Task{schema, api} {
		if _, err := l.store.UpdateTask(l.ctx, c.ID, func(t *store.Task) error {
			t.Stage, t.Retro = store.StageLanded, store.RetroDone
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		shipTask(t, l.store, c.ID)
	}
	l.pollPlans()
	if retro := l.pending(l.plan.ID, MessagePlanRetro); len(retro) != 0 {
		t.Fatalf("asked for the retro with a suggestion undecided: %+v", retro)
	}

	doc := l.showDoc("PLAN-2.md", "# Widgets\n\n## Changelog\n\n- sg-1: the cache ticket.\n")
	card, err := l.flow.ReadyFor(l.ctx, ReadyCall{SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "Add the cache", DocID: doc, Tickets: threeTickets, Answers: []string{"sg-1"}})
	if err != nil {
		t.Fatal(err)
	}
	l.pollPlans()
	if retro := l.pending(l.plan.ID, MessagePlanRetro); len(retro) != 0 {
		t.Fatalf("asked for the retro with a revision on Ben's card: %+v", retro)
	}
	// A retro asked before the card (as by an older hopper) is called off
	// by the tickets it files.
	if _, err := l.store.UpdatePlan(l.ctx, l.plan.ID, "", func(p *store.Plan) error { p.RetroAsked = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error {
		return l.flow.Queue(l.ctx, tx, store.Message{TaskID: l.plan.ID, Role: store.SessionRoleMain, Kind: MessagePlanRetro, Body: "write the retro"})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.flow.PlanRetro(l.ctx, l.planner.ID, l.showDoc("RETRO.md", "# Retro\n")); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a retro with a card open: %v", err)
	}
	l.approve(card)
	if retro := l.pending(l.plan.ID, MessagePlanRetro); len(retro) != 0 {
		t.Errorf("the retro asked is still queued after a revision filed a ticket: %+v", retro)
	}
	if p, _ := l.store.GetPlan(l.ctx, l.plan.ID); p.RetroAsked {
		t.Errorf("the plan still has its retro asked")
	}
	l.pollPlans()
	if st := l.task(l.plan.ID).Stage; st != store.StageImplementing {
		t.Fatalf("after filing: %s", st)
	}
	l.pollPlans()
	if retro := l.pending(l.plan.ID, MessagePlanRetro); len(retro) != 0 {
		t.Errorf("asked for the retro with the cache ticket open: %+v", retro)
	}
	created := l.fake.Created()
	l.fake.SetState(created[len(created)-1], "Done")
	l.now = l.now.Add(l.flow.config().Linear.Poll)
	l.pollPlans()
	if retro := l.pending(l.plan.ID, MessagePlanRetro); len(retro) != 1 {
		t.Fatalf("once the cache ticket is done, retro messages = %+v", retro)
	}
	if _, err := l.flow.PlanRetro(l.ctx, l.planner.ID, l.showDoc("RETRO-2.md", "# Retro\n")); err != nil {
		t.Fatal(err)
	}
	if st := l.task(l.plan.ID).Stage; st != store.StageDone {
		t.Errorf("after the retro: %s", st)
	}
}

func TestARevisionDecidesOnlyTheSuggestionsItAnswers(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	_, sess := l.child(0, store.StageCoding)
	for _, what := range []string{"Cache the widgets", "Page the list"} {
		if _, err := l.flow.Suggest(l.ctx, Suggestion{SessionID: sess.ID, What: what, Why: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	doc := l.showDoc("PLAN-2.md", "# Widgets\n\n## Changelog\n\n- sg-1: no cache.\n")
	if _, err := l.flow.ReadyFor(l.ctx, ReadyCall{SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "x", DocID: doc, Answers: []string{"sg-9"}}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("answered a suggestion there is not: %v", err)
	}
	card, err := l.flow.ReadyFor(l.ctx, ReadyCall{SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "No cache", DocID: doc, Answers: []string{"sg-1"}})
	if err != nil {
		t.Fatal(err)
	}
	l.approve(card)
	open, err := l.flow.OpenSuggestions(l.ctx, l.planner.ID)
	if err != nil || len(open) != 1 || open[0].ID != "sg-2" || open[0].RequestID != "" {
		t.Errorf("open after a revision that answered sg-1: %+v, %v", open, err)
	}
}
