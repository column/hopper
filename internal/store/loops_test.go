package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/column/hopper/internal/ids"
)

func TestSaveLoopUpsertsAndRecordsEachChange(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	fixed := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return fixed }
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	if _, err := s.GetLoop(ctx, task.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get before save = %v, want ErrNotFound", err)
	}
	err = s.InTx(ctx, func(tx Tx) error {
		if err := tx.SaveLoop(ctx, &Loop{TaskID: task.ID, Round: 1, Phase: LoopPhaseAgent, WaitingOn: WaitingOnReviewer}); err != nil {
			return err
		}
		return tx.SaveLoop(ctx, &Loop{TaskID: task.ID, Round: 2, Phase: LoopPhaseBen, WaitingOn: WaitingOnBen, Extended: 1})
	})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := s.GetLoop(ctx, task.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	want := Loop{TaskID: task.ID, Round: 2, Phase: LoopPhaseBen, WaitingOn: WaitingOnBen, Extended: 1, UpdatedAt: fixed}
	if *got != want {
		t.Errorf("loop = %+v, want %+v", *got, want)
	}

	events, err := s.EventsAfter(ctx, 0, 10)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	var updates []Loop
	for _, e := range events {
		if e.Type != EventLoopUpdated {
			continue
		}
		var l Loop
		if err := json.Unmarshal(e.Payload, &l); err != nil {
			t.Fatalf("decode %s: %v", e.Payload, err)
		}
		updates = append(updates, l)
	}
	if len(updates) != 2 || updates[0].Round != 1 || updates[1].Phase != LoopPhaseBen {
		t.Errorf("loop.updated events = %+v, want one per save", updates)
	}
}

func TestSaveLoopRefusesWhatItCannotRead(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	for name, l := range map[string]Loop{
		"no task":       {Phase: LoopPhaseAgent, WaitingOn: WaitingOnCoder},
		"unknown task":  {TaskID: "t-missing", Phase: LoopPhaseAgent, WaitingOn: WaitingOnCoder},
		"unknown phase": {TaskID: task.ID, Phase: "human", WaitingOn: WaitingOnCoder},
		"unknown party": {TaskID: task.ID, Phase: LoopPhaseAgent, WaitingOn: "nobody"},
	} {
		err := s.InTx(ctx, func(tx Tx) error { return tx.SaveLoop(ctx, &l) })
		if err == nil {
			t.Errorf("%s: saved", name)
		}
	}
	err = s.InTx(ctx, func(tx Tx) error {
		_, err := tx.AddLoopEvent(ctx, LoopEvent{TaskID: task.ID, Type: "comment"})
		return err
	})
	if err == nil {
		t.Error("a loop event of an unknown type was added")
	}
}

func TestLoopEventsAndVerdictBlocks(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	var before, after, otherTurn bool
	err = s.InTx(ctx, func(tx Tx) error {
		for _, e := range []LoopEvent{
			{TaskID: task.ID, Round: 1, Type: LoopFeedback, Body: "Rename x.", SessionID: "s-r"},
			{TaskID: task.ID, Round: 1, Type: LoopReady, Body: "Renamed.", SessionID: "s-c"},
		} {
			if _, err := tx.AddLoopEvent(ctx, e); err != nil {
				return err
			}
		}
		if before, err = tx.VerdictBlockedIn(ctx, task.ID, "s-r", 3); err != nil {
			return err
		}
		if err := tx.MarkVerdictBlocked(ctx, task.ID, "s-r", 3); err != nil {
			return err
		}
		if after, err = tx.VerdictBlockedIn(ctx, task.ID, "s-r", 3); err != nil {
			return err
		}
		otherTurn, err = tx.VerdictBlockedIn(ctx, task.ID, "s-r", 4)
		return err
	})
	if err != nil {
		t.Fatalf("tx: %v", err)
	}
	if before || !after || otherTurn {
		t.Errorf("blocked before=%v after=%v next turn=%v; want only the marked turn", before, after, otherTurn)
	}
	events, err := s.ListLoopEvents(ctx, task.ID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(events) != 2 || events[0].Type != LoopFeedback || events[1].Body != "Renamed." || ids.Kind(events[0].ID) != ids.Loop {
		t.Errorf("events = %+v, want feedback then ready", events)
	}
}
