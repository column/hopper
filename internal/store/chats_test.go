package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestClaimSpareTakesOnlyAReadySpare(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	defer closeTestStore(t, s)

	spare, c, err := s.CreateChat(ctx, Task{Title: "New chat", Repo: "column"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if spare.Kind != TaskKindChat || spare.Stage != "" || !c.Spare || !c.ClaimedAt.IsZero() {
		t.Fatalf("spare = %+v, chat = %+v", spare, c)
	}
	if _, err := s.ClaimSpare(ctx, "column"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("claimed a spare with no worktree or session: %v", err)
	}
	if _, err := s.UpdateTask(ctx, spare.ID, func(t *Task) error { t.Worktree = "/w/" + t.ID; return nil }); err != nil {
		t.Fatal(err)
	}
	sess, err := s.CreateSession(ctx, Session{TaskID: spare.ID, Role: SessionRoleMain, Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimSpare(ctx, "column"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("claimed a spare whose session never launched: %v", err)
	}
	if _, err := s.UpdateSession(ctx, sess.ID, EventSessionLaunched, func(sess *Session) error {
		sess.TmuxName = sess.ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimSpare(ctx, "trellis"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("claimed a spare of another repo: %v", err)
	}

	claimed, err := s.ClaimSpare(ctx, "column")
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ID != spare.ID {
		t.Errorf("claimed %s, want %s", claimed.ID, spare.ID)
	}
	if got, _ := s.GetChat(ctx, spare.ID); got.Spare || got.ClaimedAt.IsZero() {
		t.Errorf("chat after the claim = %+v", got)
	}
	if _, err := s.ClaimSpare(ctx, "column"); !errors.Is(err, ErrNotFound) {
		t.Errorf("claimed the same spare twice: %v", err)
	}
	if _, err := s.CloseChat(ctx, spare.ID, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("dropped a claimed chat as a spare: %v", err)
	}
	if spares, err := s.ListChats(ctx, ChatFilter{Spare: true}); err != nil || len(spares) != 0 {
		t.Errorf("spares = %+v, %v", spares, err)
	}
	if chats, err := s.ListChats(ctx, ChatFilter{}); err != nil || len(chats) != 1 {
		t.Errorf("chats = %+v, %v", chats, err)
	}
}

func TestCloseChatKeepsTheRowUntilDeleted(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	defer closeTestStore(t, s)

	spare, _, err := s.CreateChat(ctx, Task{Title: "New chat", Repo: "column"}, true)
	if err != nil {
		t.Fatal(err)
	}
	closed, err := s.CloseChat(ctx, spare.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if closed.ClosedAt.IsZero() {
		t.Errorf("closed = %+v, want closed", closed)
	}
	if _, err := s.CloseChat(ctx, spare.ID, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("closed a closed spare again: %v", err)
	}
	if chats, err := s.ListChats(ctx, ChatFilter{}); err != nil || len(chats) != 0 {
		t.Errorf("open chats = %+v, %v", chats, err)
	}
	if chats, err := s.ListChats(ctx, ChatFilter{Closed: true}); err != nil || len(chats) != 1 || chats[0].TaskID != spare.ID {
		t.Errorf("closed chats = %+v, %v", chats, err)
	}
	if _, err := s.ClaimSpare(ctx, "column"); !errors.Is(err, ErrNotFound) {
		t.Errorf("claimed a closed spare: %v", err)
	}

	if err := s.DeleteChat(ctx, spare.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetChat(ctx, spare.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("the chat row is still there: %v", err)
	}
	if chats, err := s.ListChats(ctx, ChatFilter{Closed: true}); err != nil || len(chats) != 0 {
		t.Errorf("closed chats after the delete = %+v, %v", chats, err)
	}
}

func TestTxUpdatesATaskAndDeletesItsChat(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	defer closeTestStore(t, s)

	chat, _, err := s.CreateChat(ctx, Task{Title: "New chat", Repo: "column"}, false)
	if err != nil {
		t.Fatal(err)
	}
	refused := errors.New("no")
	err = s.InTx(ctx, func(tx Tx) error {
		if _, err := tx.UpdateTask(ctx, chat.ID, func(t *Task) error { t.Kind, t.Stage = TaskKindTask, StageCoding; return nil }); err != nil {
			return err
		}
		if err := tx.DeleteChat(ctx, chat.ID); err != nil {
			return err
		}
		return refused
	})
	if !errors.Is(err, refused) {
		t.Fatal(err)
	}
	if got, _ := s.GetTask(ctx, chat.ID); got.Kind != TaskKindChat {
		t.Errorf("a rolled back promotion changed the task: %+v", got)
	}
	if _, err := s.GetChat(ctx, chat.ID); err != nil {
		t.Errorf("a rolled back promotion deleted the chat: %v", err)
	}

	err = s.InTx(ctx, func(tx Tx) error {
		if _, err := tx.UpdateTask(ctx, chat.ID, func(t *Task) error { t.Kind, t.Stage = TaskKindTask, StageCoding; return nil }); err != nil {
			return err
		}
		return tx.DeleteChat(ctx, chat.ID)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTask(ctx, chat.ID); got.Kind != TaskKindTask || got.Stage != StageCoding {
		t.Errorf("task = %+v", got)
	}
	if _, err := s.GetChat(ctx, chat.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("chat still there: %v", err)
	}
}
