package workflow

import (
	"context"
	"testing"
	"time"

	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
)

// shipTask records a land as the deploy of the task's current ship attempt,
// as Landed does for a repo with no deploy command.
func shipTask(t *testing.T, st *store.Store, taskID string) {
	t.Helper()
	ctx := context.Background()
	if err := st.InTx(ctx, func(tx store.Tx) error {
		_, _, err := tx.RecordDeploy(ctx, store.Deploy{TaskID: taskID, Kind: store.DeployLand})
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// wantDeploys checks the task's deploys against want, ignoring IDs, and
// their times when want has none.
func wantDeploys(t *testing.T, st *store.Store, taskID string, want ...store.Deploy) {
	t.Helper()
	got, err := st.ListDeploys(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("deploys of %s = %+v, want %+v", taskID, got, want)
	}
	for i, d := range got {
		w := want[i]
		w.ID, w.TaskID = d.ID, taskID
		if _, isPR := pr.ParseURL(w.Ref); isPR && w.PR == "" {
			w.PR = w.Ref
		}
		if w.At.IsZero() {
			w.At = d.At
		}
		if d != w || d.At.IsZero() {
			t.Errorf("deploy %d of %s = %+v, want %+v", i, taskID, d, w)
		}
	}
}

// TestADeployDatesTheTimersWaitingOnIt: a check-style timer at deploy+0
// and one at deploy+2h get their due times from the deploy, in the
// transaction that records it, and the step goes from shipping to done.
func TestADeployDatesTheTimersWaitingOnIt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsAndDeploys)
	now, later := timer(t, h, 0), timer(t, h, 2*time.Hour)
	h.toLanding()
	sha := o.Commit("main", "ENG-1: t", map[string]string{"feature.txt": "x\n"})
	if _, err := h.flow.Landed(h.ctx, h.sess.ID, sha); err != nil {
		t.Fatal(err)
	}
	if got := h.step(); got != task.StepShipping {
		t.Errorf("landed, not deployed: step = %q", got)
	}
	if tm, _ := h.store.GetTimer(h.ctx, now); !tm.DueAt.IsZero() {
		t.Errorf("dated before the deploy: %+v", tm)
	}
	if _, err := h.flow.Deployed(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	deploys, _ := h.store.ListDeploys(h.ctx, h.task.ID)
	at := deploys[0].At
	for id, want := range map[string]time.Time{now: at, later: at.Add(2 * time.Hour)} {
		if tm, err := h.store.GetTimer(h.ctx, id); err != nil || !tm.DueAt.Equal(want) {
			t.Errorf("timer %s = %+v, %v; want due %v", id, tm, err, want)
		}
	}
	if got := h.step(); got != task.StepDone {
		t.Errorf("deployed: step = %q", got)
	}
}

func timer(t *testing.T, h *harness, offset time.Duration) string {
	t.Helper()
	tm, err := h.store.CreateTimer(h.ctx, store.Timer{OwnerKind: store.TimerOwnerTask, OwnerID: h.task.ID, Kind: store.TimerWait,
		AfterEvent: eventDeploy, AfterOffset: offset, Reason: "check"})
	if err != nil {
		t.Fatal(err)
	}
	return tm.ID
}

func (h *harness) step() task.Step {
	h.t.Helper()
	v, err := h.flow.TaskView(h.ctx, *h.task0())
	if err != nil {
		h.t.Fatal(err)
	}
	return v.Step
}

// TestAFixToShippedWorkIsTheNextAttempt: sending landed, deployed work back
// to coding starts attempt 2, which has no deploy, so the ticket is coding
// again and its next land and deploy are recorded as attempt 2.
func TestAFixToShippedWorkIsTheNextAttempt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsAndDeploys)
	h.toLanding()
	first := o.Commit("main", "ENG-1: t", map[string]string{"feature.txt": "x\n"})
	if _, err := h.flow.Landed(h.ctx, h.sess.ID, first); err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.Deployed(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.readyFor(request.StageCoding, ""); err != nil {
		t.Fatal(err)
	}
	tk := h.task0()
	if tk.ShipAttempt != 2 || tk.LandedSHA != "" || tk.Stage != store.StageCoding {
		t.Fatalf("after ready coding: attempt %d, landed %q, stage %s", tk.ShipAttempt, tk.LandedSHA, tk.Stage)
	}
	if got := h.step(); got != task.StepCoding {
		t.Errorf("step = %q, want coding", got)
	}
	// The fix goes through review and lands as Landed records it.
	fix := o.Commit("main", "ENG-1: fix", map[string]string{"feature.txt": "y\n"})
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.Stage, t.LandedSHA = store.StageLanded, fix
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := h.step(); got != task.StepShipping {
		t.Errorf("the fix landed: step = %q, want shipping; attempt 1's deploy counts for nothing", got)
	}
	if _, err := h.flow.Deployed(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	url := "https://github.com/column/hopper/commit/"
	wantDeploys(t, h.store, h.task.ID,
		store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployDeploy, SHA: first, Ref: url + first},
		store.Deploy{Attempt: 2, Repo: "hopper", Kind: store.DeployDeploy, SHA: fix, Ref: url + fix})
}

// TestBackfillRecordsWhatShippedBeforeDeploysOnce: an open task deployed,
// one landed in a repo with no deploy command and one whose PR merged get
// attempt-1 deploys; one landed awaiting its deploy, a closed one and a
// coding one get none. It runs once.
func TestBackfillRecordsWhatShippedBeforeDeploysOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landsOnMain(landsOnly)
	deployedAt := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	mk := func(tk store.Task) string {
		t.Helper()
		tk.Repo = "hopper"
		c, err := h.store.CreateTask(h.ctx, tk)
		if err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	deployed := mk(store.Task{Title: "deployed", Stage: store.StageLanded, LandedSHA: "aaa", DeployedAt: deployedAt})
	landed := mk(store.Task{Title: "landed", Stage: store.StageLanded, LandedSHA: "bbb"})
	merged := mk(store.Task{Title: "merged", Stage: store.StagePR})
	mergedOld := mk(store.Task{Title: "merged before merge commits were stored", Stage: store.StagePR})
	closed := mk(store.Task{Title: "closed", Stage: store.StageLanded, LandedSHA: "ccc", ClosedAt: deployedAt})
	coding := mk(store.Task{Title: "coding", Stage: store.StageCoding})
	if err := h.store.InTx(h.ctx, func(tx store.Tx) error {
		if _, err := tx.SavePR(h.ctx, store.PR{TaskID: merged, Number: 9, URL: "https://github.com/column/hopper/pull/9", State: store.PRMerged, MergeSHA: "ddd"}); err != nil {
			return err
		}
		_, err := tx.SavePR(h.ctx, store.PR{TaskID: mergedOld, Number: 10, URL: "https://github.com/column/hopper/pull/10", State: store.PRMerged})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// It runs before the daemon listens, so it must not wait on GitHub.
	github := &recordingGH{}
	h.flow.gh, h.flow.ghRead = github, github
	check, err := h.store.CreateTimer(h.ctx, store.Timer{OwnerKind: store.TimerOwnerTask, OwnerID: landed, Kind: store.TimerWait,
		AfterEvent: eventDeploy, Reason: "check"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.flow.BackfillDeploys(h.ctx); err != nil {
		t.Fatal(err)
	}
	if tm, err := h.store.GetTimer(h.ctx, check.ID); err != nil || tm.DueAt.IsZero() {
		t.Errorf("a deploy+0 timer of a backfilled task = %+v, %v; want it dated", tm, err)
	}
	wantDeploys(t, h.store, deployed, store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployDeploy, SHA: "aaa", At: deployedAt, Note: "backfilled"})
	wantDeploys(t, h.store, landed, store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployLand, SHA: "bbb", Note: "backfilled"})
	wantDeploys(t, h.store, merged, store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployMerge, SHA: "ddd",
		Ref: "https://github.com/column/hopper/pull/9", Note: "backfilled"})
	wantDeploys(t, h.store, mergedOld, store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployMerge,
		Ref: "https://github.com/column/hopper/pull/10", Note: "backfilled"})
	if len(github.calls) != 0 {
		t.Errorf("the backfill called gh: %q", github.calls)
	}
	wantDeploys(t, h.store, closed)
	wantDeploys(t, h.store, coding)

	if _, err := h.store.UpdateTask(h.ctx, coding, func(t *store.Task) error { t.Stage = store.StageLanded; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := h.flow.BackfillDeploys(h.ctx); err != nil {
		t.Fatal(err)
	}
	wantDeploys(t, h.store, coding)
	if open := h.open(); len(open) != 0 {
		t.Errorf("the backfill raised %+v", open)
	}
}

// TestAPlanCountsItsTicketsBySteps: the plan's view gives each ticket its
// step and counts them, and a ticket counts as ended only once it is done.
func TestAPlanCountsItsTicketsBySteps(t *testing.T) {
	t.Parallel()
	l := newLivingPlan(t)
	schema, _ := l.child(0, store.StageLanded)
	l.child(1, store.StageCoding)
	view := func() *PlanView {
		t.Helper()
		v, err := l.flow.PlanView(l.ctx, *l.task(l.plan.ID))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := view()
	if v.Tickets[0].Step != task.StepShipping || v.Tickets[1].Step != task.StepCoding {
		t.Errorf("steps = %s, %s", v.Tickets[0].Step, v.Tickets[1].Step)
	}
	if want := []StepCount{{task.StepCoding, 1}, {task.StepShipping, 1}}; !equalCounts(v.Steps, want) {
		t.Errorf("counts = %+v, want %+v", v.Steps, want)
	}
	p, _ := l.store.GetPlan(l.ctx, l.plan.ID)
	if _, ended, err := l.flow.planTicketsState(l.ctx, *l.task(l.plan.ID), p); err != nil || len(ended) != 0 {
		t.Errorf("ended with nothing deployed = %v, %v", ended, err)
	}
	shipTask(t, l.store, schema.ID)
	if want := []StepCount{{task.StepCoding, 1}, {task.StepDone, 1}}; !equalCounts(view().Steps, want) {
		t.Errorf("counts after the deploy = %+v, want %+v", view().Steps, want)
	}
	if _, ended, err := l.flow.planTicketsState(l.ctx, *l.task(l.plan.ID), p); err != nil || len(ended) != 1 || ended[0] != schema.Ticket {
		t.Errorf("ended after the deploy = %v, %v", ended, err)
	}
}

func equalCounts(a, b []StepCount) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
