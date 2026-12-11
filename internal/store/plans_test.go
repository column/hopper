package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

func TestAPlanTaskStartsShapingAndItsChangesMakeItsChangelog(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	defer closeTestStore(t, s)
	task, err := s.CreatePlanTask(ctx, Task{Title: "Widgets", Ticket: "ENG-7"}, "Plan the widgets")
	if err != nil {
		t.Fatal(err)
	}
	if task.Kind != TaskKindPlan || task.Stage != StageShaping {
		t.Errorf("task = %+v", task)
	}
	p, err := s.GetPlan(ctx, task.ID)
	if err != nil || p.Prompt != "Plan the widgets" || p.Filed == nil {
		t.Fatalf("plan = %+v, %v", p, err)
	}

	if _, err := s.UpdatePlan(ctx, task.ID, "", func(p *Plan) error { p.DocID = "doc_1"; return nil }); err != nil {
		t.Fatal(err)
	}
	filed := []PlanTicket{{ID: "schema", Identifier: "ENG-8", Title: "Schema"}, {ID: "api", Identifier: "ENG-9", BlockedBy: []string{"ENG-8"}}}
	if _, err := s.UpdatePlan(ctx, task.ID, "Filed 2 tickets", func(p *Plan) error { p.Filed = filed; return nil }); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("no")
	if _, err := s.UpdatePlan(ctx, task.ID, "never", func(p *Plan) error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("a failed update: %v", err)
	}

	p, err = s.GetPlan(ctx, task.ID)
	if err != nil || p.DocID != "doc_1" || len(p.Filed) != 2 || !slices.Equal(p.Filed[1].BlockedBy, []string{"ENG-8"}) {
		t.Fatalf("plan = %+v, %v", p, err)
	}
	changes, err := s.ListPlanChanges(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var notes []string
	for _, c := range changes {
		notes = append(notes, c.Note)
	}
	if !slices.Equal(notes, []string{"Plan started", "Filed 2 tickets"}) {
		t.Errorf("changelog = %v", notes)
	}
	if _, err := s.GetPlan(ctx, "task_none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing plan: %v", err)
	}
}
