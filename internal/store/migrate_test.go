package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/column/hopper/internal/dbmigrate"
)

var milestoneTables = []string{"parent", "agent", "message", "loop", "loop_event", "doc", "comment", "pr", "note", "posted", "chat"}

// seedDatabase writes path from a sqlite3 .dump, as an older hopper left it.
func seedDatabase(
	t *testing.T,
	path string,
	dump string,
) {
	t.Helper()
	body, err := os.ReadFile(dump)
	if err != nil {
		t.Fatal(err)
	}
	execRaw(t, path, string(body))
}

func execRaw(
	t *testing.T,
	path string,
	query string,
) {
	t.Helper()
	db, err := sql.Open("sqlite", dataSourceName(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query); err != nil {
		t.Fatalf("seed %s: %v", path, err)
	}
}

type schemaRow struct {
	Type, Name, Table string
	SQL               sql.NullString
}

func schemaOf(t *testing.T, s *Store) []schemaRow {
	t.Helper()
	rows, err := s.db.Query("SELECT type, name, tbl_name, sql FROM sqlite_master ORDER BY type, name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var schema []schemaRow
	for rows.Next() {
		var r schemaRow
		if err := rows.Scan(&r.Type, &r.Name, &r.Table, &r.SQL); err != nil {
			t.Fatal(err)
		}
		schema = append(schema, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return schema
}

func appliedMigrations(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.Query("SELECT name FROM schema_migrations ORDER BY version")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	return names
}

func backups(t *testing.T, path string) []string {
	t.Helper()
	found, err := filepath.Glob(path + ".bak-*")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range found {
		names = append(names, filepath.Base(f))
	}
	return names
}

func TestOpenMigratesAVersionSixDatabaseAndKeepsItsRows(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "hopper.db")
	seedDatabase(t, path, "testdata/v6.sql")

	s := openTestStore(t, path)
	t.Cleanup(func() { closeTestStore(t, s) })

	task, err := s.GetTask(ctx, "t-b9s3hmgy")
	if err != nil {
		t.Fatalf("task: %v", err)
	}
	if task.Ticket != "ENG-1" || task.Title != "v6 task" || task.Stage != StageCoding || task.StartError != "" || task.StartAttempts != 0 {
		t.Errorf("task = %+v", task)
	}
	sess, err := s.GetSession(ctx, "s-71s97b48")
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	if sess.NativeID != "native-1" || sess.Model != "" || sess.ResumedFrom != "" {
		t.Errorf("session = %+v", sess)
	}
	requests, err := s.ListRequests(ctx, RequestFilter{TaskID: task.ID})
	if err != nil || len(requests) != 2 {
		t.Fatalf("requests = %+v, %v; want 2", requests, err)
	}
	rec, err := s.GetRunRecord(ctx, "r-f79ts2qp")
	if err != nil {
		t.Fatalf("run record: %v", err)
	}
	if len(rec.Steps) != 1 || rec.Steps[0].ID != "run-v228r6pb" || rec.Steps[0].Tool != "aws" {
		t.Errorf("runs = %+v", rec.Steps)
	}
	if rec.Wait == nil || rec.Wait.Reason != "running on the laptop" {
		t.Errorf("wait = %+v", rec.Wait)
	}
	brief, err := s.GetBrief(ctx, task.ID)
	if err != nil || brief.Goal != "keep rows" || !slices.Equal(brief.Todo, []string{"migrate"}) {
		t.Errorf("brief = %+v, %v", brief, err)
	}
	if seq, err := s.LastEventSeq(ctx); err != nil || seq != 7 {
		t.Errorf("last event = %d, %v; want 7", seq, err)
	}

	for _, table := range milestoneTables {
		if _, err := s.db.ExecContext(ctx, "SELECT * FROM "+table+" LIMIT 0"); err != nil {
			t.Errorf("table %s: %v", table, err)
		}
	}
	if got := appliedMigrations(t, s); !slices.Equal(got, []string{"baseline", "workflow_parity", "brief_todo", "chat_keep_worktree", "reply", "landed", "grant", "approval", "run_grant", "doc_hidden", "todo", "later", "plan", "living_plan", "plan_auto", "retro", "parent_repo", "drop_snooze", "pr_reviews", "pr_reviewbot_rounds", "look_ticket", "timer", "later_timer", "deploy", "check", "deploy_pr", "brief_fields", "plan_looked"}) {
		t.Errorf("applied = %v", got)
	}
	var legacy int
	if err := s.db.QueryRow("SELECT version FROM schema_version").Scan(&legacy); err != nil || legacy != legacySchemaVersion {
		t.Errorf("schema_version = %d, %v; want it left at %d", legacy, err, legacySchemaVersion)
	}

	updated, err := s.UpdateTask(ctx, task.ID, func(t *Task) error {
		t.StartError = "worktree exists"
		t.StartAttempts = 2
		return nil
	})
	if err != nil {
		t.Fatalf("update task: %v", err)
	}
	if got, err := s.GetTask(ctx, task.ID); err != nil || *got != *updated {
		t.Errorf("task after update = %+v, %v; want %+v", got, err, updated)
	}
	resumed, err := s.CreateSession(ctx, Session{TaskID: task.ID, Harness: "codex", Model: "gpt-5", ResumedFrom: sess.ID})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if got, err := s.GetSession(ctx, resumed.ID); err != nil || *got != *resumed {
		t.Errorf("session = %+v, %v; want %+v", got, err, resumed)
	}
	if _, err := s.UpdateSession(ctx, resumed.ID, EventSessionStarted, func(sess *Session) error {
		sess.Model = "gpt-5.1"
		return nil
	}); err != nil {
		t.Fatalf("update session: %v", err)
	}
	if got, err := s.GetSession(ctx, resumed.ID); err != nil || got.Model != "gpt-5.1" || got.ResumedFrom != sess.ID {
		t.Errorf("session after update = %+v, %v", got, err)
	}
}

func TestOpenBacksUpAnExistingDatabaseBeforeMigrating(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hopper.db")
	seedDatabase(t, path, "testdata/v6.sql")
	closeTestStore(t, openTestStore(t, path))

	if got := backups(t, path); !slices.Equal(got, []string{"hopper.db.bak-2"}) {
		t.Fatalf("backups = %v, want hopper.db.bak-2", got)
	}
	bak, err := sql.Open("sqlite", "file:"+path+".bak-2?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer bak.Close()
	var version, tasks, migrationTables int
	if err := bak.QueryRow("SELECT version FROM schema_version").Scan(&version); err != nil || version != 6 {
		t.Errorf("backup schema_version = %d, %v; want 6", version, err)
	}
	if err := bak.QueryRow("SELECT count(*) FROM task").Scan(&tasks); err != nil || tasks != 1 {
		t.Errorf("backup tasks = %d, %v; want 1", tasks, err)
	}
	if err := bak.QueryRow("SELECT count(*) FROM sqlite_master WHERE name = 'schema_migrations'").Scan(&migrationTables); err != nil || migrationTables != 0 {
		t.Errorf("backup has schema_migrations (%d, %v); want the file as it was", migrationTables, err)
	}

	closeTestStore(t, openTestStore(t, path))
	if got := backups(t, path); !slices.Equal(got, []string{"hopper.db.bak-2"}) {
		t.Errorf("backups after a reopen with nothing pending = %v", got)
	}

	fresh := filepath.Join(t.TempDir(), "hopper.db")
	closeTestStore(t, openTestStore(t, fresh))
	if got := backups(t, fresh); len(got) != 0 {
		t.Errorf("a new database was backed up: %v", got)
	}
}

func TestFreshAndMigratedDatabasesHaveTheSameSchema(t *testing.T) {
	fresh := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, fresh) })

	v6Path := filepath.Join(t.TempDir(), "hopper.db")
	seedDatabase(t, v6Path, "testdata/v6.sql")
	v6 := openTestStore(t, v6Path)
	t.Cleanup(func() { closeTestStore(t, v6) })

	got, want := schemaOf(t, v6), schemaOf(t, fresh)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("migrated schema differs from a fresh one\n got: %+v\nwant: %+v", got, want)
	}
	if len(want) < 30 {
		t.Errorf("fresh schema has %d objects; the comparison is not looking at the database", len(want))
	}
}

