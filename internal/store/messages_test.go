package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/column/hopper/internal/ids"
)

func TestMessageQueuedThenDeliveredAppendsNamedEvents(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	fixed := time.Date(2026, 12, 8, 10, 30, 0, 0, time.UTC)
	s.now = func() time.Time { return fixed }

	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	var queued *Message
	err = s.InTx(ctx, func(tx Tx) error {
		queued, err = tx.CreateMessage(ctx, Message{TaskID: task.ID, Role: SessionRoleMain, Kind: MessageKickoff, Body: "use the code skill"})
		return err
	})
	if err != nil {
		t.Fatalf("queue: %v", err)
	}
	if ids.Kind(queued.ID) != ids.Message || queued.State != MessagePending || !queued.CreatedAt.Equal(fixed) {
		t.Errorf("queued = %+v, want a pending mesg_ message at %v", queued, fixed)
	}

	if _, err := s.UpdateMessage(ctx, queued.ID, EventMessageSendFailed, func(m *Message) error {
		m.Attempts++
		m.LastError = "not confirmed"
		return nil
	}); err != nil {
		t.Fatalf("record failed send: %v", err)
	}
	if _, err := s.UpdateMessage(ctx, queued.ID, EventMessageDelivered, func(m *Message) error {
		m.Attempts++
		m.State = MessageDelivered
		m.DeliveredAt = fixed
		return nil
	}); err != nil {
		t.Fatalf("record delivery: %v", err)
	}
	got, err := s.GetMessage(ctx, queued.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.State != MessageDelivered || got.Attempts != 2 || got.LastError != "not confirmed" || !got.DeliveredAt.Equal(fixed) {
		t.Errorf("got %+v", got)
	}

	events, err := s.EventsAfter(ctx, 0, 10)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	var types []EventType
	for _, e := range events {
		types = append(types, e.Type)
	}
	want := []EventType{EventTaskCreated, EventMessageQueued, EventMessageSendFailed, EventMessageDelivered}
	if len(types) != len(want) {
		t.Fatalf("events = %v, want %v", types, want)
	}
	for i := range want {
		if types[i] != want[i] || events[i].TaskID != task.ID {
			t.Errorf("event %d = %s for %q, want %s for %s", i, types[i], events[i].TaskID, want[i], task.ID)
		}
	}
}

func TestListMessagesIsOldestFirstAndFiltered(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	queue := func(role SessionRole, body string) *Message {
		t.Helper()
		var m *Message
		if err := s.InTx(ctx, func(tx Tx) error {
			m, err = tx.CreateMessage(ctx, Message{TaskID: task.ID, Role: role, Kind: MessageKickoff, Body: body})
			return err
		}); err != nil {
			t.Fatalf("queue %s: %v", body, err)
		}
		return m
	}
	queue(SessionRoleMain, "first")
	queue(SessionRoleReview, "for the reviewer")
	second := queue(SessionRoleMain, "second")
	if _, err := s.UpdateMessage(ctx, second.ID, EventMessageDelivered, func(m *Message) error {
		m.State = MessageDelivered
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	queue(SessionRoleMain, "third")

	pending, err := s.ListMessages(ctx, MessageFilter{TaskID: task.ID, Role: SessionRoleMain, State: MessagePending})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(pending) != 2 || pending[0].Body != "first" || pending[1].Body != "third" {
		t.Errorf("pending for main = %+v, want first then third", pending)
	}
	all, err := s.ListMessages(ctx, MessageFilter{})
	if err != nil || len(all) != 4 {
		t.Errorf("all = %d, %v; want 4", len(all), err)
	}
}

func TestQueueingAMessageRollsBackWithItsCause(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	cause := errors.New("the write that caused it failed")
	err = s.InTx(ctx, func(tx Tx) error {
		if _, err := tx.CreateMessage(ctx, Message{TaskID: task.ID, Role: SessionRoleMain, Kind: MessageKickoff, Body: "hi"}); err != nil {
			return err
		}
		return cause
	})
	if !errors.Is(err, cause) {
		t.Fatalf("got %v, want the cause", err)
	}
	if all, err := s.ListMessages(ctx, MessageFilter{}); err != nil || len(all) != 0 {
		t.Errorf("messages after rollback = %+v, %v; want none", all, err)
	}

	for name, m := range map[string]Message{
		"unknown task": {TaskID: "t-missing", Role: SessionRoleMain, Kind: MessageKickoff, Body: "hi"},
		"no role":      {TaskID: task.ID, Kind: MessageKickoff, Body: "hi"},
		"no kind":      {TaskID: task.ID, Role: SessionRoleMain, Body: "hi"},
		"empty body":   {TaskID: task.ID, Role: SessionRoleMain, Kind: MessageKickoff},
	} {
		err := s.InTx(ctx, func(tx Tx) error {
			_, err := tx.CreateMessage(ctx, m)
			return err
		})
		if err == nil {
			t.Errorf("%s: got nil error", name)
		}
	}
	if _, err := s.GetMessage(ctx, "m-missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("get missing: got %v, want ErrNotFound", err)
	}
}
