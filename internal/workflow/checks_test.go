package workflow

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/checks"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
)

func (h *harness) addCheck(what string, offset time.Duration) *store.Check {
	h.t.Helper()
	c, err := h.flow.AddCheck(h.ctx, h.sess.ID, what, offset)
	if err != nil {
		h.t.Fatalf("add check %q: %v", what, err)
	}
	return c
}

func (h *harness) check(id string) *store.Check {
	h.t.Helper()
	c, err := h.store.GetCheck(h.ctx, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return c
}

// landAndDeploy lands the task's work on main and records its deploy.
func (h *harness) landAndDeploy() {
	h.t.Helper()
	o := h.landsOnMain(landsAndDeploys)
	h.toLanding()
	sha := o.Commit("main", "ENG-1: t", map[string]string{"feature.txt": "x\n"})
	if _, err := h.flow.Landed(h.ctx, h.sess.ID, sha); err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.flow.Deployed(h.ctx, h.sess.ID); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) pendingOf(kind store.MessageKind) []store.Message {
	h.t.Helper()
	return slices.DeleteFunc(h.pending(store.SessionRoleMain), func(m store.Message) bool { return m.Kind != kind })
}

// pollTimers fires the timers due now: the store's clock, which dated
// them from the deploy, is the real one.
func (h *harness) pollTimers() {
	h.t.Helper()
	h.flow.now = time.Now
	if err := h.flow.PollTimers(h.ctx); err != nil {
		h.t.Fatalf("poll timers: %v", err)
	}
}

func (h *harness) reportCheck(id string, passed bool, evidence string) (*store.Check, error) {
	return h.flow.ReportCheck(h.ctx, h.sess.ID, id, passed, evidence)
}

// TestChecksDueAtTheDeployHoldTheRetroAndCloseUntilTheyPass: the deploy
// makes the ticket validating; both deploy+0 checks come to the coder in
// one message, the deploy+2h one does not; the retro is asked only once
// both have passed, and the later check leaves the ticket done.
func TestChecksDueAtTheDeployHoldTheRetroAndCloseUntilTheyPass(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	page := h.addCheck("the page loads", 0)
	logs := h.addCheck("no errors in the log", 0)
	later := h.addCheck("the nightly job ran", 2*time.Hour)
	if !page.DueAt.IsZero() {
		t.Errorf("dated before any deploy: %+v", page)
	}
	if _, err := h.reportCheck(page.ID, true, "ok"); err == nil || !strings.Contains(err.Error(), "not due yet") {
		t.Errorf("passing a check not sent yet = %v", err)
	}
	h.landAndDeploy()
	if got := h.step(); got != task.StepValidating {
		t.Errorf("deployed with deploy+0 checks: step = %q, want validating", got)
	}
	if retro := h.pendingOf(MessageRetro); len(retro) != 0 || h.task0().HeldClose == "" {
		t.Fatalf("the deploy asked for the retro (%+v) or did not hold the close", retro)
	}
	h.pollTimers()
	sent := h.pendingOf(MessageChecks)
	if len(sent) != 1 {
		t.Fatalf("check messages = %+v, want one for both", sent)
	}
	for _, want := range []string{page.ID, "the page loads", logs.ID, "hopper validate pass"} {
		if !strings.Contains(sent[0].Body, want) {
			t.Errorf("message does not say %q:\n%s", want, sent[0].Body)
		}
	}
	if strings.Contains(sent[0].Body, later.ID) {
		t.Errorf("the deploy+2h check came with the deploy+0 ones:\n%s", sent[0].Body)
	}
	if c := h.check(page.ID); c.State != checks.Running || c.DeployID == "" {
		t.Errorf("page check = %+v, want running against the deploy", c)
	}
	if c := h.check(later.ID); c.State != checks.Waiting || !c.DueAt.Equal(h.check(page.ID).DueAt.Add(2*time.Hour)) {
		t.Errorf("later check = %+v", c)
	}

	if _, err := h.reportCheck(page.ID, true, ""); err == nil {
		t.Error("a pass with no evidence was taken")
	}
	if _, err := h.reportCheck(page.ID, true, "curl / gave 200"); err != nil {
		t.Fatal(err)
	}
	if retro := h.pendingOf(MessageRetro); len(retro) != 0 || h.step() != task.StepValidating {
		t.Fatalf("one check left: retro %+v, step %q", retro, h.step())
	}
	if _, err := h.reportCheck(page.ID, true, "again"); err == nil || !strings.Contains(err.Error(), "passed already") {
		t.Errorf("passing it twice = %v", err)
	}
	if _, err := h.reportCheck(logs.ID, true, "no ERROR lines since the deploy"); err != nil {
		t.Fatal(err)
	}
	if got := h.step(); got != task.StepDone {
		t.Errorf("both passed, one later check waiting: step = %q, want done", got)
	}
	takeRetro(t, h.store, h.flow, h.task.ID, nil)
	if !slices.ContainsFunc(h.open(), func(r store.Request) bool { return r.Type == store.RequestClose }) {
		t.Errorf("open after the retro = %+v, want the close card", h.open())
	}
}

// TestAFailedCheckWaitsForBen: a fail raises a card with the evidence that
// auto mode leaves for Ben, the ticket stays validating, and Accept lets
// the close go on.
func TestAFailedCheckWaitsForBen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	c := h.addCheck("the page loads", 0)
	h.landAndDeploy()
	h.pollTimers()
	if _, err := h.reportCheck(c.ID, false, "curl / gave 502"); err != nil {
		t.Fatal(err)
	}
	card := h.failedCheckCard()
	q := payloadOf[request.Question](t, card)
	if !strings.Contains(q.Text, "the page loads") || q.Context != "curl / gave 502" || !slices.Equal(q.Options, []string{optionSendBack, optionAccept}) {
		t.Errorf("card = %+v", q)
	}
	if _, auto, err := h.flow.autoAnswerFor(h.ctx, card); err != nil || auto {
		t.Errorf("auto mode answers a failed check: %v, %v", auto, err)
	}
	if got := h.step(); got != task.StepValidating {
		t.Errorf("failed, unanswered: step = %q", got)
	}
	if _, err := h.reportCheck(c.ID, true, "now it works"); err == nil || !strings.Contains(err.Error(), "waits for Ben") {
		t.Errorf("passing a failed check = %v", err)
	}
	h.answer(card.ID, 2)
	if got := h.check(c.ID); got.State != checks.Accepted {
		t.Errorf("after Accept = %+v", got)
	}
	if len(h.pendingOf(MessageRetro)) != 1 {
		t.Errorf("Accept did not ask for the retro")
	}
}

