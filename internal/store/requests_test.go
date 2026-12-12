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

func TestRequestLifecycleAppendsEvents(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}

	first, err := s.CreateRequest(ctx, Request{
		TaskID: task.ID, SessionID: "s-1", Type: RequestQuestion,
		Payload: json.RawMessage(`{"text":"q?"}`), RaisedBy: RaisedByAgent,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if first.State != RequestOpen || first.CreatedAt.IsZero() || first.ID == "" {
		t.Errorf("created = %+v", first)
	}
	second, err := s.CreateRequest(ctx, Request{
		TaskID: task.ID, Type: RequestReview, Payload: json.RawMessage(`{"summary":"s"}`), RaisedBy: RaisedByDaemon,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	answeredAt := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	_, err = s.UpdateRequest(ctx, first.ID, EventRequestAnswered, func(r *Request) error {
		r.State = RequestAnswered
		r.Answer = json.RawMessage(`{"option":1}`)
		r.AnsweredAt = answeredAt
		return nil
	})
	if err != nil {
		t.Fatalf("answer: %v", err)
	}
	got, err := s.GetRequest(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != RequestAnswered || string(got.Answer) != `{"option":1}` || !got.AnsweredAt.Equal(answeredAt) || string(got.Payload) != `{"text":"q?"}` {
		t.Errorf("after answer: %+v", got)
	}

	open, err := s.ListRequests(ctx, RequestFilter{TaskID: task.ID})
	if err != nil || len(open) != 1 || open[0].ID != second.ID {
		t.Errorf("open = %+v, %v; want only %s", open, err, second.ID)
	}
	all, err := s.ListRequests(ctx, RequestFilter{IncludeClosed: true})
	if err != nil || len(all) != 2 {
		t.Errorf("all = %d, %v; want 2", len(all), err)
	}

	events, err := s.EventsAfter(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var types []EventType
	for _, e := range events {
		types = append(types, e.Type)
	}
	want := []EventType{EventTaskCreated, EventRequestRaised, EventRequestRaised, EventRequestAnswered}
	if !slices.Equal(types, want) {
		t.Errorf("events = %v, want %v", types, want)
	}
}

func TestRequestErrors(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })

	_, err := s.CreateRequest(ctx, Request{TaskID: "t-missing", Type: RequestQuestion, Payload: json.RawMessage(`{}`)})
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("create for a missing task: got %v, want ErrNotFound", err)
	}
	if _, err := s.GetRequest(ctx, "r-missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("get missing: got %v, want ErrNotFound", err)
	}
	if _, err := s.UpdateRequest(ctx, "r-missing", EventRequestAnswered, func(*Request) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Errorf("update missing: got %v, want ErrNotFound", err)
	}
}

func TestListAnsweredBy(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	var tasks []string
	for range 3 {
		task, err := s.CreateTask(ctx, Task{Title: "t"})
		if err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, task.ID)
	}
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	answer := func(taskID, answer string, at time.Time) string {
		t.Helper()
		r, err := s.CreateRequest(ctx, Request{TaskID: taskID, Type: RequestQuestion, Payload: json.RawMessage(`{"text":"q?"}`), RaisedBy: RaisedByAgent})
		if err != nil {
			t.Fatal(err)
		}
		if answer == "" {
			return r.ID
		}
		if _, err := s.UpdateRequest(ctx, r.ID, EventRequestAnswered, func(r *Request) error {
			r.State, r.Answer, r.AnsweredAt = RequestAnswered, json.RawMessage(answer), at
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	old := answer(tasks[0], `{"option":1,"by":"auto"}`, base)
	newer := answer(tasks[1], `{"option":2,"by":"auto"}`, base.Add(2*time.Hour))
	newest := answer(tasks[0], `{"text":"go","by":"auto"}`, base.Add(3*time.Hour))
	answer(tasks[0], `{"option":1}`, base.Add(time.Hour))               // Ben's
	answer(tasks[0], `{"option":1,"by":"sess_x"}`, base.Add(time.Hour)) // another agent's
	answer(tasks[2], `{"option":1,"by":"auto"}`, base.Add(time.Hour))   // not asked for
	answer(tasks[0], "", time.Time{})                                   // open

	ids := func(rs []Request) []string {
		var out []string
		for _, r := range rs {
			out = append(out, r.ID)
		}
		return out
	}
	got, err := s.ListAnsweredBy(ctx, AnsweredFilter{TaskIDs: tasks[:2], By: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{newest, newer, old}; !slices.Equal(ids(got), want) {
		t.Errorf("answered by auto = %v, want newest first %v", ids(got), want)
	}
	got, err = s.ListAnsweredBy(ctx, AnsweredFilter{TaskIDs: tasks[:2], By: "auto", Since: base.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{newest, newer}; !slices.Equal(ids(got), want) {
		t.Errorf("since an hour in = %v, want %v", ids(got), want)
	}
	got, err = s.ListAnsweredBy(ctx, AnsweredFilter{By: "auto"})
	if err != nil || len(got) != 0 {
		t.Errorf("no tasks = %v, %v; want none", got, err)
	}
}
