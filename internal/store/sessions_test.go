package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/column/hopper/internal/ids"
)

func TestSessionLifecycleAppendsNamedEvents(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	fixed := time.Date(2026, 12, 8, 10, 30, 0, 0, time.UTC)
	s.now = func() time.Time { return fixed }

	task, err := s.CreateTask(ctx, Task{Title: "t"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	created, err := s.CreateSession(ctx, Session{TaskID: task.ID, Harness: "claude"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if created.Role != SessionRoleMain || created.TurnState != TurnIdle || ids.Kind(created.ID) != ids.Session {
		t.Errorf("created = %+v, want main, idle, sess_ id", created)
	}
	if _, err := s.UpdateSession(ctx, created.ID, EventSessionTurnStarted, func(sess *Session) error {
		sess.Turn++
		sess.TurnState = TurnRunning
		return nil
	}); err != nil {
		t.Fatalf("update session: %v", err)
	}

	got, err := s.GetSession(ctx, created.ID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if got.Turn != 1 || got.TurnState != TurnRunning {
		t.Errorf("got %+v, want turn 1 running", got)
	}

	events, err := s.EventsAfter(ctx, 0, 10)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	if len(events) != 3 || events[1].Type != EventSessionCreated || events[2].Type != EventSessionTurnStarted {
		t.Fatalf("events = %+v, want task.created, session.created, session.turn_started", events)
	}
	if events[2].TaskID != task.ID {
		t.Errorf("session event task_id = %q, want %q", events[2].TaskID, task.ID)
	}
	var payload Session
	if err := json.Unmarshal(events[2].Payload, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload != *got {
		t.Errorf("payload = %+v, want %+v", payload, got)
	}

	if _, err := s.UpdateSession(ctx, created.ID, EventSessionEnded, func(sess *Session) error {
		sess.EndedAt = fixed
		return nil
	}); err != nil {
		t.Fatalf("end session: %v", err)
	}
	live, err := s.ListSessions(ctx, SessionFilter{})
	if err != nil || len(live) != 0 {
		t.Errorf("live sessions = %+v, %v; want none", live, err)
	}
	all, err := s.ListSessions(ctx, SessionFilter{TaskID: task.ID, IncludeEnded: true})
	if err != nil || len(all) != 1 || !all[0].Ended() {
		t.Errorf("all sessions for task = %+v, %v; want the ended one", all, err)
	}
}

func TestSessionErrors(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })

	if _, err := s.CreateSession(ctx, Session{TaskID: "t-missing"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("create session for missing task: got %v, want ErrNotFound", err)
	}
	if _, err := s.GetSession(ctx, "s-missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("get missing session: got %v, want ErrNotFound", err)
	}
	if _, err := s.UpdateSession(ctx, "s-missing", EventSessionEnded, func(*Session) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Errorf("update missing session: got %v, want ErrNotFound", err)
	}
}

func TestOpenUpgradesAVersionOneDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "hopper.db")
	db, err := sql.Open("sqlite", dataSourceName(path))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `
CREATE TABLE schema_version (version INTEGER NOT NULL);
INSERT INTO schema_version (version) VALUES (1);`)
	if err != nil {
		t.Fatalf("seed version 1: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s := openTestStore(t, path)
	t.Cleanup(func() { closeTestStore(t, s) })
	var version int
	if err := s.db.QueryRowContext(ctx, "SELECT version FROM schema_version").Scan(&version); err != nil || version != legacySchemaVersion {
		t.Errorf("version = %d, %v; want %d", version, err, legacySchemaVersion)
	}
	if _, err := s.ListSessions(ctx, SessionFilter{}); err != nil {
		t.Errorf("session table missing after upgrade: %v", err)
	}
	if _, err := s.ListRequests(ctx, RequestFilter{}); err != nil {
		t.Errorf("request table missing after upgrade: %v", err)
	}
	if _, err := s.GetBrief(ctx, "t-none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("brief table missing after upgrade: %v", err)
	}
}
