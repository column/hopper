package workflow

import (
	"errors"
	"testing"
	"time"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
)

func (r *startRig) dateWaits(taskID string) []store.Timer {
	r.t.Helper()
	waits, err := r.store.ListTimers(r.ctx, store.TimerFilter{OwnerID: taskID, Kind: store.TimerWait, State: store.TimerPending})
	if err != nil {
		r.t.Fatal(err)
	}
	return waits
}

func (r *startRig) wokenWith(taskID string) []string {
	r.t.Helper()
	msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: taskID, Kind: MessageWaitOver})
	if err != nil {
		r.t.Fatal(err)
	}
	var bodies []string
	for _, m := range msgs {
		bodies = append(bodies, m.Body)
	}
	return bodies
}

func (r *startRig) pollTimers() {
	r.t.Helper()
	if err := r.flow.PollTimers(r.ctx); err != nil {
		r.t.Fatal(err)
	}
}

func TestAChatThatWaitsIsLaterUntilHopperWakesIt(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	sess := r.liveSession(chat.ID)
	if _, err := r.flow.AddTodo(r.ctx, sess.ID, "Check the stack again", store.TodoInProgress); err != nil {
		t.Fatal(err)
	}
	checkVerdict(t, r.view(chat.ID), task.NeedsYou, "Stopped with 1 todo open")

	until := r.now.Add(2 * time.Minute)
	if _, err := r.flow.WaitUntil(r.ctx, sess.ID, until, "next pass"); err != nil {
		t.Fatal(err)
	}
	checkVerdict(t, r.view(chat.ID), task.Waiting, "Waiting until "+until.Local().Format("15:04")+": next pass")

	r.now = r.now.Add(time.Minute)
	r.pollTimers()
	if woken := r.wokenWith(chat.ID); len(woken) != 0 {
		t.Fatalf("woken a minute early with %q", woken)
	}

	r.now = until
	r.pollTimers()
	r.pollTimers()
	if woken := r.wokenWith(chat.ID); len(woken) != 1 || woken[0] != "Wait over: next pass" {
		t.Errorf("woken with %q, want once with the reason", woken)
	}
	if waits := r.dateWaits(chat.ID); len(waits) != 0 {
		t.Errorf("waits after waking = %+v", waits)
	}
}

