package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func openTestStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return s
}

func closeTestStore(t *testing.T, s *Store) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Errorf("close store: %v", err)
	}
}

func TestEventsAfterIsOrderedWithNoGapsAcrossRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "hopper.db")

	s := openTestStore(t, path)
	task, err := s.CreateTask(ctx, Task{Title: "first"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	for i := range 3 {
		if _, err := s.AppendEvent(ctx, Event{TaskID: task.ID, Type: "test.before", Payload: json.RawMessage(fmt.Sprintf(`{"i":%d}`, i))}); err != nil {
			t.Fatalf("append event: %v", err)
		}
	}
	closeTestStore(t, s)

	s = openTestStore(t, path)
	t.Cleanup(func() { closeTestStore(t, s) })
	if _, err := s.UpdateTask(ctx, task.ID, func(t *Task) error {
		t.Stage = StageCoding
		return nil
	}); err != nil {
		t.Fatalf("update task: %v", err)
	}
	for range 2 {
		if _, err := s.AppendEvent(ctx, Event{Type: "test.after"}); err != nil {
			t.Fatalf("append event: %v", err)
		}
	}

	all, err := s.EventsAfter(ctx, 0, 100)
	if err != nil {
		t.Fatalf("events after 0: %v", err)
	}
	wantTypes := []EventType{EventTaskCreated, "test.before", "test.before", "test.before", EventTaskUpdated, "test.after", "test.after"}
	if len(all) != len(wantTypes) {
		t.Fatalf("got %d events, want %d", len(all), len(wantTypes))
	}
	for i, e := range all {
		if e.Seq != int64(i+1) {
			t.Errorf("event %d has seq %d, want %d", i, e.Seq, i+1)
		}
		if e.Type != wantTypes[i] {
			t.Errorf("event %d has type %q, want %q", i, e.Type, wantTypes[i])
		}
	}

	var paged []Event
	for after := int64(0); ; {
		page, err := s.EventsAfter(ctx, after, 3)
		if err != nil {
			t.Fatalf("events after %d: %v", after, err)
		}
		if len(page) == 0 {
			break
		}
		paged = append(paged, page...)
		after = page[len(page)-1].Seq
	}
	if len(paged) != len(all) {
		t.Fatalf("paging returned %d events, want %d", len(paged), len(all))
	}
	for i := range paged {
		if paged[i].Seq != all[i].Seq {
			t.Errorf("page event %d has seq %d, want %d", i, paged[i].Seq, all[i].Seq)
		}
	}
}

func TestLatestEventsReturnsTheNewestOldestFirst(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	for range 5 {
		if _, err := s.AppendEvent(ctx, Event{Type: "test.event"}); err != nil {
			t.Fatalf("append event: %v", err)
		}
	}
	seqs := func(events []Event) []int64 {
		var out []int64
		for _, e := range events {
			out = append(out, e.Seq)
		}
		return out
	}

	latest, err := s.LatestEvents(ctx, 3)
	if err != nil {
		t.Fatalf("latest events: %v", err)
	}
	if got := seqs(latest); !slices.Equal(got, []int64{3, 4, 5}) {
		t.Errorf("latest 3 = %v, want [3 4 5]", got)
	}
	all, err := s.LatestEvents(ctx, 100)
	if err != nil {
		t.Fatalf("latest events: %v", err)
	}
	if got := seqs(all); !slices.Equal(got, []int64{1, 2, 3, 4, 5}) {
		t.Errorf("latest 100 = %v, want all five", got)
	}
	after, err := s.EventsAfter(ctx, 0, 3)
	if err != nil {
		t.Fatalf("events after 0: %v", err)
	}
	if got := seqs(after); !slices.Equal(got, []int64{1, 2, 3}) {
		t.Errorf("after 0 limit 3 = %v, want [1 2 3]", got)
	}
	if _, err := s.LatestEvents(ctx, 0); err == nil {
		t.Error("latest 0: want an error")
	}
}

func TestTaskEventsKeepsOneTasksEvents(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	for _, e := range []Event{
		{TaskID: "t-a", Type: "test.a1"},
		{TaskID: "t-b", Type: "test.b1"},
		{Type: "test.none"},
		{TaskID: "t-a", Type: "test.a2"},
		{TaskID: "t-b", Type: "test.b2"},
		{TaskID: "t-a", Type: "test.a3"},
	} {
		if _, err := s.AppendEvent(ctx, e); err != nil {
			t.Fatalf("append event: %v", err)
		}
	}
	seqs := func(events []Event) []int64 {
		var out []int64
		for _, e := range events {
			out = append(out, e.Seq)
		}
		return out
	}

	tests := []struct {
		name string
		list func() ([]Event, error)
		want []int64
	}{
		{"after 0", func() ([]Event, error) { return s.TaskEventsAfter(ctx, "t-a", 0, 100) }, []int64{1, 4, 6}},
		{"first page", func() ([]Event, error) { return s.TaskEventsAfter(ctx, "t-a", 0, 2) }, []int64{1, 4}},
		{"next page", func() ([]Event, error) { return s.TaskEventsAfter(ctx, "t-a", 4, 2) }, []int64{6}},
		{"past the end", func() ([]Event, error) { return s.TaskEventsAfter(ctx, "t-a", 6, 2) }, nil},
		{"latest 2", func() ([]Event, error) { return s.LatestTaskEvents(ctx, "t-a", 2) }, []int64{4, 6}},
		{"latest all", func() ([]Event, error) { return s.LatestTaskEvents(ctx, "t-b", 100) }, []int64{2, 5}},
		{"unknown task", func() ([]Event, error) { return s.LatestTaskEvents(ctx, "t-nope", 100) }, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events, err := tt.list()
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			if got := seqs(events); !slices.Equal(got, tt.want) {
				t.Errorf("seqs = %v, want %v", got, tt.want)
			}
		})
	}
	if _, err := s.TaskEventsAfter(ctx, "", 0, 10); err == nil {
		t.Error("task events with no task id: want an error")
	}
	if _, err := s.LatestTaskEvents(ctx, "t-a", 0); err == nil {
		t.Error("latest task events limit 0: want an error")
	}
}

