package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestRepliesAreListedOldestFirstWithAnEvent(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	for i, body := range []string{"first", "second"} {
		err := s.InTx(ctx, func(tx Tx) error {
			_, err := tx.CreateReply(ctx, Reply{TaskID: task.ID, SessionID: "s-1", Turn: i + 1, Body: body})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	replies, err := s.ListReplies(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(replies) != 2 || replies[0].Body != "first" || replies[1].Body != "second" || replies[1].Turn != 2 || replies[0].CreatedAt.IsZero() {
		t.Errorf("replies = %+v, want first then second", replies)
	}
	events, err := s.EventsAfter(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range events {
		if e.Type == EventReplyCreated && e.TaskID == task.ID {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d reply.created events, want 2", n)
	}

	err = s.InTx(ctx, func(tx Tx) error {
		_, err := tx.CreateReply(ctx, Reply{TaskID: "t-nope", SessionID: "s-1", Body: "x"})
		return err
	})
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("reply on a missing task: %v, want not found", err)
	}
}
