package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestBriefIsCreatedOnFirstWriteAndKeepsItsLists(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetBrief(ctx, task.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("before any write: got %v, want ErrNotFound", err)
	}

	_, err = s.UpdateBrief(ctx, task.ID, EventBriefStopBlocked, func(b *Brief) error {
		b.StopBlockedSession, b.StopBlockedTurn = "s-1", 2
		return nil
	})
	if err != nil {
		t.Fatalf("first write: %v", err)
	}
	got, err := s.GetBrief(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.StopBlockedIn("s-1", 2) || got.WrittenIn("", 0) || got.Done == nil {
		t.Errorf("after a block: %+v, want blocked in s-1/2, never written, empty lists", got)
	}

	updatedAt := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	_, err = s.UpdateBrief(ctx, task.ID, EventBriefUpdated, func(b *Brief) error {
		b.Goal, b.Status = "goal", "status"
		b.Done, b.Next, b.Decided = []string{"a", "b"}, []string{"c"}, nil
		b.SessionID, b.Turn, b.UpdatedAt = "s-1", 2, updatedAt
		return nil
	})
	if err != nil {
		t.Fatalf("set: %v", err)
	}
	got, err = s.GetBrief(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Goal != "goal" || !slices.Equal(got.Done, []string{"a", "b"}) || !slices.Equal(got.Next, []string{"c"}) ||
		len(got.Decided) != 0 || !got.WrittenIn("s-1", 2) || got.WrittenIn("s-1", 3) || !got.UpdatedAt.Equal(updatedAt) {
		t.Errorf("after set: %+v", got)
	}

	if _, err := s.UpdateBrief(ctx, "t-missing", EventBriefUpdated, func(*Brief) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Errorf("brief of a missing task: got %v, want ErrNotFound", err)
	}
}
