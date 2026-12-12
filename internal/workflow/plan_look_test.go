package workflow

import (
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/plan"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/testkit/fakelinear"
)

// lookTickets is twoTickets with the API marked look.
var lookTickets = strings.Replace(twoTickets, "    blocked_by: [schema]\n", "    blocked_by: [schema]\n    look: true\n", 1)

// lookChildInReview is the plan's look ticket (the API) in the agent review,
// its coder and its reviewer.
func (l *livingPlan) lookChildInReview() (*store.Task, *store.Session, *store.Session) {
	l.t.Helper()
	child, coder := l.child(1, store.StageReview)
	rev, err := l.store.CreateSession(l.ctx, store.Session{TaskID: child.ID, Role: store.SessionRoleReview, Harness: "fake", TmuxName: "tmux-rev-" + child.ID, NativeID: "native-rev-" + child.ID})
	if err != nil {
		l.t.Fatal(err)
	}
	l.startAgentReview(child.ID)
	l.setCoderTurn(coder.ID, store.TurnIdle)
	return child, coder, rev
}

// setCoderTurn sets the session's turn state.
func (l *livingPlan) setCoderTurn(id string, state store.TurnState) {
	l.t.Helper()
	if _, err := l.store.UpdateSession(l.ctx, id, store.EventSessionTurnEnded, func(s *store.Session) error {
		s.TurnState = state
		return nil
	}); err != nil {
		l.t.Fatal(err)
	}
}

// delivered marks every message waiting for the task's sessions delivered,
// as the outbox does before the coder's turn.
func (l *livingPlan) delivered(taskID string) {
	l.t.Helper()
	msgs, err := l.store.ListMessages(l.ctx, store.MessageFilter{TaskID: taskID, State: store.MessagePending})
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

// startAgentReview puts the task in round 1 of the agent review.
func (l *livingPlan) startAgentReview(taskID string) {
	l.t.Helper()
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error {
		return tx.SaveLoop(l.ctx, &store.Loop{TaskID: taskID, Round: 1, Phase: store.LoopPhaseAgent, WaitingOn: store.WaitingOnReviewer})
	}); err != nil {
		l.t.Fatal(err)
	}
}

func TestALookTicketIsFiledAsOneAndStartsWithBeforePROn(t *testing.T) {
	t.Parallel()
	l := newLivingPlanOf(t, lookTickets)
	for i, want := range []bool{false, true} {
		if look, err := l.store.IsLookTicket(l.ctx, l.tickets[i].Identifier); err != nil || look != want {
			t.Fatalf("%s look = %v (%v); want %v", l.tickets[i].Identifier, look, err, want)
		}
	}
	if issue, _ := l.fake.Issue(l.tickets[1].Identifier); !strings.Contains(issue.Description, "## Look\n\nBen looks at this on a running dev server") {
		t.Errorf("the look ticket's description does not tell its coder about the dev server:\n%s", issue.Description)
	}

	schema, _ := l.child(0, store.StageCoding)
	api, _ := l.child(1, store.StageCoding)
	for _, auto := range []bool{false, true} {
		l.setAuto(auto)
		if got, err := l.flow.Settings(l.ctx, schema.ID); err != nil || got != (task.Settings{AgentReview: true}) {
			t.Fatalf("auto %v: the plain ticket has %+v (%v); want no checkpoint", auto, got, err)
		}
		if got, err := l.flow.Settings(l.ctx, api.ID); err != nil || got != (task.Settings{AgentReview: true, BeforePR: true}) {
			t.Fatalf("auto %v: the look ticket has %+v (%v); want before_pr on", auto, got, err)
		}
	}
}