func TestOpenRefusesADatabaseNewerThanTheBinary(t *testing.T) {
	cases := map[string]struct {
		seed string
		want string
	}{
		"schema_version": {
			seed: "CREATE TABLE schema_version (version INTEGER NOT NULL); INSERT INTO schema_version (version) VALUES (7);",
			want: "database schema version 7 is newer than this hopper understands (6)",
		},
		"schema_migrations": {
			seed: `
CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL);
INSERT INTO schema_migrations VALUES (1, 'baseline', ''), (2, 'workflow_parity', ''), (3, 'brief_todo', ''), (4, 'chat_keep_worktree', ''), (5, 'reply', ''), (6, 'landed', ''), (7, 'grant', ''), (8, 'approval', ''), (9, 'run_grant', ''), (10, 'doc_hidden', ''), (11, 'todo', ''), (12, 'later', ''), (13, 'plan', ''), (14, 'living_plan', ''), (15, 'plan_auto', ''), (16, 'retro', ''), (17, 'parent_repo', ''), (18, 'drop_snooze', ''), (19, 'pr_reviews', ''), (20, 'pr_reviewbot_rounds', ''), (21, 'look_ticket', ''), (22, 'timer', ''), (23, 'later_timer', ''), (24, 'deploy', ''), (25, 'check', ''), (26, 'deploy_pr', ''), (27, 'brief_fields', ''), (28, 'plan_looked', ''), (29, 'from_the_future', '');`,
			want: "database schema version 29 is newer than this hopper understands (28)",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "hopper.db")
			execRaw(t, path, c.seed)
			_, err := Open(context.Background(), path)
			var newer *dbmigrate.NewerError
			if !errors.As(err, &newer) || err.Error() != c.want {
				t.Fatalf("open: %v, want %q", err, c.want)
			}
			if got := backups(t, path); len(got) != 0 {
				t.Errorf("a refused database was backed up: %v", got)
			}
		})
	}
}