func TestTaskRoundTripAndEvents(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	fixed := time.Date(2026, 12, 8, 10, 30, 0, 123456789, time.UTC)
	s.now = func() time.Time { return fixed }

	created, err := s.CreateTask(ctx, Task{Title: "hello", Worktree: "/tmp/repo"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if created.Kind != TaskKindTask || created.Stage != StageQueued {
		t.Errorf("defaults: kind %q stage %q, want task and queued", created.Kind, created.Stage)
	}
	got, err := s.GetTask(ctx, created.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if *got != *created {
		t.Errorf("get task = %+v, want %+v", got, created)
	}

	events, err := s.EventsAfter(ctx, 0, 10)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	if len(events) != 1 || events[0].Type != EventTaskCreated || events[0].TaskID != created.ID {
		t.Fatalf("events = %+v, want one task.created for %s", events, created.ID)
	}
	var payload Task
	if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload != *created {
		t.Errorf("payload = %+v, want %+v", payload, created)
	}

	closed, err := s.UpdateTask(ctx, created.ID, func(t *Task) error {
		t.Stage = StageClosed
		t.ClosedAt = fixed
		return nil
	})
	if err != nil {
		t.Fatalf("close task: %v", err)
	}
	open, err := s.ListTasks(ctx, TaskFilter{})
	if err != nil {
		t.Fatalf("list open tasks: %v", err)
	}
	if len(open) != 0 {
		t.Errorf("open tasks = %+v, want none", open)
	}
	all, err := s.ListTasks(ctx, TaskFilter{IncludeClosed: true})
	if err != nil {
		t.Fatalf("list all tasks: %v", err)
	}
	if len(all) != 1 || all[0] != *closed {
		t.Errorf("all tasks = %+v, want [%+v]", all, closed)
	}
}

func TestUpdateTaskErrors(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })

	if _, err := s.UpdateTask(ctx, "t-missing", func(*Task) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Errorf("update missing task: got %v, want ErrNotFound", err)
	}
	if _, err := s.GetTask(ctx, "t-missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("get missing task: got %v, want ErrNotFound", err)
	}

	task, err := s.CreateTask(ctx, Task{Title: "keep"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	refused := errors.New("refused")
	_, err = s.UpdateTask(ctx, task.ID, func(t *Task) error {
		t.Title = "changed"
		return refused
	})
	if !errors.Is(err, refused) {
		t.Fatalf("update: got %v, want the callback's error", err)
	}
	got, err := s.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if got.Title != "keep" {
		t.Errorf("title = %q after a failed update, want unchanged", got.Title)
	}
	events, err := s.EventsAfter(ctx, 0, 10)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	if len(events) != 1 {
		t.Errorf("got %d events, want only task.created", len(events))
	}
}

func TestOpenRefusesASecondOpenOfTheSameDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hopper.db")
	s := openTestStore(t, path)

	if _, err := Open(context.Background(), path); !errors.Is(err, ErrLocked) {
		t.Fatalf("second open: got %v, want ErrLocked", err)
	}
	closeTestStore(t, s)
	closeTestStore(t, openTestStore(t, path))
}

func TestHomesWithURICharactersStayIsolated(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	homes := []string{"home#one", "home#two", "what?yes", "100%25", "with space"}

	stores := make([]*Store, len(homes))
	for i, home := range homes {
		dir := filepath.Join(root, home)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("make %s: %v", dir, err)
		}
		stores[i] = openTestStore(t, filepath.Join(dir, "hopper.db"))
		t.Cleanup(func() { closeTestStore(t, stores[i]) })
		if _, err := os.Stat(filepath.Join(dir, "hopper.db")); err != nil {
			t.Errorf("database not created inside %q: %v", home, err)
		}
	}

	if _, err := stores[0].CreateTask(ctx, Task{Title: "only in home#one"}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	for i, st := range stores {
		tasks, err := st.ListTasks(ctx, TaskFilter{})
		if err != nil {
			t.Fatalf("list tasks in %q: %v", homes[i], err)
		}
		want := 0
		if i == 0 {
			want = 1
		}
		if len(tasks) != want {
			t.Errorf("%q has %d tasks, want %d", homes[i], len(tasks), want)
		}
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != len(homes) {
		t.Errorf("root holds %d entries (%v), want only the %d homes", len(entries), err, len(homes))
	}
}

func TestWatchEventsWakesAfterACommitUntilStopped(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })

	wake, stop := s.WatchEvents()
	for range 3 {
		if _, err := s.AppendEvent(ctx, Event{Type: "test.event"}); err != nil {
			t.Fatalf("append event: %v", err)
		}
	}
	select {
	case <-wake:
	default:
		t.Fatal("no wake after a commit")
	}
	select {
	case <-wake:
		t.Fatal("three commits woke the watcher more than once; wakes should coalesce")
	default:
	}
	if seq, err := s.LastEventSeq(ctx); err != nil || seq != 3 {
		t.Errorf("last event seq = %d, %v; want 3", seq, err)
	}

	stop()
	if _, err := s.AppendEvent(ctx, Event{Type: "test.event"}); err != nil {
		t.Fatalf("append event: %v", err)
	}
	select {
	case <-wake:
		t.Fatal("woke after stop")
	default:
	}
}