func TestALookTicketWaitsForADevServerThenRaisesALookCardAutoModeLeaves(t *testing.T) {
	t.Parallel()
	l := newLivingPlanOf(t, lookTickets)
	l.setAuto(true)
	child, coder, rev := l.lookChildInReview()

	// A dev server that stopped before the review approved: its port is linked, nothing listens.
	dead := freePort(t)
	if _, err := l.flow.SetLink(l.ctx, coder.ID, fmt.Sprintf("http://localhost:%d", dead), "Dev server"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.flow.Approve(l.ctx, rev.ID, "Looks good."); err != nil {
		t.Fatal(err)
	}
	if open := l.childRequests(child.ID, false); len(open) != 0 {
		t.Fatalf("with a linked port nothing answers on, cards %+v are up; want none", open)
	}
	asked := l.pending(child.ID, MessageLookServer)
	if len(asked) != 1 || !strings.Contains(asked[0].Body, "hopper link http://localhost:<port>") || !strings.Contains(asked[0].Body, fmt.Sprintf("Nothing answers at http://localhost:%d", dead)) {
		t.Fatalf("the coder was sent %+v; want one ask to start and link the dev server, naming the dead link", asked)
	}
	if lp, err := l.store.GetLoop(l.ctx, child.ID); err != nil || lp.Phase != store.LoopPhaseBen || lp.WaitingOn != store.WaitingOnCoder {
		t.Fatalf("loop = %+v (%v); want Ben's review waiting on the coder", lp, err)
	}
	l.delivered(child.ID)
	if v := l.view(child.ID); v.State != task.Waiting || v.Reason != ReasonDevServer || !slices.Contains(v.Waits, store.WaitDevServer) {
		t.Fatalf("state line = %s: %q, waits %v; want waiting: %q on a dev-server wait", v.State, v.Reason, v.Waits, ReasonDevServer)
	}

	// A link off the box does not count either: Ben looks at a server hopper up forwards.
	if _, err := l.flow.SetLink(l.ctx, coder.ID, "https://example.com/docs", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := l.flow.nextRound(l.ctx, coder); err != nil {
		t.Fatal(err)
	}
	if open := l.childRequests(child.ID, false); len(open) != 0 {
		t.Fatalf("with no live dev server, cards %+v are up; want none", open)
	}
	if asked := l.pending(child.ID, MessageLookServer); len(asked) != 0 {
		t.Fatalf("the coder was asked again (%+v); once a round, or a coder that does not link spins turn after turn", asked)
	}
	if v := l.view(child.ID); v.State != task.Waiting || v.Reason != ReasonDevServer {
		t.Fatalf("after a turn without a live link, state line = %s: %q; want still waiting on the dev server", v.State, v.Reason)
	}

	server, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	live := server.Addr().(*net.TCPAddr).Port
	if _, err := l.flow.SetLink(l.ctx, coder.ID, fmt.Sprintf("http://localhost:%d", live), "Dev server"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.flow.nextRound(l.ctx, coder); err != nil {
		t.Fatal(err)
	}
	open := l.childRequests(child.ID, false)
	if len(open) != 1 || open[0].Type != store.RequestReview {
		t.Fatalf("open = %+v; want the look card", open)
	}
	card := payloadOf[request.Review](t, open[0])
	if !card.Look || card.Checkpoint != request.CheckpointBeforePR {
		t.Fatalf("card = %+v; want a before_pr look card", card)
	}
	if waits, err := l.store.ListWaits(l.ctx, store.WaitFilter{TaskID: child.ID}); err != nil || len(waits) != 0 {
		t.Fatalf("waits = %+v (%v) once the look card is up; want the dev server's ended", waits, err)
	}
	if v := l.view(child.ID); v.State != task.NeedsYou {
		t.Fatalf("with the look card up, state line = %s: %q; want it needing Ben", v.State, v.Reason)
	}

	l.now = time.Now().Add(time.Hour)
	if err := l.flow.autoAnswer(l.ctx); err != nil {
		t.Fatal(err)
	}
	if got := l.request(open[0].ID); got.State != store.RequestOpen {
		t.Fatalf("auto mode left the look card %s; it is Ben's", got.State)
	}
	// Turning before_pr off applies to the next card; the open look card stays his.
	if _, err := l.flow.SetSetting(l.ctx, SettingChange{TaskID: child.ID, Setting: task.SettingBeforePR, On: false}); err != nil {
		t.Fatal(err)
	}
	if err := l.flow.autoAnswer(l.ctx); err != nil {
		t.Fatal(err)
	}
	if got := l.request(open[0].ID); got.State != store.RequestOpen {
		t.Fatalf("with before_pr turned off, auto mode left the open look card %s; it is Ben's", got.State)
	}
}

func TestAgentReviewTurnedOnWhileALookTicketWaitsForItsServerEndsTheWait(t *testing.T) {
	t.Parallel()
	l := newLivingPlanOf(t, lookTickets)
	child, coder, rev := l.lookChildInReview()
	if _, err := l.flow.Approve(l.ctx, rev.ID, "Looks good."); err != nil {
		t.Fatal(err)
	}
	if v := l.view(child.ID); v.Reason != ReasonDevServer {
		t.Fatalf("state line = %s: %q; want waiting on the dev server", v.State, v.Reason)
	}
	l.delivered(child.ID)

	if _, err := l.flow.SetSetting(l.ctx, SettingChange{TaskID: child.ID, Setting: task.SettingAgentReview, On: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.flow.nextRound(l.ctx, coder); err != nil {
		t.Fatal(err)
	}
	if lp, err := l.store.GetLoop(l.ctx, child.ID); err != nil || lp.Phase != store.LoopPhaseAgent {
		t.Fatalf("loop = %+v (%v); want a new agent review", lp, err)
	}
	if waits, err := l.store.ListWaits(l.ctx, store.WaitFilter{TaskID: child.ID}); err != nil || len(waits) != 0 {
		t.Fatalf("waits = %+v (%v) once a new agent review started; want the dev server's ended", waits, err)
	}
	if v := l.view(child.ID); v.Reason == ReasonDevServer || len(v.Waits) != 0 {
		t.Fatalf("state line = %s: %q, waits %v; want the agent review's", v.State, v.Reason, v.Waits)
	}
}

func TestAHeldLookCardWhoseServerStoppedWaitsForALiveOne(t *testing.T) {
	t.Parallel()
	l := newLivingPlanOf(t, lookTickets)
	child, coder, rev := l.lookChildInReview()
	server, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	first := fmt.Sprintf("http://localhost:%d", server.Addr().(*net.TCPAddr).Port)
	if _, err := l.flow.SetLink(l.ctx, coder.ID, first, "Dev server"); err != nil {
		t.Fatal(err)
	}
	l.setCoderTurn(coder.ID, store.TurnRunning)
	if _, err := l.flow.Approve(l.ctx, rev.ID, "Looks good."); err != nil {
		t.Fatal(err)
	}
	all := l.childRequests(child.ID, true)
	if len(all) != 1 || all[0].State != store.RequestHeld || !payloadOf[request.Review](t, all[0]).Look {
		t.Fatalf("requests = %+v; want the look card held while the coder's turn runs", all)
	}

	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	l.setCoderTurn(coder.ID, store.TurnIdle)
	if err := l.flow.releaseHeld(l.ctx, child.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got := l.request(all[0].ID); got.State != store.RequestCancelled {
		t.Fatalf("the held look card is %s once its server stopped; want it taken back", got.State)
	}
	asked := l.pending(child.ID, MessageLookServer)
	if len(asked) != 1 || !strings.Contains(asked[0].Body, "Nothing answers at "+first) {
		t.Fatalf("the coder was sent %+v; want the ask for a dev server, naming the stopped one", asked)
	}
	l.delivered(child.ID)

	again, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	if _, err := l.flow.SetLink(l.ctx, coder.ID, fmt.Sprintf("http://localhost:%d", again.Addr().(*net.TCPAddr).Port), "Dev server"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.flow.nextRound(l.ctx, coder); err != nil {
		t.Fatal(err)
	}
	open := l.childRequests(child.ID, false)
	if len(open) != 1 || open[0].State != store.RequestOpen || !payloadOf[request.Review](t, open[0]).Look {
		t.Fatalf("open = %+v; want a new look card for the live server", open)
	}
}

func (l *livingPlan) view(taskID string) TaskView {
	l.t.Helper()
	tk, err := l.store.GetTask(l.ctx, taskID)
	if err != nil {
		l.t.Fatal(err)
	}
	v, err := l.flow.TaskView(l.ctx, *tk)
	if err != nil {
		l.t.Fatal(err)
	}
	return v
}

// freePort is a port on this machine nothing listens on.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func TestATicketFiledLookWithoutAPlanKeepsItsLookThroughIngestAndRefiling(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "  trellis: {path: /src/trellis}\ndefault_repo: hopper\ncheckpoints: {before_pr: auto}\n")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Parent", State: "Backlog"})
	fake.AddLabel("repo:hopper")
	parent, err := r.flow.TrackParent(r.ctx, "ENG-1", "")
	if err != nil {
		t.Fatal(err)
	}
	f := plan.File{Name: "pages", Parent: "ENG-1", Tickets: []plan.Ticket{{ID: "page", Title: "The page", Look: true, AcceptanceCriteria: []string{"it shows"}}}}
	filed, err := r.flow.FilePlan(r.ctx, PlanFiling{File: f})
	if err != nil {
		t.Fatal(err)
	}
	ticket := filed.Tickets[0].Identifier
	lp, issues, err := r.flow.linear.IssueChildren(r.ctx, "ENG-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.flow.ApplyIssues(r.ctx, Seen{Parent: *parent, Linear: lp, Issues: issues}); err != nil {
		t.Fatal(err)
	}
	tasks, err := r.store.ListTasks(r.ctx, store.TaskFilter{})
	if err != nil || len(tasks) != 1 || tasks[0].Ticket != ticket {
		t.Fatalf("tasks = %+v (%v); want %s ingested", tasks, err, ticket)
	}
	if got, err := r.flow.Settings(r.ctx, tasks[0].ID); err != nil || !got.BeforePR {
		t.Fatalf("the look ticket filed without a plan has %+v (%v); want before_pr on, though the config's is auto", got, err)
	}

	if _, err := r.flow.FilePlan(r.ctx, PlanFiling{File: f}); err != nil {
		t.Fatal(err)
	}
	if got, err := r.flow.Settings(r.ctx, tasks[0].ID); err != nil || !got.BeforePR {
		t.Fatalf("filing again dropped the look: %+v (%v)", got, err)
	}
	f.Tickets[0].Look = false
	if _, err := r.flow.FilePlan(r.ctx, PlanFiling{File: f}); err != nil {
		t.Fatal(err)
	}
	if got, err := r.flow.Settings(r.ctx, tasks[0].ID); err != nil || got.BeforePR {
		t.Fatalf("filed again without look, the ticket has %+v (%v); want the config's before_pr", got, err)
	}
}

func TestAPlainPlanTicketShipsWithoutACardOrADevServer(t *testing.T) {
	t.Parallel()
	l := newLivingPlanOf(t, lookTickets)
	child, coder := l.child(0, store.StageReview)
	rev, err := l.store.CreateSession(l.ctx, store.Session{TaskID: child.ID, Role: store.SessionRoleReview, Harness: "fake", TmuxName: "tmux-rev", NativeID: "native-rev"})
	if err != nil {
		t.Fatal(err)
	}
	l.startAgentReview(child.ID)
	if _, err := l.flow.Approve(l.ctx, rev.ID, "Looks good."); err != nil {
		t.Fatal(err)
	}
	if asked := l.pending(child.ID, MessageLookServer); len(asked) != 0 {
		t.Fatalf("a plain ticket's coder %s was asked for a dev server: %+v", coder.ID, asked)
	}
	if open := l.childRequests(child.ID, false); len(open) != 0 {
		t.Fatalf("a plain plan ticket raised %+v; it ships without a card", open)
	}
}
