package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestPostedNotesAndNudgeCountsRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	fixed := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return fixed }
	task, err := s.CreateTask(ctx, Task{Title: "t", Ticket: "ENG-2"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.GetPosted(ctx, "c-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("get unknown posted: %v", err)
	}
	if _, err := s.CreatePosted(ctx, Posted{LinearCommentID: "c-1", TaskID: "t-missing", Ticket: "ENG-3"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("posted for a missing task: %v", err)
	}
	if _, err := s.CreatePosted(ctx, Posted{LinearCommentID: "c-1", TaskID: task.ID, Ticket: "ENG-3"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetPosted(ctx, "c-1")
	if err != nil || got.TaskID != task.ID || got.Ticket != "ENG-3" || !got.CreatedAt.Equal(fixed) {
		t.Errorf("posted = %+v, %v", got, err)
	}

	var first, again *Note
	var created, createdAgain bool
	err = s.InTx(ctx, func(tx Tx) error {
		first, created, err = tx.CreateNote(ctx, Note{TaskID: task.ID, Source: NoteLinear, ExternalID: "c-2", Author: "Alice", Body: "hi"})
		if err != nil {
			return err
		}
		again, createdAgain, err = tx.CreateNote(ctx, Note{TaskID: task.ID, Source: NoteLinear, ExternalID: "c-2", Body: "hi again"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !created || createdAgain || again.ID != first.ID || again.Body != "hi" || first.State != NoteNew {
		t.Errorf("notes = %+v (%t), %+v (%t)", first, created, again, createdAgain)
	}
	err = s.InTx(ctx, func(tx Tx) error {
		_, err := tx.UpdateNote(ctx, first.ID, func(n *Note) error {
			n.State = NoteSent
			return nil
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if notes, err := s.ListNotes(ctx, NoteFilter{TaskID: task.ID, State: NoteSent}); err != nil || len(notes) != 1 || notes[0].Author != "Alice" {
		t.Errorf("sent notes = %+v, %v", notes, err)
	}

	for i, kind := range []MessageKind{"nudge", "nudge", MessageKickoff} {
		s.now = func() time.Time { return fixed.Add(time.Duration(i) * time.Hour) }
		err := s.InTx(ctx, func(tx Tx) error {
			_, err := tx.CreateMessage(ctx, Message{TaskID: task.ID, Role: SessionRoleMain, Kind: kind, Body: "x"})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	recent, err := s.ListMessages(ctx, MessageFilter{TaskID: task.ID, Kind: "nudge", Since: fixed.Add(30 * time.Minute)})
	if err != nil || len(recent) != 1 {
		t.Errorf("nudges since 10:30 = %+v, %v", recent, err)
	}

	types := map[EventType]int{}
	events, err := s.EventsAfter(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		types[e.Type]++
	}
	if types[EventCommentPosted] != 1 || types[EventNoteCreated] != 1 || types[EventNoteUpdated] != 1 {
		t.Errorf("events = %v", types)
	}
}
