package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
)

func (h *harness) raiseTwoStepRun() (*store.Request, []store.Run) {
	h.t.Helper()
	raised, err := h.flow.RaiseRun(h.ctx, h.sess.ID, run.Request{
		Site:    run.SiteLaptop,
		Summary: "List the staging cluster's nodes",
		Steps: []run.Step{
			{Title: "List the clusters", Tool: run.ToolAWS, Target: run.Target{Profile: "staging", Region: "us-west-2"}, Args: run.Args{"eks", "list-clusters"}, Capture: map[string]string{"cluster": ".clusters[0]"}},
			{Title: "List the cluster's nodes", Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging"}, Args: run.Args{"get", "nodes", "-l", "cluster={{cluster}}"}},
		},
	})
	if err != nil {
		h.t.Fatalf("raise run: %v", err)
	}
	steps, err := h.store.ListRuns(h.ctx, raised.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	return raised, steps
}

func (h *harness) report(runID string, rep StepReport) *store.Run {
	h.t.Helper()
	st, err := h.flow.ReportRunStep(h.ctx, runID, rep)
	if err != nil {
		h.t.Fatalf("report %s %s: %v", runID, rep.State, err)
	}
	return st
}

func (h *harness) view() TaskView {
	h.t.Helper()
	v, err := h.flow.TaskView(h.ctx, *h.task)
	if err != nil {
		h.t.Fatal(err)
	}
	return v
}

func (h *harness) waits() []store.Wait {
	h.t.Helper()
	waits, err := h.store.ListWaits(h.ctx, store.WaitFilter{TaskID: h.task.ID})
	if err != nil {
		h.t.Fatal(err)
	}
	return waits
}

func (h *harness) approve(steps ...store.Run) {
	h.t.Helper()
	for _, st := range steps {
		h.report(st.ID, StepReport{State: store.RunApproved})
	}
}

func (h *harness) request(id string) *store.Request {
	h.t.Helper()
	req, err := h.store.GetRequest(h.ctx, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return req
}

func exit(code int) *int { return &code }

func ran(
	state store.RunState,
	code int,
	start time.Time,
	took time.Duration,
	summary string,
) StepReport {
	return StepReport{State: state, ExitCode: exit(code), StartedAt: start, EndedAt: start.Add(took), Summary: summary, OutputRef: "~/.hopper/runs/x"}
}

func TestARunReportedStepByStepWaitsThenDeliversItsResult(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	raised, steps := h.raiseTwoStepRun()
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

	h.approve(steps...)
	h.report(steps[0].ID, StepReport{StartedAt: t0, State: store.RunRunning, Summary: "partial"})
	if v := h.view(); v.State != task.Waiting || v.Reason != "Run on laptop: List the staging cluster's nodes" {
		t.Errorf("while running: %s %q; want waiting on the run", v.State, v.Reason)
	}
	if req := h.request(raised.ID); req.State != store.RequestAnswered || string(req.Answer) != `{"decision":"approved"}` {
		t.Errorf("request after both steps were approved = %s %s; want answered, approved", req.State, req.Answer)
	}

	h.report(steps[0].ID, ran(store.RunSucceeded, 0, t0, 1200*time.Millisecond, `{"clusters": ["staging"]}`))
	if err := h.flow.DeliverRuns(h.ctx); err != nil || len(h.sent) != 0 {
		t.Fatalf("delivered %v, %v after one of two steps; want nothing yet", h.sent, err)
	}
	h.report(steps[1].ID, ran(store.RunSucceeded, 0, t0.Add(2*time.Second), 400*time.Millisecond, "NAME   STATUS\nip-10-0-0-1   Ready"))

	if err := h.flow.DeliverRuns(h.ctx); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if len(h.sent) != 1 {
		t.Fatalf("sent %d messages; want 1", len(h.sent))
	}
	msg := h.sent[0]
	for _, want := range []string{
		h.sess.ID + ": Your run " + raised.ID + " finished: all 2 steps succeeded.",
		"Step 1, aws --profile staging --region us-west-2 eks list-clusters: succeeded, exit 0 after 1.2s.",
		`    {"clusters": ["staging"]}`,
		"Step 2, kubectl --context eks-staging get nodes -l cluster={{cluster}}: succeeded, exit 0 after 400ms.",
		"    ip-10-0-0-1   Ready",
		"~/.hopper/runs/x",
		"hopper runs show " + raised.ID,
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	if waits := h.waits(); len(waits) != 0 {
		t.Errorf("waits after delivery = %+v; want none", waits)
	}
	if err := h.flow.DeliverRuns(h.ctx); err != nil || len(h.sent) != 1 {
		t.Errorf("a second delivery sent %d messages, %v; want the result only once", len(h.sent), err)
	}
	h.report(steps[1].ID, ran(store.RunSucceeded, 0, t0, time.Second, "again"))
	if waits := h.waits(); len(waits) != 0 {
		t.Errorf("a repeated result brought the wait back: %+v", waits)
	}
}

func TestAFailingStepSkipsTheRestAndTheAgentIsTold(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	raised, steps := h.raiseTwoStepRun()
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

	h.report(steps[0].ID, ran(store.RunFailed, 254, t0, 800*time.Millisecond, "An error occurred (ExpiredToken)"))
	v, err := h.flow.GetRun(h.ctx, steps[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.ID != raised.ID || v.Outcome != store.RunFailed || v.Steps[1].State != store.RunSkipped {
		t.Errorf("run = %s %s, step 2 %s; want failed with step 2 skipped", v.ID, v.Outcome, v.Steps[1].State)
	}
	if err := h.flow.DeliverRuns(h.ctx); err != nil {
		t.Fatal(err)
	}
	msg := strings.Join(h.sent, "\n")
	for _, want := range []string{
		"Your run " + raised.ID + " stopped: step 1 failed.",
		"exit 254 after 800ms",
		"ExpiredToken",
		"Step 2, kubectl --context eks-staging get nodes -l cluster={{cluster}}: skipped, not run.",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	_, err = h.flow.ReportRunStep(h.ctx, steps[1].ID, StepReport{State: store.RunRunning})
	if !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("starting a skipped step: %v; want it refused", err)
	}
}

func TestADeniedRunTellsTheAgentWhy(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	raised, steps := h.raiseTwoStepRun()

	h.report(steps[0].ID, StepReport{State: store.RunDenied, Summary: "Use the read-only role"})
	req, err := h.store.GetRequest(h.ctx, raised.ID)
	if err != nil {
		t.Fatal(err)
	}
	var a runAnswer
	if err := json.Unmarshal(req.Answer, &a); err != nil || a.Decision != "denied" || a.Reason != "Use the read-only role" {
		t.Errorf("answer = %s, %v; want denied with the reason", req.Answer, err)
	}
	if err := h.flow.DeliverRuns(h.ctx); err != nil {
		t.Fatal(err)
	}
	want := "Ben denied your run " + raised.ID + ", so nothing ran. His reason: Use the read-only role"
	if len(h.sent) != 1 || !strings.Contains(h.sent[0], want) {
		t.Errorf("sent %q; want %q", h.sent, want)
	}
}

func TestAnInterruptedStepIsUnknownAndTheAgentIsToldToCheck(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	raised, steps := h.raiseTwoStepRun()
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

	h.report(steps[0].ID, StepReport{State: store.RunRunning, StartedAt: t0})
	h.report(steps[0].ID, StepReport{State: store.RunUnknown, StartedAt: t0, EndedAt: t0.Add(time.Minute), Summary: "hopper up stopped while this step ran"})
	if err := h.flow.DeliverRuns(h.ctx); err != nil {
		t.Fatal(err)
	}
	msg := strings.Join(h.sent, "\n")
	for _, want := range []string{
		"Your run " + raised.ID + " was interrupted during step 1",
		"hopper never runs it again by itself",
		"unknown after 1m0s, no exit code",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
}

func TestStepsAreReportedInOrder(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, steps := h.raiseTwoStepRun()

	if _, err := h.flow.ReportRunStep(h.ctx, steps[1].ID, StepReport{State: store.RunRunning}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("step 2 before step 1: %v; want it refused", err)
	}
	if _, err := h.flow.ReportRunStep(h.ctx, steps[0].ID, StepReport{State: store.RunPending}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("report pending: %v; want it refused", err)
	}
	h.report(steps[0].ID, StepReport{State: store.RunSucceeded})
	if _, err := h.flow.ReportRunStep(h.ctx, steps[0].ID, StepReport{State: store.RunFailed}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("change a final state: %v; want it refused", err)
	}
}

func TestAStepThroughRunNeedsBenAtEachStep(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	raised, steps := h.raiseTwoStepRun()

	h.approve(steps[0])
	h.report(steps[0].ID, StepReport{State: store.RunSucceeded})
	if v := h.view(); v.State != task.NeedsYou {
		t.Errorf("paused before step 2: %s %q; want needs you", v.State, v.Reason)
	}
	if req := h.request(raised.ID); req.State != store.RequestOpen {
		t.Errorf("request paused before step 2 = %s; want open", req.State)
	}
	runs, err := h.flow.UnfinishedRuns(h.ctx)
	if err != nil || len(runs) != 1 {
		t.Errorf("unfinished = %d, %v; want the paused run, for the laptop", len(runs), err)
	}

	h.report(steps[1].ID, StepReport{State: store.RunDenied, Summary: "enough"})
	if req := h.request(raised.ID); req.State != store.RequestAnswered || string(req.Answer) != `{"decision":"denied","reason":"enough"}` {
		t.Errorf("request after step 2 was denied = %s %s; want answered, denied", req.State, req.Answer)
	}
}

func TestALeftOutStepLetsTheNextRunAndTheAgentIsTold(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	raised, steps := h.raiseTwoStepRun()
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

	h.report(steps[0].ID, StepReport{State: store.RunOmitted, Summary: "Ben left this step out, so it did not run."})
	h.approve(steps[1])
	if req := h.request(raised.ID); req.State != store.RequestAnswered || string(req.Answer) != `{"decision":"approved"}` {
		t.Errorf("request = %s %s; want answered, approved", req.State, req.Answer)
	}
	h.report(steps[1].ID, StepReport{StartedAt: t0, State: store.RunRunning})
	got := h.report(steps[1].ID, ran(store.RunSucceeded, 0, t0, time.Second, "ip-10-0-0-1   Ready"))
	if got.State != store.RunSucceeded {
		t.Fatalf("step 2 = %s; want it run after the left-out step", got.State)
	}
	if err := h.flow.DeliverRuns(h.ctx); err != nil || len(h.sent) != 1 {
		t.Fatalf("delivered %v, %v; want the result", h.sent, err)
	}
	for _, want := range []string{
		"Your run " + raised.ID + " finished: the steps Ben approved succeeded. He left out step 1, which did not run.",
		"Step 1, aws --profile staging --region us-west-2 eks list-clusters: omitted, not run.",
	} {
		if !strings.Contains(h.sent[0], want) {
			t.Errorf("message lacks %q:\n%s", want, h.sent[0])
		}
	}
}

func TestAFailedStepSkipsAnApprovedOne(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	raised, steps := h.raiseTwoStepRun()
	h.approve(steps...)
	h.report(steps[0].ID, ran(store.RunFailed, 1, time.Now(), time.Second, "boom"))
	got := h.report(steps[1].ID, StepReport{State: store.RunSkipped})
	if got.State != store.RunSkipped || got.Summary != "not run: step 1 failed" {
		t.Errorf("step 2 = %s %q; want skipped by the daemon", got.State, got.Summary)
	}
	if _, err := h.flow.ReportRunStep(h.ctx, steps[1].ID, StepReport{State: store.RunRunning}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("run a skipped step: %v; want it refused", err)
	}
	if req := h.request(raised.ID); string(req.Answer) != `{"decision":"approved"}` {
		t.Errorf("answer = %s; want approved", req.Answer)
	}
}

func TestATurnEndingWhileARunExecutesRaisesNoReview(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, steps := h.raiseTwoStepRun()
	h.approve(steps...)
	h.report(steps[0].ID, StepReport{State: store.RunRunning})

	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v; want no review while the task waits on its run", open)
	}
}

func TestWaitRunTakesTheResultInsteadOfASend(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	raised, steps := h.raiseTwoStepRun()

	type waited struct {
		msg  string
		done bool
		err  error
	}
	got := make(chan waited, 1)
	go func() {
		msg, done, err := h.flow.WaitRun(h.ctx, raised.ID, time.Minute)
		got <- waited{msg, done, err}
	}()
	deadline := time.Now().Add(time.Minute)
	for {
		h.flow.mu.Lock()
		registered := h.flow.waiters[raised.ID] != nil
		h.flow.mu.Unlock()
		if registered {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("WaitRun never registered")
		}
		time.Sleep(time.Millisecond)
	}
	h.report(steps[0].ID, StepReport{State: store.RunSucceeded})
	h.report(steps[1].ID, StepReport{State: store.RunSucceeded})
	if err := h.flow.DeliverRuns(h.ctx); err != nil {
		t.Fatal(err)
	}

	w := <-got
	if w.err != nil || !w.done || !strings.Contains(w.msg, "all 2 steps succeeded") {
		t.Errorf("WaitRun = %q, %t, %v; want the result", w.msg, w.done, w.err)
	}
	if len(h.sent) != 0 || len(h.waits()) != 1 {
		t.Errorf("sent %v with waits %v; want the waiter to have taken it and the wait kept until it acknowledges", h.sent, h.waits())
	}
	if err := h.flow.DeliverRuns(h.ctx); err != nil || len(h.sent) != 0 {
		t.Errorf("a retry before the acknowledgement sent %v, %v; want nothing", h.sent, err)
	}
	if err := h.flow.AckRun(h.ctx, raised.ID); err != nil || len(h.waits()) != 0 {
		t.Errorf("after the acknowledgement: waits %v, %v; want none", h.waits(), err)
	}
}

func TestAResultHandedToADeadWaiterIsPasted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	raised, steps := h.raiseTwoStepRun()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	h.flow.now = func() time.Time { return now }
	h.flow.mu.Lock()
	h.flow.waiters[raised.ID] = make(chan string, 1)
	h.flow.mu.Unlock()
	h.report(steps[0].ID, StepReport{State: store.RunDenied, Summary: "no"})

	if err := h.flow.DeliverRuns(h.ctx); err != nil || len(h.sent) != 0 {
		t.Fatalf("sent %v, %v; want the result handed to the waiter", h.sent, err)
	}
	now = now.Add(ackGrace)
	if err := h.flow.DeliverRuns(h.ctx); err != nil || len(h.sent) != 1 || len(h.waits()) != 0 {
		t.Errorf("after the grace: sent %v, waits %v, %v; want it pasted and the wait ended", h.sent, h.waits(), err)
	}
}

func TestWaitRunReportsPendingAfterItsBound(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	raised, _ := h.raiseTwoStepRun()

	msg, done, err := h.flow.WaitRun(h.ctx, raised.ID, 10*time.Millisecond)
	if err != nil || done || msg != "" {
		t.Errorf("WaitRun = %q, %t, %v; want pending", msg, done, err)
	}
	if len(h.flow.waiters) != 0 {
		t.Errorf("waiters left behind: %v", h.flow.waiters)
	}
}

func TestAFailedDeliveryKeepsTheWaitForTheNextTry(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, steps := h.raiseTwoStepRun()
	h.report(steps[0].ID, StepReport{State: store.RunDenied, Summary: "no"})

	h.sendErr = errors.New("tmux is gone")
	if err := h.flow.DeliverRuns(h.ctx); err == nil {
		t.Fatal("delivery succeeded with a failing send")
	}
	if len(h.waits()) != 1 {
		t.Fatalf("waits = %+v; want the run's wait kept", h.waits())
	}
	h.sendErr = nil
	if err := h.flow.DeliverRuns(h.ctx); err != nil || len(h.sent) != 1 || len(h.waits()) != 0 {
		t.Errorf("retry: sent %v, waits %v, %v; want delivered once and the wait ended", h.sent, h.waits(), err)
	}
}

func TestUnfinishedRunsListsWhatTheLaptopMayStillActOn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	pending, _ := h.raiseTwoStepRun()
	done, doneSteps := h.raiseTwoStepRun()
	h.report(doneSteps[0].ID, StepReport{State: store.RunDenied, Summary: "no"})

	runs, err := h.flow.UnfinishedRuns(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != pending.ID || runs[0].Outcome != store.RunPending || runs[0].Run.Steps[0].Capture["cluster"] != ".clusters[0]" {
		t.Errorf("unfinished = %+v; want only %s, pending, with its steps", runs, pending.ID)
	}
	all, err := h.flow.ListRuns(h.ctx, h.task.ID, time.Time{})
	if err != nil || len(all) != 2 || all[1].ID != done.ID || all[1].Outcome != store.RunDenied {
		t.Errorf("all runs = %+v, %v", all, err)
	}
}

func TestAnAskFromTheLaptopIsTheTasksWaitUntilItIsCleared(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, steps := h.raiseTwoStepRun()
	h.approve(steps...)
	if v := h.view(); v.State != task.Waiting {
		t.Fatalf("approved: %s %q; want waiting on the run", v.State, v.Reason)
	}

	pin := Ask{TaskID: h.task.ID, Key: "r-1:pin", Reason: "Enter your YubiKey PIN: the bastion for 2 approved steps is waiting on it"}
	gone := Ask{TaskID: "t-gone", Key: "r-2:start", Reason: "Start a bastion"}
	if err := h.flow.SetAsks(h.ctx, []Ask{pin, gone}); err != nil {
		t.Fatal(err)
	}
	if v := h.view(); v.State != task.Waiting || v.Reason != pin.Reason+" (top left)" {
		t.Errorf("with the PIN asked for: %s %q; want waiting, pointing at the page's bastion prompt", v.State, v.Reason)
	}
	if err := h.flow.SetAsks(h.ctx, nil); err != nil {
		t.Fatal(err)
	}
	if v := h.view(); v.State != task.Waiting {
		t.Errorf("after the PIN: %s %q; want waiting on the run again", v.State, v.Reason)
	}
	if err := h.flow.SetAsks(h.ctx, []Ask{{TaskID: h.task.ID, Key: "k", Reason: ""}}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("an ask with no reason: %v; want it refused", err)
	}
}

func TestWaitRunReturnsAtOnceForAHeldPCIStep(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	raised, steps := h.raiseTwoStepRun()

	got := make(chan string, 1)
	go func() {
		msg, done, err := h.flow.WaitRun(h.ctx, raised.ID, time.Minute)
		if err != nil || done {
			msg = fmt.Sprintf("done %t, err %v", done, err)
		}
		got <- msg
	}()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(time.Millisecond) {
		h.flow.mu.Lock()
		registered := h.flow.waiters[raised.ID] != nil
		h.flow.mu.Unlock()
		if registered {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("WaitRun never registered")
		}
	}
	h.report(steps[0].ID, StepReport{State: store.RunApproved})
	h.report(steps[1].ID, StepReport{State: store.RunApproved})
	h.report(steps[0].ID, StepReport{State: store.RunApproved, Summary: HeldSummary})
	select {
	case msg := <-got:
		if !strings.Contains(msg, "waiting for the PCI tailnet") {
			t.Fatalf("WaitRun = %q; want it held", msg)
		}
	case <-time.After(time.Minute):
		t.Fatal("WaitRun did not return when the step was held")
	}

	msg, done, err := h.flow.WaitRun(h.ctx, raised.ID, 10*time.Second)
	if err != nil || done || !strings.Contains(msg, "waiting for the PCI tailnet") {
		t.Errorf("a second WaitRun = %q, %t, %v; want held at once", msg, done, err)
	}
	h.report(steps[0].ID, StepReport{State: store.RunSucceeded})
	h.report(steps[1].ID, StepReport{State: store.RunSucceeded})
	if err := h.flow.DeliverRuns(h.ctx); err != nil || len(h.sent) != 1 {
		t.Errorf("sent %v, %v; want the result pasted into the session", h.sent, err)
	}
}