func (h *harness) failedCheckCard() store.Request {
	h.t.Helper()
	open := h.open()
	i := slices.IndexFunc(open, func(r store.Request) bool {
		return r.Type == store.RequestQuestion && payloadOf[request.Question](h.t, r).Action == request.ActionCheckFailed
	})
	if i < 0 {
		h.t.Fatalf("open = %+v, want the failed check's card", open)
	}
	return open[i]
}

// TestSendingAFailedCheckBackIsTheNextAttempt: the work goes back to
// coding as attempt 2, with the evidence, and the check is made again to
// run after attempt 2's deploy.
func TestSendingAFailedCheckBackIsTheNextAttempt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	c := h.addCheck("the page loads", 0)
	h.landAndDeploy()
	h.pollTimers()
	if _, err := h.reportCheck(c.ID, false, "curl / gave 502"); err != nil {
		t.Fatal(err)
	}
	h.answer(h.failedCheckCard().ID, 1)
	tk := h.task0()
	if tk.Stage != store.StageCoding || tk.ShipAttempt != 2 || tk.HeldClose != "" {
		t.Errorf("after Send back: stage %s, attempt %d, held close %q", tk.Stage, tk.ShipAttempt, tk.HeldClose)
	}
	if got := h.step(); got != task.StepCoding {
		t.Errorf("step = %q, want coding", got)
	}
	all, err := h.store.ListChecks(h.ctx, store.CheckFilter{TaskID: h.task.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].State != checks.SentBack || all[1].State != checks.Waiting || all[1].What != c.What || !all[1].DueAt.IsZero() {
		t.Fatalf("checks = %+v", all)
	}
	back := h.pendingOf(MessageCheckSentBack)
	if len(back) != 1 || !strings.Contains(back[0].Body, "curl / gave 502") || !strings.Contains(back[0].Body, all[1].ID) {
		t.Errorf("sent back = %+v", back)
	}
}

