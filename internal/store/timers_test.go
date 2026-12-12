package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/column/hopper/internal/dbmigrate"
)

// migrateTo writes path as a hopper with migrations up to last left it.
func migrateTo(t *testing.T, path string, last int) {
	t.Helper()
	all, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	migrations, err := dbmigrate.Load(all)
	if err != nil {
		t.Fatal(err)
	}
	upTo := fstest.MapFS{}
	for _, m := range migrations[:last] {
		upTo[fmt.Sprintf("%04d_%s.sql", m.Version, m.Name)] = &fstest.MapFile{Data: []byte(m.SQL)}
	}
	db, err := sql.Open("sqlite", dataSourceName(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := dbmigrate.Apply(context.Background(), db, upTo); err != nil {
		t.Fatalf("migrate to %d: %v", last, err)
	}
}

// The rows are from a copy of the box's database on 2026-12-12: a chat's
// date wait, and a ticket's blocked-by wait that stays a wait.
func TestTheTimerMigrationMovesDateWaitsOntoTimers(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "hopper.db")
	migrateTo(t, path, 21)
	execRaw(t, path, `
INSERT INTO task (id, kind, title, stage, repo, created_at) VALUES
    ('task_3NMKa62ieNHG88exXe3ahR0fwFC', 'chat', 'Overnight: unattended plans', '', 'hopper', '2026-12-12T04:59:16.175264Z'),
    ('task_3NLcIZbMSHQfew8hI9aSoVPaMjV', 'task', 'Add the online-banking WAF to the weekly WAF digest', 'queued', '', '2026-12-11T22:55:08.618947Z'),
    ('task_3NLcIZbMSHQfew8hI9aSoVPlan0', 'plan', 'A plan that waits', '', '', '2026-12-11T22:55:08.618947Z');
INSERT INTO wait (task_id, kind, key, until, reason, created_at) VALUES
    ('task_3NMKa62ieNHG88exXe3ahR0fwFC', 'date', '2026-12-12T09:11:39Z', '2026-12-12T09:11:39.244504Z', 'Next check on ENG-39408 and ENG-39409: progress, stalls, open revision cards, daemon errors', '2026-12-12T08:26:39.245860Z'),
    ('task_3NLcIZbMSHQfew8hI9aSoVPaMjV', 'blocked-by', 'ENG-39389', '', 'Blocked by ENG-39389', '2026-12-11T22:55:08.619127Z'),
    ('task_3NLcIZbMSHQfew8hI9aSoVPlan0', 'date', '2026-12-13T09:00:00Z', '2026-12-13T09:00:00.000000Z', 'Look again tomorrow', '2026-12-12T08:00:00.000000Z');
`)
	s := openTestStore(t, path)
	t.Cleanup(func() { closeTestStore(t, s) })

	timers, err := s.ListTimers(ctx, TimerFilter{})
	if err != nil || len(timers) != 2 {
		t.Fatalf("timers = %+v, %v; want the two date waits", timers, err)
	}
	chat := timers[0]
	want := Timer{
		ID: chat.ID, OwnerKind: TimerOwnerTask, OwnerID: "task_3NMKa62ieNHG88exXe3ahR0fwFC", Kind: TimerWait,
		DueAt: time.Date(2026, 12, 12, 9, 11, 39, 244504000, time.UTC), State: TimerPending, Payload: chat.Payload,
		Reason:    "Next check on ENG-39408 and ENG-39409: progress, stalls, open revision cards, daemon errors",
		CreatedAt: time.Date(2026, 12, 12, 8, 26, 39, 245860000, time.UTC),
	}
	if chat.ID == "" || string(chat.Payload) != "{}" || !timersEqual(chat, want) {
		t.Errorf("chat's timer = %+v\nwant %+v", chat, want)
	}
	if got, err := s.GetTimer(ctx, chat.ID); err != nil || !timersEqual(*got, chat) {
		t.Errorf("get %s = %+v, %v", chat.ID, got, err)
	}
	if plan := timers[1]; plan.OwnerKind != TimerOwnerPlan || plan.OwnerID != "task_3NLcIZbMSHQfew8hI9aSoVPlan0" || plan.Reason != "Look again tomorrow" {
		t.Errorf("plan's timer = %+v", plan)
	}
	if plan := timers[1]; plan.ID == chat.ID {
		t.Errorf("two timers share ID %s", plan.ID)
	}
	waits, err := s.ListWaits(ctx, WaitFilter{})
	if err != nil || len(waits) != 1 || waits[0].Kind != WaitBlockedBy || waits[0].Key != "ENG-39389" {
		t.Errorf("waits = %+v, %v; want the blocked-by wait alone", waits, err)
	}
}

func timersEqual(a, b Timer) bool {
	return a.ID == b.ID && a.OwnerKind == b.OwnerKind && a.OwnerID == b.OwnerID && a.Kind == b.Kind &&
		a.DueAt.Equal(b.DueAt) && a.AfterEvent == b.AfterEvent && a.AfterOffset == b.AfterOffset &&
		a.State == b.State && string(a.Payload) == string(b.Payload) && a.Reason == b.Reason &&
		a.CreatedAt.Equal(b.CreatedAt) && a.FiredAt.Equal(b.FiredAt)
}

func TestTimersFireOrCancelOnceEachWithItsEvent(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	task, err := s.CreateTask(ctx, Task{Title: "waits"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)

	for name, bad := range map[string]Timer{
		"no owner":      {OwnerKind: TimerOwnerTask, Kind: TimerWait, DueAt: now},
		"unknown owner": {OwnerKind: TimerOwnerTask, OwnerID: "task_none", Kind: TimerWait, DueAt: now},
		"owner kind":    {OwnerKind: "chat", OwnerID: task.ID, Kind: TimerWait, DueAt: now},
		"neither":       {OwnerKind: TimerOwnerTask, OwnerID: task.ID, Kind: TimerWait},
		"both":          {OwnerKind: TimerOwnerTask, OwnerID: task.ID, Kind: TimerWait, DueAt: now, AfterEvent: "deploy"},
		"no kind":       {OwnerKind: TimerOwnerTask, OwnerID: task.ID, DueAt: now},
	} {
		if _, err := s.CreateTimer(ctx, bad); err == nil {
			t.Errorf("%s: created", name)
		}
	}

	soon, err := s.CreateTimer(ctx, Timer{OwnerKind: TimerOwnerTask, OwnerID: task.ID, Kind: TimerWait, DueAt: now.Add(time.Minute), Reason: "soon"})
	if err != nil {
		t.Fatal(err)
	}
	later, err := s.CreateTimer(ctx, Timer{OwnerKind: TimerOwnerTask, OwnerID: task.ID, Kind: TimerWait, DueAt: now.Add(time.Hour), Reason: "later"})
	if err != nil {
		t.Fatal(err)
	}
	onDeploy, err := s.CreateTimer(ctx, Timer{OwnerKind: TimerOwnerTask, OwnerID: task.ID, Kind: TimerWait, AfterEvent: "deploy", AfterOffset: 5 * time.Minute, Reason: "after deploy"})
	if err != nil {
		t.Fatal(err)
	}
	ids := func(f TimerFilter) []string {
		t.Helper()
		timers, err := s.ListTimers(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, tm := range timers {
			out = append(out, tm.Reason)
		}
		return out
	}
	if got := ids(TimerFilter{OwnerID: task.ID}); len(got) != 3 || got[0] != "soon" || got[1] != "later" || got[2] != "after deploy" {
		t.Errorf("list = %v; want soonest first, undated last", got)
	}
	if got := ids(TimerFilter{State: TimerPending, DueBy: now.Add(time.Minute)}); len(got) != 1 || got[0] != "soon" {
		t.Errorf("due = %v; want soon alone", got)
	}
	if got, err := s.GetTimer(ctx, onDeploy.ID); err != nil || got.AfterEvent != "deploy" || got.AfterOffset != 5*time.Minute || !got.DueAt.IsZero() {
		t.Errorf("get = %+v, %v", got, err)
	}

	fired, err := s.UpdateTimer(ctx, soon.ID, func(t *Timer) error {
		t.State = TimerFired
		return nil
	})
	if err != nil || fired.State != TimerFired || fired.FiredAt.IsZero() {
		t.Fatalf("fire = %+v, %v", fired, err)
	}
	if _, err := s.UpdateTimer(ctx, soon.ID, func(t *Timer) error {
		t.State = TimerCancelled
		return nil
	}); !errors.Is(err, ErrTimerEnded) {
		t.Errorf("cancel a fired timer: %v, want ErrTimerEnded", err)
	}
	if _, err := s.UpdateTimer(ctx, later.ID, func(t *Timer) error {
		t.State = TimerCancelled
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateTimer(ctx, onDeploy.ID, func(t *Timer) error {
		t.DueAt = now.Add(5 * time.Minute)
		t.OwnerID = "task_other"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetTimer(ctx, onDeploy.ID); err != nil || got.OwnerID != task.ID || !got.DueAt.Equal(now.Add(5*time.Minute)) {
		t.Errorf("resolved = %+v, %v; want dated with its owner kept", got, err)
	}
	if _, err := s.GetTimer(ctx, "timr_none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("get a missing timer: %v", err)
	}

	events, err := s.EventsAfter(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var types []EventType
	for _, e := range events {
		if e.TaskID == task.ID && e.Type != EventTaskCreated {
			types = append(types, e.Type)
		}
	}
	want := []EventType{EventTimerCreated, EventTimerCreated, EventTimerCreated, EventTimerFired, EventTimerCancelled, EventTimerUpdated}
	if len(types) != len(want) {
		t.Fatalf("events = %v, want %v", types, want)
	}
	for i := range want {
		if types[i] != want[i] {
			t.Errorf("events = %v, want %v", types, want)
			break
		}
	}
}

func TestTimerLookupsUseTheirIndexes(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	for name, c := range map[string]struct {
		filter TimerFilter
		index  string
	}{
		"due poll":     {TimerFilter{State: TimerPending, DueBy: time.Now()}, "timer_due"},
		"owner lookup": {TimerFilter{OwnerID: "task_1", Kind: TimerWait, State: TimerPending}, "timer_owner"},
	} {
		where, args := timerWhere(c.filter)
		rows, err := s.db.QueryContext(ctx, "EXPLAIN QUERY PLAN SELECT "+timerColumns+" FROM timer WHERE "+where, args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		if len(plan) != 1 || !strings.Contains(plan[0], "USING INDEX "+c.index) {
			t.Errorf("%s: plan %q, want it to use %s", name, plan, c.index)
		}
	}
}
