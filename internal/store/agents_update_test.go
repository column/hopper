package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

func TestUpdateAgentRaisingWritesTheRowAndTheRequestTogether(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateAgent(ctx, task.ID, SessionRoleMain, func(*Agent) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Errorf("no row: %v, want ErrNotFound", err)
	}
	if _, err := s.SetAgentsIfAbsent(ctx, []Agent{{TaskID: task.ID, Role: SessionRoleMain, Harness: "claude"}}); err != nil {
		t.Fatal(err)
	}

	a, r, err := s.UpdateAgentRaising(ctx, task.ID, SessionRoleMain, func(a *Agent) (*Request, error) {
		a.FailCount = 3
		return &Request{Type: RequestError, Payload: json.RawMessage(`{"what":"w"}`), RaisedBy: RaisedByDaemon}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if a.FailCount != 3 || r == nil || r.TaskID != task.ID || r.State != RequestOpen {
		t.Errorf("updated %+v, raised %+v", a, r)
	}

	boom := errors.New("boom")
	_, _, err = s.UpdateAgentRaising(ctx, task.ID, SessionRoleMain, func(a *Agent) (*Request, error) {
		a.FailCount = 9
		return nil, boom
	})
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want boom", err)
	}
	if _, err := s.UpdateAgent(ctx, task.ID, SessionRoleMain, func(a *Agent) error {
		a.Harness = ""
		return nil
	}); err == nil {
		t.Error("an empty harness was written")
	}
	got, err := s.GetAgent(ctx, task.ID, SessionRoleMain)
	if err != nil || got.FailCount != 3 || got.Harness != "claude" {
		t.Errorf("row = %+v, %v; want the first update only", got, err)
	}
	open, err := s.ListRequests(ctx, RequestFilter{TaskID: task.ID})
	if err != nil || len(open) != 1 {
		t.Errorf("open requests = %+v, %v; want one", open, err)
	}
}

func TestInAgentReviewReadsTheLoopPhase(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"", "ben", "agent"} {
		if phase != "" {
			if _, err := s.db.ExecContext(ctx, `
INSERT INTO loop (task_id, phase, waiting_on, updated_at) VALUES (?, ?, 'reviewer', '')
ON CONFLICT (task_id) DO UPDATE SET phase = excluded.phase`, task.ID, phase); err != nil {
				t.Fatal(err)
			}
		}
		got, err := s.InAgentReview(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if want := phase == "agent"; got != want {
			t.Errorf("phase %q: in agent review = %t, want %t", phase, got, want)
		}
	}
}
