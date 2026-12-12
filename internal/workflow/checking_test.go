package workflow

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/checks"
	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
)

// withSessionSeams has stopping a task's sessions end them in the store,
// and starting its coder record a new one, which becomes h.sess.
func (h *harness) withSessionSeams() {
	h.t.Helper()
	h.flow.stopSessions = func(ctx context.Context, taskID string) error {
		live, err := h.store.ListSessions(ctx, store.SessionFilter{TaskID: taskID})
		if err != nil {
			return err
		}
		for _, sess := range live {
			if _, err := h.store.UpdateSession(ctx, sess.ID, store.EventSessionEnded, func(s *store.Session) error {
				s.EndedAt = time.Now()
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	}
	h.flow.startSession = func(ctx context.Context, taskID string) (*store.Session, error) {
		sess, err := h.store.CreateSession(ctx, store.Session{TaskID: taskID, Role: store.SessionRoleMain, Harness: "fake",
			TmuxName: "hopper-" + taskID, NativeID: "native-" + taskID, TurnState: store.TurnIdle})
		if err == nil {
			h.sess = sess
		}
		return sess, err
	}
}

// closedWithLaterCheck is a ticket landed, deployed and closed from its
// close card, with a check at deploy+2h still to run.
func (h *harness) closedWithLaterCheck(what string) *store.Check {
	h.t.Helper()
	return h.closedWithLaterChecks(what)[0]
}

// closedWithLaterChecks is closedWithLaterCheck with a deploy+2h check for
// each of whats.
func (h *harness) closedWithLaterChecks(whats ...string) []*store.Check {
	h.t.Helper()
	h.withSessionSeams()
	var cs []*store.Check
	for _, what := range whats {
		cs = append(cs, h.addCheck(what, 2*time.Hour))
	}
	h.landAndDeploy()
	takeRetro(h.t, h.store, h.flow, h.task.ID, nil)
	open := h.open()
	i := slices.IndexFunc(open, func(r store.Request) bool { return r.Type == store.RequestClose })
	if i < 0 {
		h.t.Fatalf("open = %+v, want the close card", open)
	}
	h.answer(open[i].ID, request.OptionClose)
	if tk := h.task0(); tk.Stage != store.StageClosed {
		h.t.Fatalf("after the close card: stage %s", tk.Stage)
	}
	return cs
}

// comeDue makes check c's timer due now.
func (h *harness) comeDue(c *store.Check) {
	h.t.Helper()
	timerID := h.check(c.ID).TimerID
	if err := h.store.InTx(h.ctx, func(tx store.Tx) error {
		_, err := tx.UpdateTimer(h.ctx, timerID, func(tm *store.Timer) error {
			tm.DueAt = time.Now().Add(-time.Minute)
			return nil
		})
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
}

// readAll delivers the coder's pending messages, as its idle session reads
// them.
func (h *harness) readAll() {
	h.t.Helper()
	for range 10 {
		if len(h.pending(store.SessionRoleMain)) == 0 {
			return
		}
		if err := h.deliver(); err != nil {
			h.t.Fatal(err)
		}
	}
	h.t.Fatalf("messages left unread: %+v", h.pending(store.SessionRoleMain))
}

// checkerStarted reopens the closed ticket for its due check and starts its
// checker, with the cap already full.
func (h *harness) checkerStarted(c *store.Check) {
	h.t.Helper()
	if h.check(c.ID).State == checks.Waiting {
		h.comeDue(c)
		h.pollTimers()
	}
	if _, err := h.store.CreateTask(h.ctx, store.Task{Title: "fills the cap", Stage: store.StageCoding}); err != nil {
		h.t.Fatal(err)
	}
	h.flow.cfg.Concurrency = 1
	if err := h.flow.PollStarts(h.ctx); err != nil {
		h.t.Fatalf("poll starts: %v", err)
	}
	if live, err := h.store.ListSessions(h.ctx, store.SessionFilter{TaskID: h.task.ID}); err != nil || len(live) != 1 {
		h.t.Fatalf("live sessions after the start = %+v, %v; want the checker", live, err)
	}
}

// TestALaterCheckReopensTheClosedTicketAndAPassClosesItQuietly (T-6): a
// done ticket with a deploy+2h check is closed and holds nothing; when the
// check comes due it is checking, with the check's message, and gets a
// checker past the full cap in a scratch worktree at origin's head, with no
// kickoff. The pass closes it again with no card, retro or comment, and
// removes the worktree.
func TestALaterCheckReopensTheClosedTicketAndAPassClosesItQuietly(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	c := h.closedWithLaterCheck("the nightly job ran")
	if got := h.step(); got != task.StepDone {
		t.Errorf("closed with a later check: step = %q", got)
	}
	q, err := h.flow.startQueue(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.line) != 0 || len(q.checking) != 0 {
		t.Errorf("the start line holds a closed ticket with a later check: %+v", q)
	}
	if held, err := h.flow.held(h.ctx, h.task.ID); err != nil || held {
		t.Errorf("held = %v, %v; a pending check holds nothing", held, err)
	}
	kickoffs := len(h.messagesOf(store.MessageKickoff))

	h.comeDue(c)
	h.pollTimers()
	tk := h.task0()
	if tk.Stage != store.StageChecking || !tk.ClosedAt.IsZero() || tk.Worktree != "" {
		t.Fatalf("after the check came due: stage %s, closed at %v, worktree %q", tk.Stage, tk.ClosedAt, tk.Worktree)
	}
	if got := h.check(c.ID); got.State != checks.Running {
		t.Errorf("check = %s, want running", got.State)
	}
	if got := h.step(); got != task.StepValidating {
		t.Errorf("checking: step = %q", got)
	}
	sent := h.pendingOf(MessageChecks)
	if len(sent) != 1 || !strings.HasPrefix(sent[0].Body, "Checking: ENG-1 is done") || !strings.Contains(sent[0].Body, c.ID) {
		t.Fatalf("check messages = %+v", sent)
	}
	v, err := h.flow.TaskView(h.ctx, *tk)
	if err != nil {
		t.Fatal(err)
	}
	if v.Reason != task.ReasonChecking {
		t.Errorf("view before the checker starts: %q", v.Reason)
	}

	h.checkerStarted(c)
	tk = h.task0()
	if tk.Stage != store.StageChecking || tk.Worktree == "" {
		t.Fatalf("after the start: %+v", tk)
	}
	head, err := git.Run(h.ctx, tk.Worktree, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil || strings.TrimSpace(string(head)) != "HEAD" {
		t.Errorf("the checker's worktree is on %q (%v), want detached", head, err)
	}
	if got := len(h.messagesOf(store.MessageKickoff)); got != kickoffs {
		t.Errorf("kickoffs = %d, want %d: the check's message is the checker's first", got, kickoffs)
	}
	h.readAll()

	if _, err := h.reportCheck(c.ID, true, "the job's log shows its run at 02:00"); err != nil {
		t.Fatal(err)
	}
	if err := h.flow.closeCheckedTickets(h.ctx); err != nil {
		t.Fatal(err)
	}
	tk = h.task0()
	if tk.Stage != store.StageClosed || tk.ClosedAt.IsZero() {
		t.Fatalf("after the pass: stage %s, closed at %v", tk.Stage, tk.ClosedAt)
	}
	if _, err := os.Stat(tk.Worktree); !os.IsNotExist(err) {
		t.Errorf("the scratch worktree is left: %v", err)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("the quiet close raised %+v", open)
	}
	if len(h.pendingOf(MessageRetro)) != 0 {
		t.Error("the quiet close asked for a retro")
	}
	if got := h.step(); got != task.StepDone {
		t.Errorf("closed again: step = %q", got)
	}
}

func (h *harness) messagesOf(kind store.MessageKind) []store.Message {
	h.t.Helper()
	all, err := h.store.ListMessages(h.ctx, store.MessageFilter{TaskID: h.task.ID, Role: store.SessionRoleMain})
	if err != nil {
		h.t.Fatal(err)
	}
	return slices.DeleteFunc(all, func(m store.Message) bool { return m.Kind != kind })
}

// TestAFailedLaterCheckIsBensCall (T-5): a fail on a checking ticket raises
// Ben's card and keeps it validating; Accept counts as a pass and closes it
// quietly.
func TestAFailedLaterCheckIsBensCall(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	c := h.closedWithLaterCheck("the nightly job ran")
	h.checkerStarted(c)
	h.readAll()
	if _, err := h.reportCheck(c.ID, false, "no run in the job's log since the deploy"); err != nil {
		t.Fatal(err)
	}
	card := h.failedCheckCard()
	if q := payloadOf[request.Question](t, card); q.Context != "no run in the job's log since the deploy" {
		t.Errorf("card = %+v", q)
	}
	if err := h.flow.closeCheckedTickets(h.ctx); err != nil {
		t.Fatal(err)
	}
	if tk := h.task0(); tk.Stage != store.StageChecking || h.step() != task.StepValidating {
		t.Fatalf("with a failed check: stage %s, step %s", tk.Stage, h.step())
	}
	h.answer(card.ID, 2)
	if err := h.flow.closeCheckedTickets(h.ctx); err != nil {
		t.Fatal(err)
	}
	if tk := h.task0(); tk.Stage != store.StageClosed || h.check(c.ID).State != checks.Accepted {
		t.Errorf("after Accept: stage %s, check %s", tk.Stage, h.check(c.ID).State)
	}
}

// TestSendingALaterCheckBackQueuesTheTicket (T-5): Send back from checking
// stops the checker, removes its worktree and queues the ticket as its next
// attempt, with the code skill and the evidence in its first message, and
// the check made again for that attempt's deploy.
func TestSendingALaterCheckBackQueuesTheTicket(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	c := h.closedWithLaterCheck("the nightly job ran")
	h.checkerStarted(c)
	h.readAll()
	scratch := h.task0().Worktree
	if _, err := h.reportCheck(c.ID, false, "no run since the deploy"); err != nil {
		t.Fatal(err)
	}
	h.answer(h.failedCheckCard().ID, 1)
	tk := h.task0()
	if tk.Stage != store.StageQueued || tk.Worktree != "" || tk.ShipAttempt != 2 || !tk.ClosedAt.IsZero() {
		t.Fatalf("after Send back: %+v", tk)
	}
	if got := h.step(); got != task.StepTodo {
		t.Errorf("step = %q, want todo", got)
	}
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Errorf("the scratch worktree is left: %v", err)
	}
	if live, err := h.store.ListSessions(h.ctx, store.SessionFilter{TaskID: h.task.ID}); err != nil || len(live) != 0 {
		t.Errorf("live sessions = %+v, %v; want the checker stopped", live, err)
	}
	all, err := h.store.ListChecks(h.ctx, store.CheckFilter{TaskID: h.task.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].State != checks.SentBack || all[1].State != checks.Waiting || !all[1].DueAt.IsZero() {
		t.Fatalf("checks = %+v", all)
	}
	back := h.pendingOf(MessageCheckSentBack)
	if len(back) != 1 {
		t.Fatalf("sent back = %+v", back)
	}
	for _, want := range []string{"`code` skill", "no run since the deploy", all[1].ID} {
		if !strings.Contains(back[0].Body, want) {
			t.Errorf("first message does not say %q:\n%s", want, back[0].Body)
		}
	}
}

// TestACloseRacingAFiringCheckRearmsIt (T-9): a check that fired to the
// coder a close then stopped goes back to waiting, due now, and reopens the
// ticket at the next poll.
func TestACloseRacingAFiringCheckRearmsIt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	c := h.closedWithLaterCheck("the nightly job ran")
	h.checkerStarted(c)
	h.readAll()
	second := h.addCheck("the weekly report went out", time.Hour)
	if _, err := h.reportCheck(c.ID, true, "ran at 02:00"); err != nil {
		t.Fatal(err)
	}
	step, err := h.flow.closeTask(h.ctx, h.task.ID, closeOptions{CloseOptions: CloseOptions{NoLinear: true}, stage: store.StageChecking})
	if err != nil {
		t.Fatal(err)
	}
	// The second check fired before the close's write.
	if err := h.store.InTx(h.ctx, func(tx store.Tx) error {
		_, err := tx.UpdateCheck(h.ctx, second.ID, func(c *store.Check) error {
			c.State = checks.Running
			return nil
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.InTx(h.ctx, step.tx(h.ctx)); err != nil {
		t.Fatal(err)
	}
	if tk := h.task0(); tk.Stage != store.StageClosed {
		t.Fatalf("stage %s, want closed", tk.Stage)
	}
	again := h.check(second.ID)
	if again.State != checks.Waiting || again.TimerID == second.TimerID {
		t.Fatalf("second check = %+v, want waiting on a new timer", again)
	}
	h.pollTimers()
	if tk := h.task0(); tk.Stage != store.StageChecking || h.check(second.ID).State != checks.Running {
		t.Errorf("after the poll: stage %s, check %s; want it reopened to run", tk.Stage, h.check(second.ID).State)
	}
}

// TestACheckFailedDuringACloseKeepsTheTaskOpen (T-9): the close commits the
// task as checking, its failed check's card still open and its other cards
// cancelled; Accept then closes it quietly.
func TestACheckFailedDuringACloseKeepsTheTaskOpen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	c := h.closedWithLaterCheck("the nightly job ran")
	h.checkerStarted(c)
	h.readAll()
	// The close was decided with the check running; its fail lands before
	// the close's write.
	if _, err := h.reportCheck(c.ID, false, "no run"); err != nil {
		t.Fatal(err)
	}
	step, err := h.flow.closeTask(h.ctx, h.task.ID, closeOptions{CloseOptions: CloseOptions{NoLinear: true}, stage: store.StageChecking})
	if err != nil {
		t.Fatal(err)
	}
	other, err := h.store.CreateRequest(h.ctx, store.Request{TaskID: h.task.ID, SessionID: h.sess.ID, Type: store.RequestQuestion,
		Payload: []byte(`{"text":"which log?","options":["a","b"]}`), RaisedBy: store.RaisedByAgent})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.InTx(h.ctx, step.tx(h.ctx)); err != nil {
		t.Fatal(err)
	}
	tk := h.task0()
	if tk.Stage != store.StageChecking || !tk.ClosedAt.IsZero() {
		t.Fatalf("after the close: stage %s, closed at %v", tk.Stage, tk.ClosedAt)
	}
	card := h.failedCheckCard()
	if slices.ContainsFunc(h.open(), func(r store.Request) bool { return r.ID == other.ID }) {
		t.Error("the close left the agent's card open")
	}
	q, err := h.flow.startQueue(h.ctx)
	if err != nil || len(q.checking) != 0 {
		t.Errorf("checking with no running check is in the start line: %+v, %v", q.checking, err)
	}
	h.answer(card.ID, 2)
	if err := h.flow.closeCheckedTickets(h.ctx); err != nil {
		t.Fatal(err)
	}
	if tk := h.task0(); tk.Stage != store.StageClosed {
		t.Errorf("after Accept: stage %s, want closed", tk.Stage)
	}
}

// TestSendBackRearmsTheChecksRunningWithIt: two checks come due in one
// message to the checker, which fails one; Send back puts the other back to
// wait for the fix's deploy, with no message left for the stopped checker,
// and the new coder's first message names it.
func TestSendBackRearmsTheChecksRunningWithIt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	cs := h.closedWithLaterChecks("the nightly job ran", "the weekly report went out")
	h.comeDue(cs[0])
	h.comeDue(cs[1])
	h.pollTimers()
	h.checkerStarted(cs[0])
	h.readAll()
	if h.check(cs[1].ID).State != checks.Running {
		t.Fatalf("second check = %s, want running with the first", h.check(cs[1].ID).State)
	}
	if _, err := h.reportCheck(cs[0].ID, false, "no run since the deploy"); err != nil {
		t.Fatal(err)
	}
	h.answer(h.failedCheckCard().ID, 1)

	other := h.check(cs[1].ID)
	if other.State != checks.Waiting || other.DeployID != "" || !other.DueAt.IsZero() || other.TimerID == cs[1].TimerID {
		t.Errorf("the other check = %+v, want waiting on a new timer for the next deploy", other)
	}
	if got := h.pendingOf(MessageChecks); len(got) != 0 {
		t.Errorf("check messages left for the stopped checker: %+v", got)
	}
	back := h.pendingOf(MessageCheckSentBack)
	if len(back) != 1 || !strings.Contains(back[0].Body, cs[1].ID+": the weekly report went out") {
		t.Errorf("the first message does not name the other check: %+v", back)
	}
}

// TestACheckFiredDuringACloseThatKeepsTheTaskGetsAChecker: during a close
// that a failed check keeps open, a second check fires to the stopped
// checker. The close drops that message and re-arms the check; it fires
// with no coder, the start loop gives the task a checker, and once it passes
// and Ben accepts the failure, the ticket closes.
func TestACheckFiredDuringACloseThatKeepsTheTaskGetsAChecker(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	cs := h.closedWithLaterChecks("the nightly job ran")
	h.checkerStarted(cs[0])
	h.readAll()
	second := h.addCheck("the weekly report went out", time.Hour)
	if _, err := h.reportCheck(cs[0].ID, false, "no run"); err != nil {
		t.Fatal(err)
	}
	step, err := h.flow.closeTask(h.ctx, h.task.ID, closeOptions{CloseOptions: CloseOptions{NoLinear: true}, stage: store.StageChecking})
	if err != nil {
		t.Fatal(err)
	}
	h.comeDue(second)
	h.pollTimers()
	if h.check(second.ID).State != checks.Running || len(h.pendingOf(MessageChecks)) != 1 {
		t.Fatalf("second check %s, messages %+v; want it fired to the stopped checker", h.check(second.ID).State, h.pendingOf(MessageChecks))
	}
	if err := h.store.InTx(h.ctx, step.tx(h.ctx)); err != nil {
		t.Fatal(err)
	}
	if tk := h.task0(); tk.Stage != store.StageChecking || tk.Worktree != "" {
		t.Fatalf("after the close: stage %s, worktree %q", tk.Stage, tk.Worktree)
	}
	if got := h.pendingOf(MessageChecks); len(got) != 0 {
		t.Errorf("the close left a message for the stopped checker: %+v", got)
	}
	if got := h.check(second.ID); got.State != checks.Waiting {
		t.Fatalf("second check = %s, want re-armed", got.State)
	}
	card := h.failedCheckCard()

	h.pollTimers()
	if h.check(second.ID).State != checks.Running || len(h.pendingOf(MessageChecks)) != 1 {
		t.Fatalf("after the poll: second check %s, messages %+v; want it fired again", h.check(second.ID).State, h.pendingOf(MessageChecks))
	}
	h.checkerStarted(second)
	h.readAll()
	if _, err := h.reportCheck(second.ID, true, "it went out at 09:00"); err != nil {
		t.Fatal(err)
	}
	h.answer(card.ID, 2)
	if err := h.flow.closeCheckedTickets(h.ctx); err != nil {
		t.Fatal(err)
	}
	if tk := h.task0(); tk.Stage != store.StageClosed {
		t.Errorf("after the pass and Accept: stage %s, want closed", tk.Stage)
	}
}

// TestADeadCheckerIsTheSupervisorsToReplace: once a checker has launched in
// the task's worktree, the start loop leaves it to the supervisor when it
// dies, so the two never both start one.
func TestADeadCheckerIsTheSupervisorsToReplace(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	c := h.closedWithLaterCheck("the nightly job ran")
	h.checkerStarted(c)
	if err := h.flow.stopSessions(h.ctx, h.task.ID); err != nil {
		t.Fatal(err)
	}
	q, err := h.flow.startQueue(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.checking) != 0 {
		t.Errorf("the start loop would start a second checker: %+v", q.checking)
	}
}

// TestACheckerThatFailsToLaunchIsAFailedStart: the coder the close stopped
// was launched in tmux; that does not count as the checker launching, so a
// checker whose start fails is a failed start.
func TestACheckerThatFailsToLaunchIsAFailedStart(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	c := h.closedWithLaterCheck("the nightly job ran")
	if _, err := h.store.UpdateSession(h.ctx, h.sess.ID, store.EventSessionLaunched, func(s *store.Session) error {
		s.TmuxName = "hopper-old-coder"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h.comeDue(c)
	h.pollTimers()
	h.flow.startSession = func(context.Context, string) (*store.Session, error) {
		return nil, errors.New("tmux: no server")
	}
	if err := h.flow.PollStarts(h.ctx); err != nil {
		t.Fatal(err)
	}
	if tk := h.task0(); tk.StartAttempts != 1 || !strings.Contains(tk.StartError, "no server") {
		t.Errorf("after the failed start: attempts %d, error %q", tk.StartAttempts, tk.StartError)
	}
}

func TestPendingChecksText(t *testing.T) {
	t.Parallel()
	dec := func(d int) time.Time { return time.Date(2026, 12, d, 12, 0, 0, 0, time.Local) }
	if got := pendingChecksText(nil); got != "" {
		t.Errorf("none = %q", got)
	}
	if got := pendingChecksText([]time.Time{dec(19)}); got != "1 check pending, on Dec 19" {
		t.Errorf("one = %q", got)
	}
	if got := pendingChecksText([]time.Time{dec(30), dec(19)}); got != "2 checks pending, last on Dec 30" {
		t.Errorf("two = %q", got)
	}
	if got := planRetro("ENG-9", nil, "2 checks pending, last on Dec 30"); !strings.Contains(got, "(2 checks pending, last on Dec 30)") {
		t.Errorf("retro = %q", got)
	}
}
