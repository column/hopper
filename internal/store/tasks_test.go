package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestUpdateTaskRaisingWritesBothOrNeither(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	defer closeTestStore(t, s)
	task, err := s.CreateTask(ctx, Task{Title: "t", Stage: StageCoding})
	if err != nil {
		t.Fatal(err)
	}

	updated, raised, err := s.UpdateTaskRaising(ctx, task.ID, func(t *Task) (*Request, error) {
		t.Stage, t.StartAttempts = StageQueued, 3
		return &Request{Type: RequestQuestion, Payload: json.RawMessage(`{"text":"q"}`), RaisedBy: RaisedByDaemon}, nil
	})
	if err != nil {
		t.Fatalf("update and raise: %v", err)
	}
	if updated.Stage != StageQueued || raised.ID == "" || raised.TaskID != task.ID || raised.State != RequestOpen {
		t.Errorf("updated %+v, raised %+v", updated, raised)
	}

	_, _, err = s.UpdateTaskRaising(ctx, task.ID, func(t *Task) (*Request, error) {
		t.StartAttempts = 9
		return &Request{Type: RequestQuestion, Payload: json.RawMessage(`not json`)}, nil
	})
	if err == nil {
		t.Fatal("a bad request was raised")
	}
	if got, _ := s.GetTask(ctx, task.ID); got.StartAttempts != 3 {
		t.Errorf("the task changed although the request failed: %+v", got)
	}

	refused := errors.New("no")
	if _, _, err := s.UpdateTaskRaising(ctx, task.ID, func(*Task) (*Request, error) { return nil, refused }); !errors.Is(err, refused) {
		t.Errorf("update error: %v", err)
	}
	if _, raised, err := s.UpdateTaskRaising(ctx, task.ID, func(t *Task) (*Request, error) {
		t.Title = "renamed"
		return nil, nil
	}); err != nil || raised != nil {
		t.Errorf("update without a request: %v %v", raised, err)
	}

	open, err := s.ListRequests(ctx, RequestFilter{TaskID: task.ID})
	if err != nil || len(open) != 1 {
		t.Errorf("open requests = %v, %v; want one", open, err)
	}
	events, err := s.EventsAfter(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var types []EventType
	for _, e := range events {
		types = append(types, e.Type)
	}
	want := []EventType{EventTaskCreated, EventTaskUpdated, EventRequestRaised, EventTaskUpdated}
	if !slices.Equal(types, want) {
		t.Errorf("events = %v, want %v", types, want)
	}
}

func TestStageSince(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	defer closeTestStore(t, s)
	task, err := s.CreateTask(ctx, Task{Title: "t", Stage: StageCoding})
	if err != nil {
		t.Fatal(err)
	}
	if at, err := s.StageSince(ctx, task.ID, StagePR); err != nil || !at.IsZero() {
		t.Errorf("StageSince before the stage = %v, %v; want zero", at, err)
	}
	setStage := func(stage Stage) {
		t.Helper()
		if _, err := s.UpdateTask(ctx, task.ID, func(t *Task) error { t.Stage = stage; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	lastAt := func() time.Time {
		t.Helper()
		events, err := s.EventsAfter(ctx, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		return events[len(events)-1].At
	}
	setStage(StagePR)
	first := lastAt()
	if _, err := s.UpdateTask(ctx, task.ID, func(t *Task) error { t.Title = "renamed"; return nil }); err != nil {
		t.Fatal(err)
	}
	if at, err := s.StageSince(ctx, task.ID, StagePR); err != nil || !at.Equal(first) {
		t.Errorf("StageSince = %v, %v; want the move to pr at %v, not the later rename", at, err, first)
	}
	setStage(StageLanding)
	setStage(StagePR)
	again := lastAt()
	if at, err := s.StageSince(ctx, task.ID, StagePR); err != nil || !at.Equal(again) {
		t.Errorf("StageSince after leaving and coming back = %v, %v; want %v", at, err, again)
	}
}

func TestLastInStage(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	defer closeTestStore(t, s)
	task, err := s.CreateTask(ctx, Task{Title: "t", Stage: StageQueued})
	if err != nil {
		t.Fatal(err)
	}
	if at, err := s.LastInStage(ctx, task.ID, StageChecking); err != nil || !at.IsZero() {
		t.Errorf("LastInStage of a stage it was never in = %v, %v; want zero", at, err)
	}
	update := func(f func(*Task)) time.Time {
		t.Helper()
		if _, err := s.UpdateTask(ctx, task.ID, func(t *Task) error { f(t); return nil }); err != nil {
			t.Fatal(err)
		}
		events, err := s.EventsAfter(ctx, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		return events[len(events)-1].At
	}
	update(func(t *Task) { t.Stage = StageCoding })
	update(func(t *Task) { t.Stage = StageQueued })
	last := update(func(t *Task) { t.StartError = "failed" })
	update(func(t *Task) { t.Stage = StageCoding })
	update(func(t *Task) { t.Title = "renamed" })
	if at, err := s.LastInStage(ctx, task.ID, StageQueued); err != nil || !at.Equal(last) {
		t.Errorf("LastInStage = %v, %v; want its last update while queued, at %v", at, err, last)
	}
}
