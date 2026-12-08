package api_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/client"
	"github.com/column/hopper/internal/store"
)

func startServer(t *testing.T) string {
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
	go func() { served <- api.New(st).Serve(ctx, sock) }()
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
			return sock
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

	var created store.Task
	if err := c.Call(ctx, "task.create", map[string]string{"title": "hello", "dir": dir}, &created); err != nil {
		t.Fatalf("task.create: %v", err)
	}
	if created.ID == "" || created.Title != "hello" || created.Worktree != dir || created.Stage != store.StageQueued {
		t.Errorf("created = %+v", created)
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
