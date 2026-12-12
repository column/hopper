package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// The waiting rows are from a copy of the box's database on 2026-12-12: a
// task's later and a chat's. A woken one gets no timer.
func TestTheLaterTimerMigrationMovesWakeTimesOntoTimers(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "hopper.db")
	migrateTo(t, path, 22)
	execRaw(t, path, `
INSERT INTO task (id, kind, title, stage, repo, created_at) VALUES
    ('task_3NLcIVQ2BtrZnb6F7BRKK0f9bf7', 'task', 'network-waf: per-IP limit on dashboard login endpoints', 'pr', 'network-waf', '2026-12-11T22:55:08.622042Z'),
    ('task_3NJW1UiR5tIHZyeV1iauLGzdabr', 'chat', 'File the FLD AMI roll later ticket', '', 'tape', '2026-12-11T05:03:55.146682Z');
INSERT INTO later (id, task_id, ticket, title, url, parent_id, wake_at, state, note, created_at, updated_at) VALUES
    ('latr_3NMSAMiWE0tSHkbMK3w2FR4yEN9', 'task_3NLcIVQ2BtrZnb6F7BRKK0f9bf7', 'ENG-39406', 'network-waf: block DashboardLoginRateLimit',
     'https://linear.app/column-na/issue/ENG-39406/network-waf-block-dashboardloginratelimit', 'prnt_3NL5r6t9ztR18PLEo78aagp936u',
     '2026-12-19T06:01:36.718674Z', 'waiting', '', '2026-12-12T06:01:38.809554Z', '2026-12-12T06:01:38.809554Z'),
    ('latr_3NJWxA64vsF6YybTsZ0BkTDSVAA', 'task_3NJW1UiR5tIHZyeV1iauLGzdabr', 'ENG-39350', 'Roll FLD node groups to AMI 20261119 for CVE-2026-98432 (ENG-39101)',
     'https://linear.app/column-na/issue/ENG-39350/roll-fld-node-groups-to-ami-20261119-for-cve-2026-98432-eng-39101', 'p-hmrygjny',
     '2026-12-12T17:00:00.000000Z', 'waiting', '', '2026-12-11T05:11:34.901026Z', '2026-12-11T05:11:34.901026Z'),
    ('latr_3NJWxA64vsF6YybTsZ0BkTDwoke', 'task_3NJW1UiR5tIHZyeV1iauLGzdabr', 'ENG-39351', 'Already woken',
     '', 'p-hmrygjny', '2026-12-11T17:00:00.000000Z', 'woken', 'moved to Todo', '2026-12-10T05:11:34.901026Z', '2026-12-11T17:00:01.000000Z');
`)
	s := openTestStore(t, path)
	t.Cleanup(func() { closeTestStore(t, s) })

	timers, err := s.ListTimers(ctx, TimerFilter{})
	if err != nil || len(timers) != 2 {
		t.Fatalf("timers = %+v, %v; want the two waiting laters'", timers, err)
	}
	chat := timers[0]
	want := Timer{
		ID: chat.ID, OwnerKind: TimerOwnerTask, OwnerID: "task_3NJW1UiR5tIHZyeV1iauLGzdabr", Kind: TimerToTodo,
		DueAt: time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC), State: TimerPending, Payload: []byte(`{"ticket":"ENG-39350"}`),
		Reason: "Move ENG-39350 to Todo", CreatedAt: time.Date(2026, 12, 11, 5, 11, 34, 901026000, time.UTC),
	}
	if !timersEqual(chat, want) {
		t.Errorf("chat's later's timer = %+v\nwant %+v", chat, want)
	}
	if task := timers[1]; task.OwnerID != "task_3NLcIVQ2BtrZnb6F7BRKK0f9bf7" || task.Kind != TimerToTodo || string(task.Payload) != `{"ticket":"ENG-39406"}` ||
		!task.DueAt.Equal(time.Date(2026, 12, 19, 6, 1, 36, 718674000, time.UTC)) || task.ID == chat.ID {
		t.Errorf("task's later's timer = %+v", task)
	}

	waiting, err := s.ListLaters(ctx, LaterFilter{State: LaterWaiting})
	if err != nil || len(waiting) != 2 {
		t.Fatalf("waiting laters = %+v, %v", waiting, err)
	}
	if l := waiting[0]; l.Ticket != "ENG-39350" || !l.WakeAt.Equal(want.DueAt) || l.ParentID != "p-hmrygjny" || l.Title != "Roll FLD node groups to AMI 20261119 for CVE-2026-98432 (ENG-39101)" {
		t.Errorf("soonest later = %+v; want ENG-39350 at its timer's time", l)
	}
	if l := waiting[1]; l.Ticket != "ENG-39406" || !l.WakeAt.Equal(timers[1].DueAt) {
		t.Errorf("next later = %+v", l)
	}
	woken, err := s.GetLater(ctx, "latr_3NJWxA64vsF6YybTsZ0BkTDwoke")
	if err != nil || woken.State != LaterWoken || !woken.WakeAt.IsZero() || woken.Note != "moved to Todo" {
		t.Errorf("woken later = %+v, %v", woken, err)
	}
}
