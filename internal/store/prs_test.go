package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

func TestPRIsSavedAndUpdatedWithAnEventPerChange(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPR(ctx, task.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pr before any = %v, want ErrNotFound", err)
	}
	save := func(p PR) bool {
		t.Helper()
		var changed bool
		err := s.InTx(ctx, func(tx Tx) error {
			var err error
			changed, err = tx.SavePR(ctx, p)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return changed
	}
	p := PR{TaskID: task.ID, Number: 7, URL: "https://github.com/column/hopper/pull/7", HeadSHA: "abc", State: PROpen, CI: "pending",
		Mergeable: "unknown"}
	if !save(p) {
		t.Error("the first save did not count as a change")
	}
	if save(p) {
		t.Error("saving the same PR again counted as a change")
	}
	p.CI, p.Failing, p.Reviewers = "failing", []string{"build"}, []string{"column-reviewbot"}
	if !save(p) {
		t.Error("a new CI state did not count as a change")
	}
	got, err := s.GetPR(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CI != "failing" || !slices.Equal(got.Failing, []string{"build"}) || !slices.Equal(got.Reviewers, []string{"column-reviewbot"}) ||
		got.CheckedAt.IsZero() {
		t.Errorf("pr = %+v", got)
	}
	events, err := s.EventsAfter(ctx, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range events {
		if e.Type == EventPRUpdated {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d pr.updated events, want 2", n)
	}
	if prs, err := s.ListPRs(ctx); err != nil || len(prs) != 1 || prs[0].Number != 7 {
		t.Errorf("prs = %+v, %v", prs, err)
	}

	err = s.InTx(ctx, func(tx Tx) error {
		_, err := tx.SavePR(ctx, PR{TaskID: task.ID, Number: 7, State: "draft"})
		return err
	})
	if err == nil {
		t.Error("saved a PR in an unknown state")
	}
}

func TestUpdateWaitsInATransaction(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	update := func(want map[WaitKind][]Wait) bool {
		t.Helper()
		var changed bool
		err := s.InTx(ctx, func(tx Tx) error {
			var err error
			changed, err = tx.UpdateWaits(ctx, task.ID, want)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return changed
	}
	if !update(map[WaitKind][]Wait{WaitCI: {{Key: "7", Reason: "CI running"}}, WaitMerge: nil}) {
		t.Error("adding a wait was not a change")
	}
	if update(map[WaitKind][]Wait{WaitCI: {{Key: "7", Reason: "CI running"}}}) {
		t.Error("the same waits were a change")
	}
	if !update(map[WaitKind][]Wait{WaitCI: nil, WaitReviewers: {{Key: "7", Reason: "Waiting on reviewers"}}}) {
		t.Error("swapping waits was not a change")
	}
	waits, err := s.ListWaits(ctx, WaitFilter{TaskID: task.ID})
	if err != nil || len(waits) != 1 || waits[0].Kind != WaitReviewers {
		t.Errorf("waits = %+v, %v", waits, err)
	}
}

func TestRecordPosted(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t", Ticket: "ENG-1"})
	if err != nil {
		t.Fatal(err)
	}
	record := func() error {
		return s.InTx(ctx, func(tx Tx) error { return tx.RecordPosted(ctx, "c-1", task.ID, "ENG-1") })
	}
	if err := record(); err != nil {
		t.Fatal(err)
	}
	if err := record(); err == nil {
		t.Error("recorded the same comment twice")
	}
}
