package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func eventTypes(t *testing.T, s *Store) []EventType {
	t.Helper()
	events, err := s.EventsAfter(context.Background(), 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var types []EventType
	for _, e := range events {
		types = append(types, e.Type)
	}
	return types
}

func TestTrackUntrackAndTrackAgain(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	defer closeTestStore(t, s)

	p, err := s.TrackParent(ctx, Parent{LinearID: "uuid-1", Ticket: "ENG-1", Title: "Phase 1", Kind: ParentIssue})
	if err != nil {
		t.Fatal(err)
	}
	if p.ID == "" || !p.Tracked() || p.TrackedAt.IsZero() {
		t.Fatalf("tracked: %+v", p)
	}
	again, err := s.TrackParent(ctx, Parent{LinearID: "uuid-1", Ticket: "ENG-1", Title: "Renamed", Kind: ParentIssue})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != p.ID || again.Title != "Phase 1" {
		t.Errorf("tracking a tracked parent again changed it: %+v", again)
	}
	proj, err := s.TrackParent(ctx, Parent{LinearID: "proj-1", Title: "Infra", Kind: ParentProject})
	if err != nil {
		t.Fatal(err)
	}

	untracked, err := s.UpdateParent(ctx, p.ID, EventParentUntracked, func(p *Parent) error {
		p.UntrackedAt = time.Now()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if untracked.Tracked() {
		t.Fatalf("untracked: %+v", untracked)
	}
	tracked, err := s.ListParents(ctx, ParentFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(tracked) != 1 || tracked[0].ID != proj.ID {
		t.Errorf("tracked parents = %+v", tracked)
	}
	all, err := s.ListParents(ctx, ParentFilter{IncludeUntracked: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].ID != p.ID {
		t.Errorf("all parents = %+v", all)
	}

	back, err := s.TrackParent(ctx, Parent{LinearID: "uuid-1", Ticket: "ENG-1", Title: "Renamed", Kind: ParentIssue})
	if err != nil {
		t.Fatal(err)
	}
	if back.ID != p.ID || !back.Tracked() || back.Title != "Renamed" {
		t.Errorf("tracked again: %+v", back)
	}
	got, err := s.GetParent(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if *got != *back {
		t.Errorf("GetParent = %+v, want %+v", got, back)
	}
	want := []EventType{EventParentTracked, EventParentTracked, EventParentUntracked, EventParentTracked}
	if got := eventTypes(t, s); !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
}

func TestTrackParentRefuses(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	defer closeTestStore(t, s)
	if _, err := s.TrackParent(ctx, Parent{LinearID: "x", Kind: "team"}); err == nil {
		t.Error("an unknown kind was tracked")
	}
	if _, err := s.TrackParent(ctx, Parent{Kind: ParentIssue}); err == nil {
		t.Error("a parent with no Linear ID was tracked")
	}
	if _, err := s.GetParent(ctx, "p-none"); err == nil {
		t.Error("GetParent of a missing parent: no error")
	}
}

func TestATaskStartsWithItsWaits(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	defer closeTestStore(t, s)
	task, err := s.CreateTask(ctx, Task{Title: "blocked", Ticket: "ENG-2"},
		Wait{Kind: WaitBlockedBy, Key: "ENG-9", Reason: "Blocked by ENG-9"},
		Wait{Kind: WaitBlockedBy, Key: "ENG-8", Reason: "Blocked by ENG-8"},
	)
	if err != nil {
		t.Fatal(err)
	}
	waits, err := s.ListWaits(ctx, WaitFilter{TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(waits) != 2 || waits[0].Key != "ENG-9" || waits[0].TaskID != task.ID {
		t.Errorf("waits = %+v", waits)
	}
	if got := eventTypes(t, s); !slices.Equal(got, []EventType{EventTaskCreated, EventWaitCreated, EventWaitCreated}) {
		t.Errorf("events = %v", got)
	}

	if _, err := s.CreateTask(ctx, Task{Title: "dup", Ticket: "ENG-3"},
		Wait{Kind: WaitBlockedBy, Key: "ENG-9", Reason: "a"}, Wait{Kind: WaitBlockedBy, Key: "ENG-9", Reason: "b"}); err == nil {
		t.Fatal("a task with two waits on one key was created")
	}
	tasks, err := s.ListTasks(ctx, TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Errorf("a task whose waits failed was left behind: %+v", tasks)
	}
}

func TestUpdateWaits(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	defer closeTestStore(t, s)
	task, err := s.CreateTask(ctx, Task{Title: "blocked"}, Wait{Kind: WaitBlockedBy, Key: "ENG-9", Reason: "Blocked by ENG-9"})
	if err != nil {
		t.Fatal(err)
	}
	keys := func() []string {
		waits, err := s.ListWaits(ctx, WaitFilter{TaskID: task.ID})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, w := range waits {
			out = append(out, string(w.Kind)+":"+w.Key)
		}
		return out
	}
	update := func(want map[WaitKind][]Wait) bool {
		t.Helper()
		changed, err := s.UpdateWaits(ctx, task.ID, want)
		if err != nil {
			t.Fatal(err)
		}
		return changed
	}

	if update(map[WaitKind][]Wait{WaitBlockedBy: {{Key: "ENG-9", Reason: "Blocked by ENG-9"}}}) {
		t.Error("the same waits changed something")
	}
	if !update(map[WaitKind][]Wait{WaitBlockedBy: {{Key: "ENG-9", Reason: "x"}, {Key: "ENG-7", Reason: "Blocked by ENG-7"}}}) {
		t.Error("a new blocker changed nothing")
	}
	if got := keys(); !slices.Equal(got, []string{"blocked-by:ENG-9", "blocked-by:ENG-7"}) {
		t.Errorf("waits = %v", got)
	}
	if !update(map[WaitKind][]Wait{WaitBlockedBy: nil, WaitTicket: {{Key: "Backlog", Reason: "Not in Todo (Backlog)"}}}) {
		t.Error("swapping kinds changed nothing")
	}
	if got := keys(); !slices.Equal(got, []string{"ticket:Backlog"}) {
		t.Errorf("waits = %v", got)
	}
	if update(map[WaitKind][]Wait{WaitBlockedBy: nil}) {
		t.Error("a kind with no waits changed something")
	}
	if got := keys(); !slices.Equal(got, []string{"ticket:Backlog"}) {
		t.Errorf("a kind not named was touched: waits = %v", got)
	}
	want := []EventType{
		EventTaskCreated, EventWaitCreated, EventWaitCreated,
		EventWaitEnded, EventWaitEnded, EventWaitCreated,
	}
	if got := eventTypes(t, s); !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
	if _, err := s.UpdateWaits(ctx, "t-none", map[WaitKind][]Wait{WaitBlockedBy: nil}); err == nil {
		t.Error("waits of a missing task: no error")
	}
}

func TestUpdateWaitsChangesEveryKindOrNone(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	defer closeTestStore(t, s)
	task, err := s.CreateTask(ctx, Task{Title: "blocked"}, Wait{Kind: WaitBlockedBy, Key: "ENG-9", Reason: "Blocked by ENG-9"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `
CREATE TRIGGER refuse_ticket_waits BEFORE INSERT ON wait WHEN NEW.kind = 'ticket'
BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	_, err = s.UpdateWaits(ctx, task.ID, map[WaitKind][]Wait{
		WaitBlockedBy: nil,
		WaitTicket:    {{Key: "Backlog", Reason: "Not in Todo (Backlog)"}},
	})
	if err == nil {
		t.Fatal("the refused insert did not fail")
	}
	waits, err := s.ListWaits(ctx, WaitFilter{TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(waits) != 1 || waits[0].Key != "ENG-9" {
		t.Errorf("a failed update left %+v", waits)
	}
}

func TestATicketHasOneTask(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	defer closeTestStore(t, s)
	first, err := s.CreateTask(ctx, Task{Title: "first", Ticket: "ENG-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateTask(ctx, first.ID, func(t *Task) error {
		t.Stage = StageClosed
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateTask(ctx, Task{Title: "second", Ticket: "ENG-1"})
	var taken *TicketTakenError
	if !errors.Is(err, ErrTicketTaken) || !errors.As(err, &taken) || taken.TaskID != first.ID {
		t.Fatalf("a second task for ENG-1: %v", err)
	}
	if got := err.Error(); got != "ENG-1 already has task "+first.ID {
		t.Errorf("error = %q", got)
	}
	if _, err := s.CreateTask(ctx, Task{Title: "no ticket"}); err != nil {
		t.Errorf("a task without a ticket: %v", err)
	}
	if _, err := s.CreateTask(ctx, Task{Title: "another no ticket"}); err != nil {
		t.Errorf("a second task without a ticket: %v", err)
	}
}

func TestClaimTaskRefusesAHeldTask(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	defer closeTestStore(t, s)
	task, err := s.CreateTask(ctx, Task{Title: "queued", Stage: StageQueued})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateWaits(ctx, task.ID, map[WaitKind][]Wait{WaitTicket: {{Key: "Backlog", Reason: "Not in Todo (Backlog)"}}}); err != nil {
		t.Fatal(err)
	}
	claim := func() error {
		_, err := s.ClaimTask(ctx, task.ID, func(Request) bool { return true }, func(t *Task) error {
			t.Stage = StageCoding
			return nil
		})
		return err
	}
	if err := claim(); !errors.Is(err, ErrHeld) {
		t.Fatalf("claim a task with a wait: %v", err)
	}
	if got, err := s.GetTask(ctx, task.ID); err != nil || got.Stage != StageQueued {
		t.Fatalf("a refused claim: %+v, %v", got, err)
	}
	if _, err := s.UpdateWaits(ctx, task.ID, map[WaitKind][]Wait{WaitTicket: nil}); err != nil {
		t.Fatal(err)
	}
	if err := claim(); err != nil {
		t.Fatalf("claim a free task: %v", err)
	}
	if got, err := s.GetTask(ctx, task.ID); err != nil || got.Stage != StageCoding {
		t.Errorf("a claimed task: %+v, %v", got, err)
	}
}
