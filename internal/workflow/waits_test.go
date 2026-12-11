package workflow

import (
	"errors"
	"testing"
	"time"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
)

func (r *startRig) dateWaits(taskID string) []store.Wait {
	r.t.Helper()
	waits, err := r.store.ListWaits(r.ctx, store.WaitFilter{TaskID: taskID, Kind: store.WaitDate})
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

func (r *startRig) pollDateWaits() {
	r.t.Helper()
	if err := r.flow.PollDateWaits(r.ctx); err != nil {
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
	r.pollDateWaits()
	if woken := r.wokenWith(chat.ID); len(woken) != 0 {
		t.Fatalf("woken a minute early with %q", woken)
	}

	r.now = until
	r.pollDateWaits()
	r.pollDateWaits()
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
	r.pollDateWaits()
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
	if waits := r.dateWaits(chat.ID); len(waits) != 1 || waits[0].Until.Sub(r.now) != 10*time.Minute {
		t.Fatalf("waits = %+v, want the second alone", waits)
	}
	if _, err := r.store.UpdateTask(r.ctx, chat.ID, func(t *store.Task) error {
		t.Stage, t.ClosedAt = store.StageClosed, r.now
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r.now = r.now.Add(time.Hour)
	r.pollDateWaits()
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
