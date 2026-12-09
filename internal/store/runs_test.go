package store

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
)

func TestCreateRequestWithRunsRecordsEveryStep(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}

	argv := []string{"aws", "--profile", "staging", "--region", "us-west-2", "ec2", "create-tags", "--tags", "Value=“prod”"}
	req, err := s.CreateRequest(ctx, Request{
		TaskID: task.ID, Type: RequestRun, Payload: json.RawMessage(`{"reason":"r"}`), RaisedBy: RaisedByAgent,
	},
		Run{Step: 1, Site: "laptop", Tool: "aws", Target: json.RawMessage(`{"profile":"staging"}`), Argv: argv, State: "running"},
		Run{Step: 2, Site: "laptop", Tool: "kubectl", Target: json.RawMessage(`{"context":"eks-staging"}`), Argv: []string{"kubectl", "get", "pods"}},
	)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	runs, err := s.ListRuns(ctx, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("%d runs, want 2", len(runs))
	}
	first := runs[0]
	if first.RequestID != req.ID || first.Step != 1 || first.State != RunPending || first.ExitCode != nil || first.ID == "" {
		t.Errorf("first run = %+v", first)
	}
	if !slices.Equal(first.Argv, argv) || string(first.Target) != `{"profile":"staging"}` {
		t.Errorf("first run argv %q target %s", first.Argv, first.Target)
	}
	if runs[1].Step != 2 || runs[1].Tool != "kubectl" {
		t.Errorf("second run = %+v", runs[1])
	}

	events, err := s.EventsAfter(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var types []EventType
	for _, e := range events {
		types = append(types, e.Type)
	}
	want := []EventType{EventTaskCreated, EventRequestRaised, EventRunCreated, EventRunCreated}
	if !slices.Equal(types, want) {
		t.Errorf("events = %v, want %v", types, want)
	}
}

func TestCreateRequestWithABadRunRecordsNothing(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}

	_, err = s.CreateRequest(ctx, Request{TaskID: task.ID, Type: RequestRun, Payload: json.RawMessage(`{}`), RaisedBy: RaisedByAgent},
		Run{Step: 1, Target: json.RawMessage(`{}`), Argv: []string{"aws"}},
		Run{Step: 2, Target: json.RawMessage(`not json`), Argv: []string{"aws"}},
	)
	if err == nil {
		t.Fatal("created a run with an invalid target")
	}
	requests, err := s.ListRequests(ctx, RequestFilter{TaskID: task.ID, IncludeClosed: true})
	if err != nil || len(requests) != 0 {
		t.Errorf("requests = %+v, %v; want none", requests, err)
	}
}
