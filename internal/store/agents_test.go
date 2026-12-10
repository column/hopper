package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestSetAgentsIfAbsentWritesOnceAndKeepsWhatExists(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	fixed := time.Date(2026, 12, 9, 10, 30, 0, 0, time.UTC)
	s.now = func() time.Time { return fixed }
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.GetAgent(ctx, task.ID, SessionRoleMain); !errors.Is(err, ErrNotFound) {
		t.Errorf("before any row: got %v, want ErrNotFound", err)
	}
	first, err := s.SetAgentsIfAbsent(ctx, []Agent{
		{TaskID: task.ID, Role: SessionRoleReview, Harness: "claude"},
		{TaskID: task.ID, Role: SessionRoleMain, Harness: "codex", Model: "gpt-5", FailCount: 7},
	})
	if err != nil {
		t.Fatalf("set: %v", err)
	}
	if first[0].Role != SessionRoleReview || first[1].Harness != "codex" || first[1].FailCount != 0 || !first[1].UpdatedAt.Equal(fixed) {
		t.Errorf("set returned %+v", first)
	}

	s.now = func() time.Time { return fixed.Add(time.Hour) }
	again, err := s.SetAgentsIfAbsent(ctx, []Agent{
		{TaskID: task.ID, Role: SessionRoleMain, Harness: "claude", Model: "opus"},
		{TaskID: task.ID, Role: SessionRoleReview, Harness: "codex"},
	})
	if err != nil {
		t.Fatalf("set again: %v", err)
	}
	if again[0].Harness != "codex" || again[0].Model != "gpt-5" || again[1].Harness != "claude" || !again[0].UpdatedAt.Equal(fixed) {
		t.Errorf("rows that existed changed: %+v", again)
	}

	listed, err := s.ListAgents(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 || listed[0].Role != SessionRoleMain || listed[1].Role != SessionRoleReview {
		t.Errorf("list = %+v, want the coder first", listed)
	}
	coder, err := s.GetAgent(ctx, task.ID, SessionRoleMain)
	if err != nil || coder.Harness != "codex" || coder.Model != "gpt-5" {
		t.Errorf("get = %+v, %v", coder, err)
	}

	events, err := s.EventsAfter(ctx, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	var set int
	for _, e := range events {
		if e.Type == EventAgentSet {
			set++
			if e.TaskID != task.ID {
				t.Errorf("agent event on task %q", e.TaskID)
			}
		}
	}
	if set != 2 {
		t.Errorf("%d agent.set events, want 2 (none for rows that existed)", set)
	}
}

func TestSetAgentsIfAbsentRefuses(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]Agent{
		"no task":      {Role: SessionRoleMain, Harness: "claude"},
		"bad role":     {TaskID: task.ID, Role: "chat", Harness: "claude"},
		"no harness":   {TaskID: task.ID, Role: SessionRoleMain},
		"unknown task": {TaskID: "t-missing", Role: SessionRoleMain, Harness: "claude"},
	} {
		if _, err := s.SetAgentsIfAbsent(ctx, []Agent{{TaskID: task.ID, Role: SessionRoleReview, Harness: "codex"}, a}); err == nil {
			t.Errorf("%s: got nil error", name)
		}
	}
	if listed, err := s.ListAgents(ctx, task.ID); err != nil || len(listed) != 0 {
		t.Errorf("a refused write left rows: %+v, %v", listed, err)
	}
}