func TestMigratingLeavesATicketOnlyOnItsNewestTask(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "hopper.db")
	seedDatabase(t, path, "testdata/v6.sql")
	// The fixture's t-b9s3hmgy has ENG-1 at 12:00. t-zzzzzzzz ties it on
	// created_at and wins on id.
	execRaw(t, path, `
INSERT INTO task (id, kind, ticket, title, created_at) VALUES
    ('t-older001', 'task', 'ENG-1', 'older', '2026-12-09T11:00:00.000000Z'),
    ('t-zzzzzzzz', 'task', 'ENG-1', 'tie, larger id', '2026-12-09T12:00:00.000000Z'),
    ('t-two-new1', 'task', 'ENG-2', 'newer', '2026-12-09T13:00:00.000000Z'),
    ('t-two-old1', 'task', 'ENG-2', 'older', '2026-12-09T10:00:00.000000Z'),
    ('t-alone001', 'task', 'ENG-3', 'alone', '2026-12-09T09:00:00.000000Z'),
    ('t-none0001', 'task', '', 'no ticket', '2026-12-09T09:00:00.000000Z');`)

	// Every column set, so a json_object key that drifts from a tag shows.
	execRaw(t, path, `
INSERT INTO task (
    id, kind, ticket, title, repo, parent_id, branch, worktree, stage, autonomy,
    pr_url, snooze_until, snooze_reason, created_at, closed_at
)
VALUES (
    't-full0001', 'chat', 'ENG-2', 'every field', 'hopper', 't-parent01', 'bendoyle/eng-2', '/w/eng-2', 'closed', 'ask',
    'https://github.com/column/hopper/pull/2', '2026-12-10T08:00:00.000001Z', 'later', '2026-12-09T08:00:00.000000Z',
    '2026-12-09T14:00:00.500000Z'
);`)

	s := openTestStore(t, path)
	t.Cleanup(func() { closeTestStore(t, s) })

	tasks, err := s.ListTasks(ctx, TaskFilter{IncludeClosed: true})
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	got := map[string]string{}
	for _, task := range tasks {
		got[task.ID] = task.Ticket
	}
	want := map[string]string{
		"t-b9s3hmgy": "",
		"t-older001": "",
		"t-zzzzzzzz": "ENG-1",
		"t-two-new1": "ENG-2",
		"t-two-old1": "",
		"t-full0001": "",
		"t-alone001": "ENG-3",
		"t-none0001": "",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("tickets = %v, want %v", got, want)
	}

	events, err := s.EventsAfter(ctx, 7, 100)
	if err != nil {
		t.Fatalf("events after the fixture's: %v", err)
	}
	var updated []string
	for _, e := range events {
		if e.Type != EventTaskUpdated {
			t.Errorf("event %d is %s, want task.updated", e.Seq, e.Type)
			continue
		}
		updated = append(updated, e.TaskID)
		// Unknown fields fail, so a misspelt key shows even when its value is
		// zero. The snooze columns these events carry were dropped since.
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(e.Payload, &fields); err != nil {
			t.Fatalf("event %d: %v", e.Seq, err)
		}
		delete(fields, "snooze_until")
		delete(fields, "snooze_reason")
		payload, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader(payload))
		dec.DisallowUnknownFields()
		var fromEvent Task
		if err := dec.Decode(&fromEvent); err != nil {
			t.Errorf("decode event %d: %v", e.Seq, err)
			continue
		}
		// ship_attempt came later, with the column's default of 1.
		if _, ok := fields["ship_attempt"]; !ok {
			fromEvent.ShipAttempt = 1
		}
		task, err := s.GetTask(ctx, e.TaskID)
		if err != nil {
			t.Fatalf("get %s: %v", e.TaskID, err)
		}
		if fromEvent != *task {
			t.Errorf("event %d payload = %+v\nwant the task as stored = %+v", e.Seq, fromEvent, task)
		}
		if e.At.IsZero() {
			t.Errorf("event %d has no time", e.Seq)
		}
	}
	if want := []string{"t-full0001", "t-two-old1", "t-older001", "t-b9s3hmgy"}; !slices.Equal(updated, want) {
		t.Errorf("task.updated events for %v, want %v", updated, want)
	}

	if _, err := s.CreateTask(ctx, Task{Ticket: "ENG-2", Title: "another"}); err == nil {
		t.Error("the index does not hold after migrating")
	}
}

func TestATicketBelongsToOneTask(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })

	if _, err := s.CreateTask(ctx, Task{Ticket: "ENG-1", Title: "first"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateTask(ctx, Task{Ticket: "ENG-1", Title: "second"}); err == nil {
		t.Error("a second task for ENG-1 was created")
	}
	for range 2 {
		if _, err := s.CreateTask(ctx, Task{Title: "no ticket"}); err != nil {
			t.Errorf("task without a ticket: %v", err)
		}
	}
}
