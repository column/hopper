package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/client"
	"github.com/column/hopper/internal/harness"
	"github.com/column/hopper/internal/store"
)

type fakeSessions struct {
	store   *store.Store
	mu      sync.Mutex
	hooks   []string
	sends   []string
	hookErr error
}

func (f *fakeSessions) StartForTask(ctx context.Context, taskID string) (*store.Session, error) {
	return f.store.CreateSession(ctx, store.Session{TaskID: taskID, Harness: "fake", TmuxName: "tmux-" + taskID})
}

func (f *fakeSessions) Send(_ context.Context, id, msg string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, id+": "+msg)
	return 2, nil
}

func (f *fakeSessions) Hook(_ context.Context, id, event string, payload json.RawMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hooks = append(f.hooks, id+" "+event+" "+string(payload))
	return f.hookErr
}

func startServer(t *testing.T) string {
	t.Helper()
	sock, _ := startServerWithSessions(t)
	return sock
}

func startServerWithSessions(t *testing.T) (string, *fakeSessions) {
	t.Helper()
	// macOS caps unix socket paths at 104 bytes, which t.TempDir() can exceed.
	dir, err := os.MkdirTemp("", "hopper")
	if err != nil {
		t.Fatalf("make temp dir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })

	st, err := store.Open(context.Background(), filepath.Join(dir, "hopper.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})

	sock := filepath.Join(dir, "hopper.sock")
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	sessions := &fakeSessions{store: st}
	go func() { served <- api.New(st, sessions).Serve(ctx, sock) }()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("serve: %v", err)
		}
		if _, err := os.Stat(sock); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("socket still exists after shutdown: %v", err)
		}
	})

	deadline := time.Now().Add(2 * time.Second)
	for {
		info, err := os.Stat(sock)
		if err == nil && info.Mode().Perm() == 0o600 {
			return sock, sessions
		}
		if time.Now().After(deadline) {
			t.Fatalf("socket not ready with mode 0600: %v %v", info, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTaskCreateThenList(t *testing.T) {
	ctx := context.Background()
	c := client.New(startServer(t))
	dir := t.TempDir()

	var result api.TaskCreated
	if err := c.Call(ctx, "task.create", map[string]string{"title": "hello", "dir": dir}, &result); err != nil {
		t.Fatalf("task.create: %v", err)
	}
	created := result.Task
	if created.ID == "" || created.Title != "hello" || created.Worktree != dir || created.Stage != store.StageQueued {
		t.Errorf("created = %+v", created)
	}
	if result.Session == nil || result.Session.TaskID != created.ID {
		t.Errorf("session = %+v, want one started for %s", result.Session, created.ID)
	}

	var tasks []store.Task
	if err := c.Call(ctx, "task.list", nil, &tasks); err != nil {
		t.Fatalf("task.list: %v", err)
	}
	if len(tasks) != 1 || tasks[0].ID != created.ID {
		t.Errorf("tasks = %+v, want [%s]", tasks, created.ID)
	}
}

func TestCallErrorsCarryACode(t *testing.T) {
	ctx := context.Background()
	c := client.New(startServer(t))

	tests := []struct {
		name   string
		method string
		params any
		want   api.ErrorCode
	}{
		{"unknown method", "task.explode", nil, api.CodeUnknownMethod},
		{"missing title", "task.create", map[string]string{"dir": t.TempDir()}, api.CodeInvalidParams},
		{"relative dir", "task.create", map[string]string{"title": "x", "dir": "."}, api.CodeInvalidParams},
		{"dir does not exist", "task.create", map[string]string{"title": "x", "dir": "/does/not/exist"}, api.CodeInvalidParams},
		{"bad params", "task.create", []int{1}, api.CodeInvalidParams},
		{"event without session", "session.event", map[string]string{"event": "Stop"}, api.CodeInvalidParams},
		{"event without name", "session.event", map[string]string{"session_id": "s-1"}, api.CodeInvalidParams},
		{"send without text", "session.send", map[string]string{"session_id": "s-1"}, api.CodeInvalidParams},
		{"event limit too big", "event.list", map[string]int{"limit": 5000}, api.CodeInvalidParams},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := c.Call(ctx, tt.method, tt.params, nil)
			var apiErr *api.Error
			if !errors.As(err, &apiErr) {
				t.Fatalf("got %v, want an *api.Error", err)
			}
			if apiErr.Code != tt.want {
				t.Errorf("code = %q (%s), want %q", apiErr.Code, apiErr.Message, tt.want)
			}
		})
	}
}

func TestCallWithNoDaemon(t *testing.T) {
	dir, err := os.MkdirTemp("", "hopper")
	if err != nil {
		t.Fatalf("make temp dir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	c := client.New(filepath.Join(dir, "missing.sock"))
	err = c.Call(context.Background(), "task.list", nil, nil)
	if !errors.Is(err, client.ErrDaemonNotRunning) {
		t.Fatalf("got %v, want ErrDaemonNotRunning", err)
	}
}

func TestSessionMethodsReachTheSessionService(t *testing.T) {
	ctx := context.Background()
	sock, sessions := startServerWithSessions(t)
	c := client.New(sock)

	if err := c.Call(ctx, "session.event", map[string]any{"session_id": "s-1", "event": "Stop", "payload": map[string]bool{"x": true}}, nil); err != nil {
		t.Fatalf("session.event: %v", err)
	}
	var sent api.SendResult
	if err := c.Call(ctx, "session.send", map[string]string{"session_id": "s-1", "text": "say hi"}, &sent); err != nil {
		t.Fatalf("session.send: %v", err)
	}
	if sent.Attempts != 2 {
		t.Errorf("attempts = %d, want 2", sent.Attempts)
	}
	sessions.mu.Lock()
	hooks, sends := slices.Clone(sessions.hooks), slices.Clone(sessions.sends)
	sessions.mu.Unlock()
	if !slices.Equal(hooks, []string{`s-1 Stop {"x":true}`}) || !slices.Equal(sends, []string{"s-1: say hi"}) {
		t.Errorf("hooks = %q, sends = %q", hooks, sends)
	}

	sessions.mu.Lock()
	sessions.hookErr = harness.ErrUnknownHook
	sessions.mu.Unlock()
	err := c.Call(ctx, "session.event", map[string]string{"session_id": "s-1", "event": "Nope"}, nil)
	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != api.CodeInvalidParams {
		t.Errorf("unknown hook: got %v, want invalid_params", err)
	}
}

func TestEventListPagesTheLog(t *testing.T) {
	ctx := context.Background()
	c := client.New(startServer(t))
	for _, title := range []string{"a", "b"} {
		if err := c.Call(ctx, "task.create", map[string]string{"title": title, "dir": t.TempDir()}, nil); err != nil {
			t.Fatalf("task.create: %v", err)
		}
	}
	var events []store.Event
	if err := c.Call(ctx, "event.list", map[string]int{"after": 1, "limit": 2}, &events); err != nil {
		t.Fatalf("event.list: %v", err)
	}
	if len(events) != 2 || events[0].Seq != 2 || events[0].Type != store.EventSessionCreated || events[1].Type != store.EventTaskCreated {
		t.Errorf("events = %+v, want seq 2 session.created then task.created", events)
	}
}
