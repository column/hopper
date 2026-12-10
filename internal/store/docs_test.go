package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

func TestDocsAreRecordedAndListedInOrder(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if docs, err := s.ListDocs(ctx, task.ID); err != nil || docs == nil || len(docs) != 0 {
		t.Fatalf("docs before any = %v, %v; want an empty list", docs, err)
	}

	var first, second *Doc
	err = s.InTx(ctx, func(tx Tx) error {
		if first, err = tx.CreateDoc(ctx, Doc{ID: "d-named", TaskID: task.ID, Kind: DocDiff, Title: "Diff (1 file)", Path: "/docs/a.diff", Round: 1}); err != nil {
			return err
		}
		second, err = tx.CreateDoc(ctx, Doc{TaskID: task.ID, Kind: DocMarkdown, Path: "/docs/plan.md"})
		return err
	})
	if err != nil {
		t.Fatalf("create docs: %v", err)
	}
	if first.ID != "d-named" || second.ID == "" || first.CreatedAt.IsZero() {
		t.Errorf("created %+v and %+v", first, second)
	}
	docs, err := s.ListDocs(ctx, task.ID)
	if err != nil || len(docs) != 2 || docs[0] != *first || docs[1] != *second {
		t.Errorf("docs = %+v, %v", docs, err)
	}
	if got, err := s.GetDoc(ctx, first.ID); err != nil || *got != *first {
		t.Errorf("get = %+v, %v", got, err)
	}
	if _, err := s.GetDoc(ctx, "d-missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("get missing = %v, want ErrNotFound", err)
	}

	for name, d := range map[string]Doc{
		"no task":      {Kind: DocDiff, Path: "/x"},
		"no path":      {TaskID: task.ID, Kind: DocDiff},
		"unknown kind": {TaskID: task.ID, Kind: "pdf", Path: "/x"},
		"unknown task": {TaskID: "t-missing", Kind: DocDiff, Path: "/x"},
	} {
		err := s.InTx(ctx, func(tx Tx) error {
			_, err := tx.CreateDoc(ctx, d)
			return err
		})
		if err == nil {
			t.Errorf("%s: created", name)
		}
	}
}

func TestResetLoopRemovesItAndRecordsWhatItWas(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	err = s.InTx(ctx, func(tx Tx) error {
		if err := tx.ResetLoop(ctx, task.ID); err != nil {
			return err
		}
		if err := tx.SaveLoop(ctx, &Loop{TaskID: task.ID, Round: 3, Phase: LoopPhaseBen, WaitingOn: WaitingOnBen}); err != nil {
			return err
		}
		return tx.ResetLoop(ctx, task.ID)
	})
	if err != nil {
		t.Fatalf("reset: %v", err)
	}
	if _, err := s.GetLoop(ctx, task.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("loop after reset: %v, want ErrNotFound", err)
	}
	events, err := s.EventsAfter(ctx, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	var resets []Loop
	for _, e := range events {
		if e.Type == EventLoopReset {
			var l Loop
			if err := json.Unmarshal(e.Payload, &l); err != nil {
				t.Fatal(err)
			}
			resets = append(resets, l)
		}
	}
	if len(resets) != 1 || resets[0].Round != 3 || resets[0].Phase != LoopPhaseBen {
		t.Errorf("reset events = %+v, want one with the loop as it was", resets)
	}
}

func TestCurrentLoopEventsStopAtTheLastReset(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	add := func(tx Tx, typ LoopEventType, body string) error {
		_, err := tx.AddLoopEvent(ctx, LoopEvent{TaskID: task.ID, Round: 1, Type: typ, Body: body})
		return err
	}
	var current []LoopEvent
	err = s.InTx(ctx, func(tx Tx) error {
		if err := add(tx, LoopReady, "old"); err != nil {
			return err
		}
		if err := tx.SaveLoop(ctx, &Loop{TaskID: task.ID, Round: 2, Phase: LoopPhaseBen, WaitingOn: WaitingOnBen}); err != nil {
			return err
		}
		if err := tx.ResetLoop(ctx, task.ID); err != nil {
			return err
		}
		if err := add(tx, LoopFeedback, "new"); err != nil {
			return err
		}
		current, err = tx.CurrentLoopEvents(ctx, task.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(current) != 1 || current[0].Body != "new" {
		t.Errorf("current = %+v, want only the new loop's feedback", current)
	}
	all, err := s.ListLoopEvents(ctx, task.ID)
	if err != nil || len(all) != 3 || all[1].Type != LoopReset {
		t.Errorf("history = %+v, %v; want ready, reset, feedback", all, err)
	}
}