func TestAnythingThatStartsATurnEndsTheWait(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	sess := r.liveSession(chat.ID)
	if _, err := r.flow.WaitUntil(r.ctx, sess.ID, r.now.Add(time.Hour), "next pass"); err != nil {
		t.Fatal(err)
	}
	// Ben replies in the meantime.
	if err := r.flow.AfterTurnStart(r.ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	if waits := r.dateWaits(chat.ID); len(waits) != 0 {
		t.Errorf("waits after a turn started = %+v", waits)
	}
	r.now = r.now.Add(2 * time.Hour)
	r.pollTimers()
	if woken := r.wokenWith(chat.ID); len(woken) != 0 {
		t.Errorf("woken after the wait ended with %q", woken)
	}
}

func TestANewWaitReplacesTheOldAndAClosedTaskIsNotWoken(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	r.now = r.now.Truncate(time.Second)
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	sess := r.liveSession(chat.ID)
	for _, d := range []time.Duration{time.Hour, 10 * time.Minute} {
		if _, err := r.flow.WaitUntil(r.ctx, sess.ID, r.now.Add(d), "next pass"); err != nil {
			t.Fatal(err)
		}
	}
	if waits := r.dateWaits(chat.ID); len(waits) != 1 || waits[0].DueAt.Sub(r.now) != 10*time.Minute {
		t.Fatalf("waits = %+v, want the second alone", waits)
	}
	if _, err := r.store.UpdateTask(r.ctx, chat.ID, func(t *store.Task) error {
		t.Stage, t.ClosedAt = store.StageClosed, r.now
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r.now = r.now.Add(time.Hour)
	r.pollTimers()
	if woken := r.wokenWith(chat.ID); len(woken) != 0 {
		t.Errorf("a closed task was woken with %q", woken)
	}
	if waits := r.dateWaits(chat.ID); len(waits) != 0 {
		t.Errorf("a closed task's wait stayed: %+v", waits)
	}
}

func TestWaitUntilRefusesTimesOutsideTheNextWeek(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	sess := r.liveSession(chat.ID)
	for name, c := range map[string]struct {
		until time.Time
		why   string
	}{
		"passed":    {r.now.Add(-time.Minute), "next pass"},
		"now":       {r.now, "next pass"},
		"too far":   {r.now.Add(8 * 24 * time.Hour), "next pass"},
		"no reason": {r.now.Add(time.Hour), " "},
		"two lines": {r.now.Add(time.Hour), "next\npass"},
		"no time":   {time.Time{}, "next pass"},
	} {
		if _, err := r.flow.WaitUntil(r.ctx, sess.ID, c.until, c.why); !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}
	if waits := r.dateWaits(chat.ID); len(waits) != 0 {
		t.Errorf("refused waits were kept: %+v", waits)
	}
	if _, err := r.flow.WaitUntil(r.ctx, sess.ID, r.now.Add(7*24*time.Hour), "next week"); err != nil {
		t.Errorf("seven days: %v", err)
	}
}

func TestAWaitTimerHoldsAQueuedTaskUntilItEnds(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	queued := r.queue("ENG-1", "Waits")
	timer, err := r.store.CreateTimer(r.ctx, store.Timer{OwnerKind: store.TimerOwnerTask, OwnerID: queued.ID, Kind: store.TimerWait, DueAt: r.now.Add(time.Hour), Reason: "deploy first"})
	if err != nil {
		t.Fatal(err)
	}
	q, err := r.flow.startQueue(r.ctx)
	if err != nil || len(q.line) != 0 {
		t.Fatalf("line = %v, %v; want the waiting task out of it", q.line, err)
	}
	if held, err := r.flow.held(r.ctx, queued.ID); !held || err != nil {
		t.Errorf("held = %t, %v", held, err)
	}
	checkVerdict(t, r.view(queued.ID), task.Waiting, "Waiting until "+timer.DueAt.Local().Format("15:04")+": deploy first")

	if _, err := r.store.UpdateTimer(r.ctx, timer.ID, func(t *store.Timer) error {
		t.State = store.TimerCancelled
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if q, err = r.flow.startQueue(r.ctx); err != nil || len(q.line) != 1 {
		t.Errorf("line = %v, %v; want the task back in it", q.line, err)
	}
}

func TestResolveTimersDatesATimerFromItsEvent(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	timer, err := r.store.CreateTimer(r.ctx, store.Timer{OwnerKind: store.TimerOwnerTask, OwnerID: chat.ID, Kind: store.TimerWait, AfterEvent: "deploy", AfterOffset: 10 * time.Minute, Reason: "check the deploy"})
	if err != nil {
		t.Fatal(err)
	}
	r.now = r.now.Add(24 * time.Hour)
	r.pollTimers()
	if woken := r.wokenWith(chat.ID); len(woken) != 0 {
		t.Fatalf("a timer waiting on its event fired: %q", woken)
	}
	for _, c := range []struct{ owner, event string }{{chat.ID, "merge"}, {"task_other", "deploy"}} {
		if n, err := r.flow.ResolveTimers(r.ctx, c.owner, c.event, r.now); n != 0 || err != nil {
			t.Errorf("resolve %s %s = %d, %v; want none", c.owner, c.event, n, err)
		}
	}
	deployed := r.now
	if n, err := r.flow.ResolveTimers(r.ctx, chat.ID, "deploy", deployed); n != 1 || err != nil {
		t.Fatalf("resolve = %d, %v; want 1", n, err)
	}
	got, err := r.store.GetTimer(r.ctx, timer.ID)
	if err != nil || !got.DueAt.Equal(deployed.Add(10*time.Minute).Truncate(time.Microsecond)) || got.State != store.TimerPending {
		t.Fatalf("timer = %+v, %v; want due 10m after the deploy", got, err)
	}
	if n, err := r.flow.ResolveTimers(r.ctx, chat.ID, "deploy", deployed.Add(time.Hour)); n != 0 || err != nil {
		t.Errorf("a second deploy resolved %d, %v; want the first due time kept", n, err)
	}

	r.now = deployed.Add(9 * time.Minute)
	r.pollTimers()
	if woken := r.wokenWith(chat.ID); len(woken) != 0 {
		t.Fatalf("fired early: %q", woken)
	}
	r.now = deployed.Add(10 * time.Minute)
	r.pollTimers()
	if woken := r.wokenWith(chat.ID); len(woken) != 1 || woken[0] != "Wait over: check the deploy" {
		t.Errorf("woken with %q", woken)
	}
	if got, err := r.store.GetTimer(r.ctx, timer.ID); err != nil || got.State != store.TimerFired || !got.FiredAt.Equal(r.now.Truncate(time.Microsecond)) {
		t.Errorf("timer = %+v, %v; want fired now", got, err)
	}
}

func TestATimerMovedLaterAfterThePollReadItDoesNotFire(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	read, err := r.store.CreateTimer(r.ctx, store.Timer{OwnerKind: store.TimerOwnerTask, OwnerID: chat.ID, Kind: store.TimerWait, DueAt: r.now, Reason: "now"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.UpdateTimer(r.ctx, read.ID, func(t *store.Timer) error {
		t.DueAt = r.now.Add(time.Hour)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	fired, err := r.flow.fireTimer(r.ctx, *read, false)
	if fired || err != nil {
		t.Fatalf("fire = %t, %v; want the moved timer left alone", fired, err)
	}
	if got, err := r.store.GetTimer(r.ctx, read.ID); err != nil || got.State != store.TimerPending {
		t.Errorf("timer = %+v, %v; want still pending", got, err)
	}
	if woken := r.wokenWith(chat.ID); len(woken) != 0 {
		t.Errorf("woken with %q", woken)
	}
}

// TestOnlyAWaitTimerHoldsItsOwner: a later's to_todo timer and a plan's
// plan_wake are the daemon's own, so a task with them pending is in line,
// not held, and shows as it would without them.
func TestOnlyAWaitTimerHoldsItsOwner(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	queued := r.queue("ENG-1", "Files a later")
	before := r.view(queued.ID)
	for _, kind := range []store.TimerKind{store.TimerToTodo, store.TimerPlanWake} {
		if _, err := r.store.CreateTimer(r.ctx, store.Timer{
			OwnerKind: store.TimerOwnerTask, OwnerID: queued.ID, Kind: kind, DueAt: r.now.Add(time.Hour), Payload: []byte(`{"ticket":"ENG-9"}`), Reason: "not a hold",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if held, err := r.flow.held(r.ctx, queued.ID); held || err != nil {
		t.Errorf("held = %t, %v", held, err)
	}
	checkVerdict(t, r.view(queued.ID), before.State, before.Reason)
	q, err := r.flow.startQueue(r.ctx)
	if err != nil || len(q.line) != 1 {
		t.Fatalf("line = %v, %v; want the task in it", q.line, err)
	}
	r.poll()
	if got := r.task(queued.ID); got.Stage != store.StageCoding {
		t.Errorf("stage = %s; want it started", got.Stage)
	}
}
