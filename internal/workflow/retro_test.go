package workflow

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/validate"
)

// takeRetro plays the coder's retro on the task: it reads the retro prompt
// hopper queued, does during, and ends its turn.
func takeRetro(t *testing.T, st *store.Store, flow *Service, taskID string, during func(sess *store.Session)) {
	t.Helper()
	ctx := context.Background()
	sessions, err := st.ListSessions(ctx, store.SessionFilter{TaskID: taskID})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(sessions, func(s store.Session) bool { return s.Role == store.SessionRoleMain })
	if i < 0 {
		t.Fatalf("%s has no coder to take the retro", taskID)
	}
	sess := sessions[i]
	msgs, err := st.ListMessages(ctx, store.MessageFilter{TaskID: taskID, Kind: MessageRetro, State: store.MessagePending})
	if err != nil || len(msgs) != 1 {
		t.Fatalf("pending retro prompts = %+v, %v; want one", msgs, err)
	}
	// The coder reads what came before the prompt too, as the outbox would
	// deliver it.
	pending, err := st.ListMessages(ctx, store.MessageFilter{TaskID: taskID, Role: store.SessionRoleMain, State: store.MessagePending})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range pending {
		if _, err := st.UpdateMessage(ctx, m.ID, store.EventMessageDelivered, func(m *store.Message) error {
			m.State = store.MessageDelivered
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.UpdateSession(ctx, sess.ID, store.EventSessionTurnStarted, func(s *store.Session) error {
		s.Turn++
		s.TurnState = store.TurnRunning
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if during != nil {
		during(&sess)
	}
	if _, err := st.UpdateSession(ctx, sess.ID, store.EventSessionTurnEnded, func(s *store.Session) error {
		s.TurnState = store.TurnIdle
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := flow.AfterTurnEnd(ctx, sess.ID); err != nil {
		t.Fatalf("after the retro's turn: %v", err)
	}
}

func TestALandedTaskClosesOnlyAfterItsRetro(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsOnly)
	h.toLanding()
	sha := o.Commit("main", "ENG-1: t", map[string]string{"feature.txt": "x\n"})
	if _, err := h.flow.Landed(h.ctx, h.sess.ID, sha); err != nil {
		t.Fatalf("landed: %v", err)
	}
	if open := h.open(); len(open) != 0 {
		t.Fatalf("open while the retro runs = %+v, want the close card held", open)
	}
	got := h.pending(store.SessionRoleMain)
	prompt := got[len(got)-1]
	if prompt.Kind != MessageRetro || !strings.HasPrefix(prompt.Body, "Use the `retro` skill for Linear issue ENG-1") ||
		!strings.Contains(prompt.Body, "no parent") || !strings.Contains(prompt.Body, "`hopper retro hopper`") {
		t.Errorf("retro prompt = %s: %s", prompt.Kind, prompt.Body)
	}

	// The land turn ends with the prompt still waiting: that is not the retro.
	h.startTurn(h.sess.ID)
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if open := h.open(); len(open) != 0 {
		t.Fatalf("open after the land turn = %+v, want the close card still held", open)
	}

	takeRetro(t, h.store, h.flow, h.task.ID, nil)
	open := h.open()
	if len(open) != 1 || open[0].Type != store.RequestClose {
		t.Fatalf("open after a retro of nothing = %+v, want only the close card", open)
	}
	if c := payloadOf[request.Close](t, open[0]); c.Landed == nil || c.Landed.SHA != sha {
		t.Errorf("close card = %+v", c)
	}
	if task := h.task0(); task.Retro != store.RetroDone || task.HeldClose != "" {
		t.Errorf("task retro = %q, held %q", task.Retro, task.HeldClose)
	}
	h.coderTurn()
	if open := h.open(); len(open) != 1 {
		t.Errorf("open after another turn = %+v, want the one close card", open)
	}
	if msgs, err := h.store.ListMessages(h.ctx, store.MessageFilter{TaskID: h.task.ID, Kind: MessageRetro}); err != nil || len(msgs) != 1 {
		t.Errorf("retro prompts = %d, %v; want exactly one", len(msgs), err)
	}
}

func noteStates(r *prRig, source store.NoteSource) []string {
	r.t.Helper()
	var states []string
	for _, n := range r.notes(source) {
		states = append(states, n[strings.LastIndex(n, " ")+1:])
	}
	return states
}

func (h *harness) task0() *store.Task {
	h.t.Helper()
	t, err := h.store.GetTask(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	return t
}

func TestWithNoLiveCoderTheCloseCardIsRaisedAtOnce(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	if err := r.flow.stopSessions(r.ctx, r.task.ID); err != nil {
		t.Fatal(err)
	}
	r.apply(openPR(func(s *pr.Status) { s.State = pr.Merged }))
	r.only(store.RequestClose)
	if got := r.task0(r.task.ID).Retro; got != "" {
		t.Errorf("retro = %q, want none asked", got)
	}
}

// retroRig is a task whose PR merged, under a tracked parent issue, with
// the hopper project tracked.
func newRetroRig(t *testing.T) *prRig {
	t.Helper()
	r := newPRRig(t, "reviewers: skip")
	r.linear.AddIssue(fakelinear.Issue{Identifier: "ENG-100", Title: "Infra"})
	r.linear.AddProject(fakelinear.Project{ID: "proj-hopper", SlugID: "a1b2c3d4e5f6", Name: "hopper"})
	r.linear.AddLabel("repo:hopper")
	parent, err := r.flow.TrackParent(r.ctx, "ENG-100", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.UpdateTask(r.ctx, r.task.ID, func(t *store.Task) error {
		t.ParentID = parent.ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r.apply(openPR(func(s *pr.Status) { s.State = pr.Merged }))
	if open := r.open(); len(open) != 0 {
		t.Fatalf("open once merged = %+v, want the close card held for the retro", open)
	}
	r.apply(openPR(func(s *pr.Status) { s.State = pr.Merged }))
	if open := r.open(); len(open) != 0 {
		t.Fatalf("open on the next look = %+v, want the close card still held", open)
	}
	return r
}

func TestARetrosFindingsComeToBenOnACardEachAndAreFiledOnApproval(t *testing.T) {
	t.Parallel()
	r := newRetroRig(t)
	prompt := r.pending(MessageRetro)
	if len(prompt) != 1 || !strings.Contains(prompt[0].Body, "`hopper retro follow-up`") || !strings.Contains(prompt[0].Body, "under ENG-100") {
		t.Fatalf("retro prompt = %+v", prompt)
	}
	sess := r.liveSession(r.task.ID)
	_, err := r.flow.AddRetroItem(r.ctx, RetroItem{SessionID: sess.ID, Kind: RetroHopper, Title: "x"})
	wantInvalid(t, err, `project "hopper" is not tracked`)
	if _, err := r.flow.TrackParent(r.ctx, "https://linear.app/column-na/project/hopper-a1b2c3d4e5f6", ""); err != nil {
		t.Fatal(err)
	}

	takeRetro(t, r.store, r.flow, r.task.ID, func(sess *store.Session) {
		for _, it := range []RetroItem{
			{Kind: RetroFollowUp, Title: "Retry the  webhook", Detail: "It drops on a 502."},
			{Kind: RetroFollowUp, Title: "Delete the old flag"},
			{Kind: RetroFollowUp, Title: "retry the webhook", Detail: "Said twice."},
			{Kind: RetroHopper, Title: "hopper landed refused a short SHA", Detail: "It wanted 7 characters."},
		} {
			it.SessionID = sess.ID
			if _, err := r.flow.AddRetroItem(r.ctx, it); err != nil {
				t.Fatalf("add %q: %v", it.Title, err)
			}
		}
		_, err := r.flow.AddRetroItem(r.ctx, RetroItem{SessionID: sess.ID, Kind: "praise", Title: "x"})
		wantInvalid(t, err, "unknown retro kind")
		if open := r.open(); len(open) != 0 {
			t.Errorf("open during the retro = %+v, want its cards only once it ends", open)
		}
	})
	_, err = r.flow.AddRetroItem(r.ctx, RetroItem{SessionID: sess.ID, Kind: RetroFollowUp, Title: "Too late"})
	wantInvalid(t, err, "is not in one")

	open := r.open()
	if len(open) != 2 || slices.ContainsFunc(open, func(q store.Request) bool { return q.Type != store.RequestQuestion }) {
		t.Fatalf("open after the retro = %+v, want its two cards and the close card held", open)
	}
	followUps, hopper := payloadOf[request.Question](t, open[0]), payloadOf[request.Question](t, open[1])
	if followUps.Action != request.ActionRetroFollowUps || len(followUps.Notes) != 2 ||
		followUps.Text != "File 2 follow-ups from ENG-1 under ENG-100? Retry the webhook; Delete the old flag" {
		t.Errorf("follow-ups card = %+v", followUps)
	}
	if hopper.Action != request.ActionRetroHopper || len(hopper.Notes) != 1 || !strings.HasPrefix(hopper.Text, "File 1 finding about hopper from ENG-1?") {
		t.Errorf("hopper card = %+v", hopper)
	}

	if err := r.answer(open[0].ID, request.Answer{Option: 1}); err != nil {
		t.Fatalf("file the follow-ups: %v", err)
	}
	created := r.linear.Created()
	if len(created) != 2 {
		t.Fatalf("created = %v, want the two follow-ups", created)
	}
	first, _ := r.linear.Issue(created[0])
	if first.Title != "Retry the webhook" || first.Parent != "ENG-100" || first.State != "Backlog" ||
		!slices.Equal(first.Labels, []string{"repo:hopper"}) || first.Description != "It drops on a 502.\n\nFound in the retro of ENG-1." {
		t.Errorf("filed = %+v", first)
	}
	if got := noteStates(r, NoteRetroFollowUp); !slices.Equal(got, []string{"sent", "sent"}) {
		t.Errorf("follow-up notes = %v, want both sent", got)
	}
	if open := r.open(); len(open) != 1 || open[0].Type != store.RequestQuestion {
		t.Fatalf("open = %+v, want the hopper card and the close card still held", open)
	}

	if err := r.answer(open[1].ID, request.Answer{Option: 2}); err != nil {
		t.Fatalf("don't file the hopper finding: %v", err)
	}
	if got := r.linear.Created(); len(got) != 2 {
		t.Errorf("created = %v, want nothing more", got)
	}
	if got := noteStates(r, NoteRetroHopper); !slices.Equal(got, []string{"dismissed"}) {
		t.Errorf("hopper notes = %v", got)
	}
	r.only(store.RequestClose)
	r.apply(openPR(func(s *pr.Status) { s.State = pr.Merged }))
	r.only(store.RequestClose)
}

func TestHopperFindingsAreFiledInTheHopperProject(t *testing.T) {
	t.Parallel()
	r := newRetroRig(t)
	if _, err := r.flow.TrackParent(r.ctx, "a1b2c3d4e5f6", ""); err != nil {
		t.Fatal(err)
	}
	takeRetro(t, r.store, r.flow, r.task.ID, func(sess *store.Session) {
		if _, err := r.flow.AddRetroItem(r.ctx, RetroItem{SessionID: sess.ID, Kind: RetroHopper, Title: "The land skill skips the brief"}); err != nil {
			t.Fatal(err)
		}
	})
	card := r.only(store.RequestQuestion)
	if err := r.answer(card.ID, request.Answer{Option: 1}); err != nil {
		t.Fatal(err)
	}
	created := r.linear.Created()
	if len(created) != 1 {
		t.Fatalf("created = %v", created)
	}
	if got, _ := r.linear.Issue(created[0]); got.Project != "proj-hopper" || got.Parent != "" || got.State != "Backlog" || got.Description != "Found in the retro of ENG-1." {
		t.Errorf("filed = %+v", got)
	}
	r.only(store.RequestClose)
}

func TestReadyCloseWaitsForTheRetroToo(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	if err := r.store.InTx(r.ctx, func(tx store.Tx) error {
		_, err := tx.SavePR(r.ctx, store.PR{TaskID: r.task.ID, Number: 7, URL: "https://github.com/column/hopper/pull/7", State: store.PRMerged})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sess := r.liveSession(r.task.ID)
	id, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageClose, Summary: "Shipped it."})
	if err != nil || id != "" {
		t.Fatalf("ready close = %q, %v; want the card held", id, err)
	}
	if open := r.open(); len(open) != 0 {
		t.Fatalf("open = %+v, want the close card held for the retro", open)
	}
	takeRetro(t, r.store, r.flow, r.task.ID, nil)
	if c := payloadOf[request.Close](t, r.only(store.RequestClose)); !strings.HasSuffix(c.Comment, "Shipped it.") {
		t.Errorf("close card = %+v", c)
	}
	id, err = r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageClose, Summary: "Shipped it, really."})
	if err != nil || id == "" {
		t.Fatalf("ready close after the retro = %q, %v; want a card", id, err)
	}
	if c := payloadOf[request.Close](t, r.only(store.RequestClose)); !strings.HasSuffix(c.Comment, "Shipped it, really.") {
		t.Errorf("close card after the retro = %+v", c)
	}
}

func TestThePlanWaitsForItsLastChildsRetroAndWhatItSuggests(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	l.reconfigure("repos:\n  hopper: {path: %s, land: main, land_command: make land, deploy_command: make deploy-local}\n", l.origin.Clone)
	schema, _ := l.child(0, store.StageClosed)
	api, sess := l.child(1, store.StageLanded)
	// Landed records this for a repo that deploys; the retro waits for the deploy.
	if _, err := l.store.UpdateTask(l.ctx, api.ID, func(t *store.Task) error {
		t.LandedSHA = strings.Repeat("b", 40)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	planWaits := func(when string, apiDone bool) {
		t.Helper()
		l.pollPlans()
		if p, _ := l.store.GetPlan(l.ctx, l.plan.ID); !slices.Contains(p.Heard, schema.Ticket) || slices.Contains(p.Heard, api.Ticket) != apiDone || p.RetroAsked {
			t.Fatalf("%s: plan = %+v; want the schema heard, the API heard %v, and no retro asked", when, p, apiDone)
		}
		if _, err := l.flow.PlanRetro(l.ctx, l.planner.ID, l.showDoc("RETRO.md", "# Retro\n")); !errors.Is(err, validate.ErrInvalid) {
			t.Fatalf("%s: the plan's retro: %v", when, err)
		}
	}
	// A landed ticket is shipping until its deploy.
	planWaits("landed, not yet deployed", false)
	if _, err := l.flow.Deployed(l.ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	if got := l.task(api.ID).Retro; got != store.RetroAsked {
		t.Fatalf("retro after the deploy = %q", got)
	}
	planWaits("during the child's retro", true)

	takeRetro(t, l.store, l.flow, api.ID, func(sess *store.Session) {
		if _, err := l.flow.Suggest(l.ctx, Suggestion{SessionID: sess.ID, What: "Cache the widgets", Why: "Found in the retro"}); err != nil {
			t.Fatal(err)
		}
	})
	l.pollPlans()
	if retro := l.pending(l.plan.ID, MessagePlanRetro); len(retro) != 0 {
		t.Fatalf("asked for the plan's retro with the child's suggestion undecided: %+v", retro)
	}
	doc := l.showDoc("PLAN-2.md", "# Widgets\n\n## Changelog\n\n- sg-1: the cache ticket.\n")
	if _, err := l.flow.ReadyFor(l.ctx, ReadyCall{SessionID: l.planner.ID, Stage: request.StageRevision, Summary: "Add the cache", DocID: doc, Tickets: threeTickets, Answers: []string{"sg-1"}}); err != nil {
		t.Fatalf("the planner takes the suggestion to Ben: %v", err)
	}
	if st := l.task(l.plan.ID).Stage; st != store.StageImplementing {
		t.Errorf("plan = %s, want still implementing", st)
	}
}

func TestAPlansTicketClosesAfterItsRetroWithNoCard(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	l.stopsSessions()
	child, sess := l.child(0, store.StageLanded)
	_, err := l.flow.AddRetroItem(l.ctx, RetroItem{SessionID: sess.ID, Kind: RetroFollowUp, Title: "x"})
	wantInvalid(t, err, "is not in one")

	sha := strings.Repeat("a", 40)
	step, err := l.flow.closeAfterRetro(l.ctx, *child, &request.Close{Ticket: child.Ticket, Key: "close:landed:" + sha, Landed: &request.Landed{SHA: sha}, Comment: "Landed on main."})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error { return step.step()(l.ctx, tx) }); err != nil {
		t.Fatal(err)
	}
	prompt := l.pending(child.ID, MessageRetro)
	if len(prompt) != 1 || !strings.Contains(prompt[0].Body, "`hopper plan suggest`") || !strings.Contains(prompt[0].Body, l.plan.Ticket) ||
		!strings.Contains(prompt[0].Body, "hopper closes the ticket once this turn ends") || strings.Contains(prompt[0].Body, "card") {
		t.Fatalf("retro prompt = %+v", prompt)
	}

	takeRetro(t, l.store, l.flow, child.ID, func(sess *store.Session) {
		added, err := l.flow.AddRetroItem(l.ctx, RetroItem{SessionID: sess.ID, Kind: RetroFollowUp, Title: "Cache the widgets", Detail: "Every page reads them."})
		if err != nil || added.ID != "sg-1" || added.To != "a suggestion to the plan "+l.plan.Ticket {
			t.Fatalf("follow-up = %+v, %v; want a suggestion to the plan", added, err)
		}
		added, err = l.flow.AddRetroItem(l.ctx, RetroItem{SessionID: sess.ID, Kind: RetroHopper, Title: "The land skill skips the brief"})
		if err != nil || added.To != "filed in the hopper project's Backlog once your retro ends" {
			t.Fatalf("finding = %+v, %v", added, err)
		}
		// hopper plan suggest, the command the retro prompt names, makes
		// the same suggestion and the same record.
		if _, err := l.flow.Suggest(l.ctx, Suggestion{SessionID: sess.ID, What: "Drop the old flag", Why: "Found in the retro"}); err != nil {
			t.Fatal(err)
		}
	})
	if open := l.childRequests(child.ID, false); len(open) != 0 {
		t.Fatalf("open after the retro = %+v, want no card", open)
	}
	l.pollPlans()

	if got := l.task(child.ID); got.Stage != store.StageClosed || got.HeldClose != "" {
		t.Fatalf("task = %s, held %q; want closed", got.Stage, got.HeldClose)
	}
	all := l.childRequests(child.ID, true)
	if len(all) != 4 {
		t.Fatalf("requests = %+v, want two follow-up cards, the findings card and the close card, all answered", all)
	}
	for i, sg := range []string{"sg-1", "sg-2"} {
		followUp := answeredByAuto(t, l.store, all[i].ID, store.RequestQuestion, 1)
		if q := payloadOf[request.Question](t, *followUp); q.Action != request.ActionRetroFollowUps || !strings.Contains(q.Context, sg) ||
			!strings.HasPrefix(q.Text, "Suggest a new ticket from ENG-2's retro to the plan "+l.plan.Ticket+"?") {
			t.Errorf("follow-up card %s = %+v", sg, q)
		}
	}
	findings := answeredByAuto(t, l.store, all[2].ID, store.RequestQuestion, 1)
	if q := payloadOf[request.Question](t, *findings); q.Action != request.ActionRetroHopper {
		t.Errorf("findings card = %+v", q)
	}
	answeredByAuto(t, l.store, all[3].ID, store.RequestClose, request.OptionClose)
	var filed []string
	for _, id := range l.fake.Created() {
		is, _ := l.fake.Issue(id)
		filed = append(filed, is.Title+" "+is.State)
	}
	if !slices.Contains(filed, "The land skill skips the brief Backlog") {
		t.Errorf("filed = %q, want the finding in Backlog", filed)
	}
	if is, _ := l.fake.Issue(child.Ticket); is.State != l.flow.config().Linear.CloseState || len(is.Comments) != 1 || is.Comments[0].Body != "Landed on main." {
		t.Errorf("%s in Linear = %+v, want %s with the card's comment", child.Ticket, is, l.flow.config().Linear.CloseState)
	}
	p := l.mustPlan()
	if len(p.Suggestions) != 2 || p.Suggestions[0].What != "Cache the widgets" || p.Suggestions[0].Why != "Every page reads them." ||
		p.Suggestions[0].FromTask != child.ID || p.Suggestions[0].Kind != store.SuggestTicket {
		t.Errorf("suggestions = %+v", p.Suggestions)
	}
}

func TestAPlansTicketWithNoCoderClosesWithNoCard(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	l.stopsSessions()
	child, _ := l.child(0, store.StageLanded)
	if err := l.flow.stopSessions(l.ctx, child.ID); err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("a", 40)
	step, err := l.flow.closeAfterRetro(l.ctx, *child, &request.Close{Ticket: child.Ticket, Key: "close:landed:" + sha, Landed: &request.Landed{SHA: sha}})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error { return step.step()(l.ctx, tx) }); err != nil {
		t.Fatal(err)
	}
	if got := l.task(child.ID); got.Retro != "" || got.HeldClose == "" {
		t.Fatalf("retro %q, held %q; want the close held with no retro asked", got.Retro, got.HeldClose)
	}
	l.pollPlans()
	if got := l.task(child.ID); got.Stage != store.StageClosed {
		t.Fatalf("stage = %s, want closed", got.Stage)
	}
	all := l.childRequests(child.ID, true)
	if len(all) != 1 {
		t.Fatalf("requests = %+v, want the close card answered", all)
	}
	answeredByAuto(t, l.store, all[0].ID, store.RequestClose, request.OptionClose)
}

func (l *livingPlan) childRequests(taskID string, closedToo bool) []store.Request {
	l.t.Helper()
	reqs, err := l.store.ListRequests(l.ctx, store.RequestFilter{TaskID: taskID, IncludeClosed: closedToo})
	if err != nil {
		l.t.Fatal(err)
	}
	return reqs
}

// stopsSessions lets the flow stop a task's sessions, as the daemon does.
func (l *livingPlan) stopsSessions() {
	l.flow.stopSessions = func(ctx context.Context, taskID string) error {
		sessions, err := l.store.ListSessions(ctx, store.SessionFilter{TaskID: taskID})
		if err != nil {
			return err
		}
		for _, s := range sessions {
			if _, err := l.store.UpdateSession(ctx, s.ID, store.EventSessionEnded, func(s *store.Session) error {
				s.EndedAt = time.Now()
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	}
}

// heldPlanTicket is a child of the plan whose work landed, its close card
// held for the retro hopper asked its live coder for.
func (l *livingPlan) heldPlanTicket() (*store.Task, *store.Session) {
	l.t.Helper()
	l.stopsSessions()
	child, sess := l.child(0, store.StageLanded)
	sha := strings.Repeat("a", 40)
	step, err := l.flow.closeAfterRetro(l.ctx, *child, &request.Close{Ticket: child.Ticket, Key: "close:landed:" + sha, Landed: &request.Landed{SHA: sha}})
	if err != nil {
		l.t.Fatal(err)
	}
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error { return step.step()(l.ctx, tx) }); err != nil {
		l.t.Fatal(err)
	}
	return child, sess
}

func TestAPlansTicketWaitsForAnAnswerBeforeItCloses(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	child, _ := l.heldPlanTicket()
	var asked *store.Request
	takeRetro(t, l.store, l.flow, child.ID, func(sess *store.Session) {
		var err error
		if asked, err = l.flow.Ask(l.ctx, sess.ID, request.Question{Text: "Drop the old flag now?", Options: []string{"Yes", "Later"}}); err != nil {
			t.Fatal(err)
		}
	})
	l.pollPlans()
	if got := l.task(child.ID); got.Stage == store.StageClosed {
		t.Fatal("closed with Ben's question open")
	}
	if got := l.request(asked.ID); got.State != store.RequestOpen {
		t.Fatalf("question = %s, want it still open", got.State)
	}
	if running, err := l.flow.childRetroRunning(l.ctx, *l.task(l.plan.ID)); err != nil || running != child.Ticket {
		t.Fatalf("the plan sees %q (%v) still running; want %s, whose close is held", running, err, child.Ticket)
	}
	if _, _, err := l.flow.Answer(l.ctx, asked.ID, request.Answer{Option: 1}); err != nil {
		t.Fatal(err)
	}
	l.pollPlans()
	if got := l.task(child.ID); got.Stage != store.StageClosed {
		t.Fatalf("stage = %s once Ben answered, want closed", got.Stage)
	}
}

func TestAPlansTicketReopenedBeforeItClosesStaysOpen(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	child, _ := l.heldPlanTicket()
	takeRetro(t, l.store, l.flow, child.ID, nil)
	read := l.task(child.ID)
	// The coder runs hopper ready coding after the poll read the task.
	if _, err := l.store.UpdateTask(l.ctx, child.ID, func(t *store.Task) error {
		t.Stage, t.HeldClose = store.StageCoding, ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stopped := false
	l.flow.stopSessions = func(context.Context, string) error { stopped = true; return nil }
	if err := l.flow.closePlanTicket(l.ctx, *read); err != nil {
		t.Fatal(err)
	}
	if got := l.task(child.ID); got.Stage != store.StageCoding || stopped {
		t.Fatalf("stage = %s, sessions stopped %v; want the reopened task left alone", got.Stage, stopped)
	}
	if all := l.childRequests(child.ID, true); len(all) != 0 {
		t.Fatalf("requests = %+v, want none", all)
	}
}

func TestAFailedFilingWaitsForBenEvenInAutoMode(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	child, _ := l.heldPlanTicket()
	l.setAuto(true)
	takeRetro(t, l.store, l.flow, child.ID, func(sess *store.Session) {
		if _, err := l.flow.AddRetroItem(l.ctx, RetroItem{SessionID: sess.ID, Kind: RetroHopper, Title: "The land skill skips the brief"}); err != nil {
			t.Fatal(err)
		}
	})
	linear := l.flow.linear
	l.flow.linear = nil
	l.pollPlans()
	l.flow.linear = linear
	open := l.childRequests(child.ID, false)
	if len(open) != 1 || payloadOf[request.Question](t, open[0]).Action != request.ActionRetroHopper {
		t.Fatalf("open = %+v, want the findings card for Ben", open)
	}
	l.now = time.Now().Add(time.Hour)
	l.pollPlans()
	if got := l.request(open[0].ID); got.State != store.RequestOpen {
		t.Fatalf("the failed filing's card is %s; it waits for Ben in auto mode too", got.State)
	}
	if got := l.task(child.ID); got.Stage == store.StageClosed {
		t.Fatal("closed with the findings unfiled")
	}
}

func TestReadyWaitsWhileHopperClosesAPlansTicket(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	child, sess := l.heldPlanTicket()
	takeRetro(t, l.store, l.flow, child.ID, nil)
	stop := l.flow.stopSessions
	var readyErr error
	held := ""
	l.flow.stopSessions = func(ctx context.Context, taskID string) error {
		// The coder moves the task on while hopper is closing it.
		_, readyErr = l.flow.ReadyFor(ctx, ReadyCall{SessionID: sess.ID, Stage: request.StageCoding})
		held = l.task(taskID).HeldClose
		return stop(ctx, taskID)
	}
	l.pollPlans()
	wantInvalid(t, readyErr, "hopper is closing "+child.ID)
	if held == "" {
		t.Error("the held close was gone while the close ran; a close cut short there could not be tried again")
	}
	if got := l.task(child.ID); got.Stage != store.StageClosed || got.HeldClose != "" {
		t.Fatalf("task = %s, held %q; want closed", got.Stage, got.HeldClose)
	}
}
