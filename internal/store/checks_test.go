package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/column/hopper/internal/checks"
)

func TestChecksCarryTheirTimersDueTimeAndAreDecidedOnce(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "checked"})
	if err != nil {
		t.Fatal(err)
	}
	due := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
	var onDeploy, dated *Check
	err = s.InTx(ctx, func(tx Tx) error {
		var err error
		if onDeploy, err = tx.CreateCheck(ctx, Check{TaskID: task.ID, What: " the page loads ", Offset: 2 * time.Hour},
			Timer{AfterEvent: "deploy", Reason: "check"}); err != nil {
			return err
		}
		dated, err = tx.CreateCheck(ctx, Check{TaskID: task.ID, What: "no errors"}, Timer{DueAt: due, Reason: "check"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if onDeploy.What != "the page loads" || onDeploy.State != checks.Waiting || !onDeploy.DueAt.IsZero() {
		t.Errorf("check on deploy = %+v", onDeploy)
	}
	timer, err := s.GetTimer(ctx, onDeploy.TimerID)
	if err != nil {
		t.Fatal(err)
	}
	if timer.Kind != TimerCheck || timer.AfterEvent != "deploy" || timer.AfterOffset != 2*time.Hour || string(timer.Payload) != `{"check_id":"`+onDeploy.ID+`"}` {
		t.Errorf("its timer = %+v", timer)
	}
	got, err := s.GetCheck(ctx, dated.ID)
	if err != nil || !got.DueAt.Equal(due) {
		t.Fatalf("dated check = %+v, %v; want due %v", got, err, due)
	}

	err = s.InTx(ctx, func(tx Tx) error {
		_, err := tx.UpdateCheck(ctx, dated.ID, func(c *Check) error {
			c.State, c.Evidence, c.What = checks.Passed, "200 OK", "renamed"
			return nil
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	passed, err := s.ListChecks(ctx, CheckFilter{TaskID: task.ID, States: []checks.State{checks.Passed}})
	if err != nil {
		t.Fatal(err)
	}
	if len(passed) != 1 || passed[0].What != "no errors" || passed[0].Evidence != "200 OK" || passed[0].DecidedAt.IsZero() {
		t.Errorf("passed = %+v", passed)
	}
	open, err := s.ListChecks(ctx, CheckFilter{States: []checks.State{checks.Waiting, checks.Running, checks.Failed}})
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].ID != onDeploy.ID {
		t.Errorf("unresolved = %+v", open)
	}
	events, err := s.EventsAfter(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[EventType]int{}
	for _, e := range events {
		counts[e.Type]++
	}
	if counts[EventCheckAdded] != 2 || counts[EventCheckUpdated] != 1 {
		t.Errorf("events = %v", counts)
	}
}
