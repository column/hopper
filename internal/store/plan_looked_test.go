package store

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/column/hopper/internal/checks"
)

func TestPlanLookedOnlyMovesForwardAndIsAnEvent(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	plan, err := s.CreatePlanTask(ctx, Task{Title: "Widgets", Ticket: "ENG-7"}, "Plan")
	if err != nil {
		t.Fatal(err)
	}
	last, err := s.LastEventSeq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if moved, err := s.MarkPlanLooked(ctx, plan.ID, last); err != nil || !moved {
		t.Fatalf("first look: %v, %v", moved, err)
	}
	p, err := s.GetPlan(ctx, plan.ID)
	if err != nil || p.LookedSeq != last || p.LookedAt.IsZero() {
		t.Fatalf("plan after a look = %+v, %v", p, err)
	}
	if moved, err := s.MarkPlanLooked(ctx, plan.ID, last-1); err != nil || moved {
		t.Errorf("a stale look moved the mark: %v, %v", moved, err)
	}
	if moved, err := s.MarkPlanLooked(ctx, plan.ID, last+1000); err != nil || !moved {
		t.Fatalf("a look past the last event: %v, %v", moved, err)
	}
	p, err = s.GetPlan(ctx, plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The first look's own event is the last one.
	if p.LookedSeq != last+1 {
		t.Errorf("looked_seq = %d, want it clamped to %d", p.LookedSeq, last+1)
	}
	if _, err := s.UpdatePlan(ctx, plan.ID, "Filed", func(p *Plan) error { p.DocID = "doc_1"; return nil }); err != nil {
		t.Fatal(err)
	}
	if p, err = s.GetPlan(ctx, plan.ID); err != nil || p.LookedSeq != last+1 {
		t.Errorf("an update of the plan lost its mark: %+v, %v", p, err)
	}
}

func TestOutcomesAreDeploysChecksAndClosesNewestFirst(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	ticket, err := s.CreateTask(ctx, Task{Title: "Schema", Ticket: "ENG-8", Stage: StageCoding})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateTask(ctx, Task{Title: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	var check *Check
	err = s.InTx(ctx, func(tx Tx) error {
		if _, _, err := tx.RecordDeploy(ctx, Deploy{TaskID: ticket.ID, Kind: DeployLand, SHA: "a1b2c3d"}); err != nil {
			return err
		}
		if _, _, err := tx.RecordDeploy(ctx, Deploy{TaskID: other.ID, Kind: DeployLand, SHA: "fff"}); err != nil {
			return err
		}
		if check, err = tx.CreateCheck(ctx, Check{TaskID: ticket.ID, What: "page loads"}, Timer{AfterEvent: "deploy", Reason: "check"}); err != nil {
			return err
		}
		_, err := tx.UpdateCheck(ctx, check.ID, func(c *Check) error { c.State, c.Evidence = checks.Passed, "200"; return nil })
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []Stage{StageClosed, StageClosed, StageChecking, StageClosed} {
		if _, err := s.UpdateTask(ctx, ticket.ID, func(t *Task) error { t.Stage = st; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ListOutcomes(ctx, []string{ticket.ID}, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for i, o := range got {
		kind := string(o.Type)
		if o.Type == EventCheckUpdated {
			var c Check
			if err := json.Unmarshal(o.Payload, &c); err != nil {
				t.Fatal(err)
			}
			kind += ":" + string(c.State)
		}
		kinds = append(kinds, kind)
		if i > 0 && got[i-1].Seq < o.Seq {
			t.Errorf("not newest first: %d before %d", got[i-1].Seq, o.Seq)
		}
	}
	// Two closes: the first, and the one after a checker reopened it; not
	// the update that left it closed.
	want := []string{"task.updated", "task.updated", "check.updated:passed", "deploy.recorded"}
	if len(kinds) != len(want) {
		t.Fatalf("outcomes = %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Errorf("outcomes = %v, want %v", kinds, want)
			break
		}
	}
	if old, err := s.ListOutcomes(ctx, []string{ticket.ID}, time.Now().Add(time.Hour)); err != nil || len(old) != 0 {
		t.Errorf("outcomes since an hour from now = %v, %v", old, err)
	}
}