// TestACheckTimerHoldsNothing (sg-6): a pending check timer does not hold
// its task as a wait does: no wait on the page, none in the start line or
// the end-of-turn cards, and a later check leaves a shipped ticket done.
func TestACheckTimerHoldsNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.addCheck("the nightly job ran", 7*24*time.Hour)
	h.landAndDeploy()
	waits, err := h.flow.pendingWaits(h.ctx, "")
	if err != nil || len(waits) != 0 {
		t.Errorf("pending waits = %+v, %v", waits, err)
	}
	v, err := h.flow.TaskView(h.ctx, *h.task0())
	if err != nil {
		t.Fatal(err)
	}
	if v.Step != task.StepDone || strings.Contains(v.Reason, "Waiting until") {
		t.Errorf("view = step %q, reason %q", v.Step, v.Reason)
	}
	if len(v.Checks) != 1 || v.Checks[0].DueAt.IsZero() {
		t.Errorf("view's checks = %+v", v.Checks)
	}
	if len(h.pendingOf(MessageRetro)) != 1 {
		t.Errorf("a later check held the retro")
	}
}

// TestACheckFiresOnlyForAnOpenTaskWithACoder (T-9): with no coder, as when
// a close stopped it, or once closed, the timer stays pending.
func TestACheckFiresOnlyForAnOpenTaskWithACoder(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	c := h.addCheck("the page loads", 0)
	h.landAndDeploy()
	if _, err := h.store.UpdateSession(h.ctx, h.sess.ID, store.EventSessionEnded, func(s *store.Session) error {
		s.EndedAt = h.flow.now()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h.pollTimers()
	if got := h.check(c.ID); got.State != checks.Waiting {
		t.Errorf("fired with no coder: %+v", got)
	}
	if tm, err := h.store.GetTimer(h.ctx, c.TimerID); err != nil || tm.State != store.TimerPending {
		t.Errorf("timer = %+v, %v; want pending", tm, err)
	}
}

// TestClosingByHandCancelsTheChecks: Ben ending the ticket cancels its
// unresolved checks, their timers and a failed one's card.
func TestClosingByHandCancelsTheChecks(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	failed := h.addCheck("the page loads", 0)
	later := h.addCheck("the nightly job ran", 24*time.Hour)
	h.landAndDeploy()
	h.pollTimers()
	if _, err := h.reportCheck(failed.ID, false, "502"); err != nil {
		t.Fatal(err)
	}
	h.flow.stopSessions = func(_ context.Context, _ string) error { return nil }
	if _, err := h.flow.CloseTask(h.ctx, h.task.ID, CloseOptions{NoLinear: true, WorktreeChoice: WorktreeChoice{KeepWorktree: true}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{failed.ID, later.ID} {
		c := h.check(id)
		tm, err := h.store.GetTimer(h.ctx, c.TimerID)
		if err != nil {
			t.Fatal(err)
		}
		if c.State != checks.Cancelled || (id == later.ID && tm.State != store.TimerCancelled) {
			t.Errorf("%s after the close = %s, timer %s", id, c.State, tm.State)
		}
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open after the close = %+v", open)
	}
}

func TestAddCheckRefusesWithWhatToFix(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for _, c := range []struct {
		what   string
		offset time.Duration
		says   string
	}{
		{"", 0, "is required"},
		{"two\nlines", 0, "one line"},
		{"x", -time.Hour, "between deploy+0 and deploy+90d"},
		{"x", checks.MaxOffset + time.Hour, "between deploy+0 and deploy+90d"},
	} {
		if _, err := h.flow.AddCheck(h.ctx, h.sess.ID, c.what, c.offset); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("AddCheck(%q, %v) = %v, want %q", c.what, c.offset, err, c.says)
		}
	}
}

// TestAPlansTicketClosesOnlyAfterItsChecks: a plan's ticket holds its close
// without a card, which closePlanTickets must not take while a deploy+0
// check is unresolved; the pass brings the retro, then the close.
func TestAPlansTicketClosesOnlyAfterItsChecks(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	l.stopsSessions()
	child, sess := l.child(0, store.StageLanded)
	c, err := l.flow.AddCheck(l.ctx, sess.ID, "the page loads", 0)
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("a", 40)
	step, err := l.flow.afterDeploy(l.ctx, *child, &request.Close{Ticket: child.Ticket, Key: "close:landed:" + sha, Landed: &request.Landed{SHA: sha}})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error {
		if err := l.flow.recordDeploy(l.ctx, tx, store.Deploy{TaskID: child.ID, Kind: store.DeployLand, SHA: sha}); err != nil {
			return err
		}
		return step.step()(l.ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	l.pollPlans()
	if got := l.task(child.ID); got.Stage == store.StageClosed || got.Retro != "" {
		t.Fatalf("validating: stage %s, retro %q; want it open with no retro yet", got.Stage, got.Retro)
	}
	l.now = time.Now().Add(time.Second)
	if err := l.flow.PollTimers(l.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := l.flow.ReportCheck(l.ctx, sess.ID, c.ID, true, "200"); err != nil {
		t.Fatal(err)
	}
	takeRetro(t, l.store, l.flow, child.ID, nil)
	l.pollPlans()
	if got := l.task(child.ID); got.Stage != store.StageClosed {
		t.Fatalf("checks passed and retro over: stage %s, want closed", got.Stage)
	}
}

// TestAValidatingTicketClosesFromNoCard (review 1): with a check failed,
// hopper done is refused, auto mode leaves a Done card alone and Ben's
// answer on it is refused too; closing by hand still ends it.
func TestAValidatingTicketClosesFromNoCard(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	c := h.addCheck("the page loads", 0)
	h.landAndDeploy()
	h.pollTimers()
	if _, err := h.reportCheck(c.ID, false, "502"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.Done(h.ctx, h.sess.ID, "all done"); err == nil || !strings.Contains(err.Error(), "validating") {
		t.Errorf("hopper done while validating = %v", err)
	}
	done, err := h.store.CreateRequest(h.ctx, store.Request{TaskID: h.task.ID, SessionID: h.sess.ID, Type: store.RequestDone,
		Payload: []byte(`{"summary":"all done"}`), RaisedBy: store.RaisedByAgent})
	if err != nil {
		t.Fatal(err)
	}
	if _, auto, err := h.flow.autoAnswerFor(h.ctx, *done); err != nil || auto {
		t.Errorf("auto answers the done card while validating: %v, %v", auto, err)
	}
	if _, _, err := h.flow.Answer(h.ctx, done.ID, request.Answer{Option: request.OptionDoneClose}); err == nil || !strings.Contains(err.Error(), "Close task") {
		t.Errorf("closing from the done card while validating = %v", err)
	}
	if got := h.check(c.ID); got.State != checks.Failed {
		t.Errorf("check = %s, want failed", got.State)
	}
}

// TestACheckAddedAfterTheCloseCardHoldsIt (review 2): a deploy+0 check
// added once the retro is over and the close card is up takes the card
// back off the page; its pass raises it again, with no second retro.
func TestACheckAddedAfterTheCloseCardHoldsIt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landAndDeploy()
	takeRetro(t, h.store, h.flow, h.task.ID, nil)
	isClose := func(r store.Request) bool { return r.Type == store.RequestClose }
	if !slices.ContainsFunc(h.open(), isClose) {
		t.Fatalf("open = %+v, want the close card", h.open())
	}
	c := h.addCheck("the page loads", 0)
	if slices.ContainsFunc(h.open(), isClose) || h.task0().HeldClose == "" {
		t.Fatalf("the close card stayed up with a deploy+0 check added: %+v", h.open())
	}
	h.pollTimers()
	if _, err := h.reportCheck(c.ID, true, "200"); err != nil {
		t.Fatal(err)
	}
	// It is held while the checks message waits for the coder, as any card.
	all, err := h.store.ListRequests(h.ctx, store.RequestFilter{TaskID: h.task.ID, Type: store.RequestClose, Held: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(all, func(r store.Request) bool { return r.State == store.RequestHeld || r.State == store.RequestOpen }) ||
		len(h.pendingOf(MessageRetro)) != 0 {
		t.Errorf("after the pass: close cards %+v, retro %+v; want the card back and no second retro", all, h.pendingOf(MessageRetro))
	}
}

// TestARetroOverDoesNotLetAPlanTicketSkipItsChecks (review 2): a plan's
// ticket whose earlier attempt had its retro holds its close for the next
// deploy's checks too.
func TestARetroOverDoesNotLetAPlanTicketSkipItsChecks(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	l.stopsSessions()
	child, sess := l.child(0, store.StageLanded)
	if _, err := l.store.UpdateTask(l.ctx, child.ID, func(t *store.Task) error { t.Retro = store.RetroDone; return nil }); err != nil {
		t.Fatal(err)
	}
	c, err := l.flow.AddCheck(l.ctx, sess.ID, "the page loads", 0)
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("b", 40)
	step, err := l.flow.afterDeploy(l.ctx, *child, &request.Close{Ticket: child.Ticket, Key: "close:landed:" + sha, Landed: &request.Landed{SHA: sha}})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error {
		if err := l.flow.recordDeploy(l.ctx, tx, store.Deploy{TaskID: child.ID, Kind: store.DeployLand, SHA: sha}); err != nil {
			return err
		}
		return step.step()(l.ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	l.pollPlans()
	if got := l.task(child.ID); got.Stage == store.StageClosed {
		t.Fatal("closed with its deploy+0 check unresolved")
	}
	l.now = time.Now().Add(time.Second)
	if err := l.flow.PollTimers(l.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := l.flow.ReportCheck(l.ctx, sess.ID, c.ID, true, "200"); err != nil {
		t.Fatal(err)
	}
	// The coder read the checks message: it is idle again.
	pending, err := l.store.ListMessages(l.ctx, store.MessageFilter{TaskID: child.ID, State: store.MessagePending})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range pending {
		if _, err := l.store.UpdateMessage(l.ctx, m.ID, store.EventMessageDelivered, func(m *store.Message) error {
			m.State = store.MessageDelivered
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	l.pollPlans()
	if got := l.task(child.ID); got.Stage != store.StageClosed {
		t.Fatalf("checks passed, retro done before: stage %s, want closed", got.Stage)
	}
}

// TestAChecksDeployIsTheOneThatDatedIt (review 3): a later check dated
// from attempt 1's deploy counts from it even when it fires after attempt
// 2's, and comes in its own message; a failure's card names the deploy.
func TestAChecksDeployIsTheOneThatDatedIt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	later := h.addCheck("the nightly job ran", time.Minute)
	h.landAndDeploy()
	first := h.check(later.ID).DeployID
	if first == "" {
		t.Fatal("the deploy did not anchor the check")
	}
	if _, err := h.readyFor(request.StageCoding, ""); err != nil {
		t.Fatal(err)
	}
	now := h.addCheck("the page loads", 0)
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.Stage, t.LandedSHA = store.StageLanded, strings.Repeat("f", 40)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.Deployed(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	second := h.check(now.ID).DeployID
	if second == "" || second == first {
		t.Fatalf("deploy+0 check of attempt 2 counts from %q (attempt 1's is %q)", second, first)
	}
	h.pollTimers()
	h.flow.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	if err := h.flow.PollTimers(h.ctx); err != nil {
		t.Fatal(err)
	}
	if got := h.check(later.ID); got.State != checks.Running || got.DeployID != first {
		t.Errorf("the later check = %+v, want running against attempt 1's deploy %s", got, first)
	}
	sent := h.pendingOf(MessageChecks)
	if len(sent) != 2 || !strings.Contains(sent[0].Body, "attempt 2") || strings.Contains(sent[0].Body, later.ID) ||
		!strings.Contains(sent[1].Body, "attempt 1") || strings.Contains(sent[1].Body, now.ID) {
		t.Fatalf("messages = %+v, want one per deploy", sent)
	}
	if _, err := h.reportCheck(later.ID, false, "no run in the log"); err != nil {
		t.Fatal(err)
	}
	if q := payloadOf[request.Question](t, h.failedCheckCard()); !strings.Contains(q.Text, "attempt 1") {
		t.Errorf("card = %q, want it to name the deploy", q.Text)
	}
}

// TestACheckAddedBeforeTheRetroIsSentPutsItAfter (review 2.1): the retro
// asked at the deploy and not yet sent is taken back when a deploy+0 check
// is added, and asked again once the check passes.
func TestACheckAddedBeforeTheRetroIsSentPutsItAfter(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landAndDeploy()
	if len(h.pendingOf(MessageRetro)) != 1 {
		t.Fatal("the deploy with no checks did not ask for the retro")
	}
	c := h.addCheck("the page loads", 0)
	if retro := h.pendingOf(MessageRetro); len(retro) != 0 || h.task0().Retro != "" || h.task0().HeldClose == "" {
		t.Fatalf("after the add: retro %+v, task %+v; want the retro taken back and the close held", retro, h.task0())
	}
	h.pollTimers()
	if len(h.pendingOf(MessageChecks)) != 1 {
		t.Fatal("the check was not sent")
	}
	if _, err := h.reportCheck(c.ID, true, "200"); err != nil {
		t.Fatal(err)
	}
	if retro := h.pendingOf(MessageRetro); len(retro) != 1 || h.task0().Retro != store.RetroAsked {
		t.Errorf("after the pass: retro %+v, want it asked again", retro)
	}
}

// TestACheckAndACloseTakeTurns (review 2.2): a check added while the close
// card's answer is closing the task is refused, so the close finishes and
// leaves no check waiting on a coder it stopped.
func TestACheckAndACloseTakeTurns(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landAndDeploy()
	takeRetro(t, h.store, h.flow, h.task.ID, nil)
	i := slices.IndexFunc(h.open(), func(r store.Request) bool { return r.Type == store.RequestClose })
	if i < 0 {
		t.Fatalf("open = %+v, want the close card", h.open())
	}
	card := h.open()[i]
	var addErr error
	h.flow.stopSessions = func(context.Context, string) error {
		_, addErr = h.flow.AddCheck(h.ctx, h.sess.ID, "the page loads", 0)
		return nil
	}
	h.flow.linear = nil
	if _, _, err := h.flow.Answer(h.ctx, card.ID, request.Answer{Option: request.OptionClose}); err != nil {
		t.Fatal(err)
	}
	if addErr == nil || !strings.Contains(addErr.Error(), "closing") {
		t.Errorf("adding a check during the close = %v, want it refused", addErr)
	}
	if got := h.task0(); got.Stage != store.StageClosed {
		t.Errorf("stage = %s, want closed", got.Stage)
	}
	if cs, _ := h.store.ListChecks(h.ctx, store.CheckFilter{TaskID: h.task.ID}); len(cs) != 0 {
		t.Errorf("checks = %+v, want none", cs)
	}
}

// TestThePlannerHearsOnceChecksOfADeployFinish: checks of a plan's ticket
// that run together against one deploy wake the planner once, when the last
// of them finishes, and again when Ben accepts a failed one, even once the
// plan is done; each message asks for the plan brief.
func TestThePlannerHearsOnceChecksOfADeployFinish(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	l.stopsSessions()
	child, sess := l.child(0, store.StageLanded)
	var added []*store.Check
	for _, what := range []string{"the page loads", "the API answers"} {
		c, err := l.flow.AddCheck(l.ctx, sess.ID, what, 0)
		if err != nil {
			t.Fatal(err)
		}
		added = append(added, c)
	}
	sha := strings.Repeat("a", 40)
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error {
		return l.flow.recordDeploy(l.ctx, tx, store.Deploy{TaskID: child.ID, Kind: store.DeployLand, SHA: sha})
	}); err != nil {
		t.Fatal(err)
	}
	l.now = time.Now().Add(time.Second)
	if err := l.flow.PollTimers(l.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := l.flow.ReportCheck(l.ctx, sess.ID, added[0].ID, true, "200"); err != nil {
		t.Fatal(err)
	}
	if got := l.pending(l.plan.ID, MessagePlanCheckFinished); len(got) != 0 {
		t.Fatalf("with a check still running the planner heard: %+v", got)
	}
	if _, err := l.flow.ReportCheck(l.ctx, sess.ID, added[1].ID, false, "502"); err != nil {
		t.Fatal(err)
	}
	heard := l.pending(l.plan.ID, MessagePlanCheckFinished)
	if len(heard) != 1 {
		t.Fatalf("after both finished the planner heard %d messages, want 1", len(heard))
	}
	body := heard[0].Body
	for _, want := range []string{child.Ticket, "land of aaaaaaa", added[0].ID + " passed: the page loads", added[1].ID + " failed: the API answers", planBriefLine} {
		if !strings.Contains(body, want) {
			t.Errorf("message lacks %q:\n%s", want, body)
		}
	}
	cards, err := l.store.ListRequests(l.ctx, store.RequestFilter{TaskID: child.ID, Type: store.RequestQuestion})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(cards, func(r store.Request) bool {
		return payloadOf[request.Question](t, r).Action == request.ActionCheckFailed
	})
	if i < 0 {
		t.Fatalf("no failed check card in %+v", cards)
	}
	// A plan that reached done still hears, until it is closed.
	if _, err := l.store.UpdateTask(l.ctx, l.plan.ID, func(t *store.Task) error {
		t.Stage = store.StageDone
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := l.flow.Answer(l.ctx, cards[i].ID, request.Answer{Option: 2}); err != nil {
		t.Fatal(err)
	}
	heard = l.pending(l.plan.ID, MessagePlanCheckFinished)
	if len(heard) != 2 || !strings.Contains(heard[1].Body, added[1].ID+" accepted") {
		t.Errorf("after Accept the planner heard %+v", heard)
	}
}

// TestThePlannerHearsOfAFailureSentBackWhileAnotherRan: a later check of a
// reopened ticket fails while another of its deploy still runs, so the
// planner hears nothing yet; Ben sends it back, which makes the other wait
// for the fix, and the planner hears of the failure then.
func TestThePlannerHearsOfAFailureSentBackWhileAnotherRan(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	l.stopsSessions()
	child, sess := l.child(0, store.StageLanded)
	var added []*store.Check
	for _, what := range []string{"the nightly job ran", "the weekly report went out"} {
		c, err := l.flow.AddCheck(l.ctx, sess.ID, what, 0)
		if err != nil {
			t.Fatal(err)
		}
		added = append(added, c)
	}
	if err := l.store.InTx(l.ctx, func(tx store.Tx) error {
		return l.flow.recordDeploy(l.ctx, tx, store.Deploy{TaskID: child.ID, Kind: store.DeployLand, SHA: strings.Repeat("a", 40)})
	}); err != nil {
		t.Fatal(err)
	}
	l.now = time.Now().Add(time.Second)
	if err := l.flow.PollTimers(l.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := l.flow.ReportCheck(l.ctx, sess.ID, added[0].ID, false, "no run since the deploy"); err != nil {
		t.Fatal(err)
	}
	if got := l.pending(l.plan.ID, MessagePlanCheckFinished); len(got) != 0 {
		t.Fatalf("with a check still running the planner heard: %+v", got)
	}
	if _, err := l.store.UpdateTask(l.ctx, child.ID, func(t *store.Task) error {
		t.Stage = store.StageChecking
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cards, err := l.store.ListRequests(l.ctx, store.RequestFilter{TaskID: child.ID, Type: store.RequestQuestion})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(cards, func(r store.Request) bool {
		return payloadOf[request.Question](t, r).Action == request.ActionCheckFailed
	})
	if i < 0 {
		t.Fatalf("no failed check card in %+v", cards)
	}
	if _, _, err := l.flow.Answer(l.ctx, cards[i].ID, request.Answer{Option: 1}); err != nil {
		t.Fatal(err)
	}
	heard := l.pending(l.plan.ID, MessagePlanCheckFinished)
	if len(heard) != 1 || !strings.Contains(heard[0].Body, added[0].ID+" sent back: the nightly job ran") {
		t.Errorf("after Send back the planner heard %+v", heard)
	}
}
