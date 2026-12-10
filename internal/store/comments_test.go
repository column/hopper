package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommentsThreadsEditsAndDeletes(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	var doc *Doc
	err = s.InTx(ctx, func(tx Tx) error {
		doc, err = tx.CreateDoc(ctx, Doc{TaskID: task.ID, Kind: DocDiff, Path: "/docs/a.diff", Round: 1})
		return err
	})
	if err != nil {
		t.Fatalf("create doc: %v", err)
	}

	var root, reply *Comment
	err = s.InTx(ctx, func(tx Tx) error {
		root, err = tx.CreateComment(ctx, Comment{
			TaskID: task.ID, DocID: doc.ID, Anchor: Anchor{File: "a.go", Side: "new", From: 3, To: 4},
			Quote: "x := 1", Body: "why?", Author: AuthorBen, State: CommentDraft, Round: 1,
		})
		if err != nil {
			return err
		}
		reply, err = tx.CreateComment(ctx, Comment{
			TaskID: task.ID, DocID: doc.ID, ThreadID: root.ID, Body: "because", Author: AuthorCoder, State: CommentSent, Round: 1,
		})
		return err
	})
	if err != nil {
		t.Fatalf("create comments: %v", err)
	}
	if !root.Root() || root.ThreadID != root.ID || reply.Root() || reply.ThreadID != root.ID {
		t.Errorf("root %+v, reply %+v", root, reply)
	}
	got, err := s.GetComment(ctx, root.ID)
	if err != nil || got.Anchor != root.Anchor || got.Quote != "x := 1" || got.State != CommentDraft {
		t.Errorf("get root = %+v, %v", got, err)
	}

	err = s.InTx(ctx, func(tx Tx) error {
		_, err := tx.UpdateComment(ctx, root.ID, func(c *Comment) error {
			c.Body, c.State = "why this?", CommentSent
			return nil
		})
		return err
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	thread, err := s.ListComments(ctx, CommentFilter{ThreadID: root.ID})
	if err != nil || len(thread) != 2 || thread[0].Body != "why this?" || thread[1].ID != reply.ID {
		t.Errorf("thread = %+v, %v", thread, err)
	}
	if drafts, err := s.ListComments(ctx, CommentFilter{TaskID: task.ID, State: CommentDraft}); err != nil || len(drafts) != 0 {
		t.Errorf("drafts after the send = %+v, %v", drafts, err)
	}

	err = s.InTx(ctx, func(tx Tx) error {
		_, err := tx.DeleteComment(ctx, reply.ID)
		return err
	})
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := s.GetComment(ctx, reply.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("get deleted = %v, want ErrNotFound", err)
	}
	events, err := s.EventsAfter(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var types []EventType
	for _, e := range events {
		if strings.HasPrefix(string(e.Type), "comment.") {
			types = append(types, e.Type)
		}
	}
	want := []EventType{EventCommentCreated, EventCommentCreated, EventCommentUpdated, EventCommentDeleted}
	if len(types) != len(want) {
		t.Fatalf("events = %v, want %v", types, want)
	}
	for i := range want {
		if types[i] != want[i] {
			t.Errorf("events = %v, want %v", types, want)
			break
		}
	}

	for name, c := range map[string]Comment{
		"no task":      {DocID: doc.ID, Body: "b", Author: AuthorBen, State: CommentDraft},
		"no doc":       {TaskID: task.ID, Body: "b", Author: AuthorBen, State: CommentDraft},
		"empty body":   {TaskID: task.ID, DocID: doc.ID, Body: " ", Author: AuthorBen, State: CommentDraft},
		"bad author":   {TaskID: task.ID, DocID: doc.ID, Body: "b", Author: "bot", State: CommentDraft},
		"resolved new": {TaskID: task.ID, DocID: doc.ID, Body: "b", Author: AuthorBen, State: CommentResolved},
		"unknown doc":  {TaskID: task.ID, DocID: "d-missing", Body: "b", Author: AuthorBen, State: CommentDraft},
	} {
		err := s.InTx(ctx, func(tx Tx) error {
			_, err := tx.CreateComment(ctx, c)
			return err
		})
		if err == nil {
			t.Errorf("%s: created", name)
		}
	}
}
