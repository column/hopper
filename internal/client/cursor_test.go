package client

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func openCursors(t *testing.T, path string) *Cursors {
	t.Helper()
	c, err := OpenCursors(context.Background(), path)
	if err != nil {
		t.Fatalf("open cursors: %v", err)
	}
	return c
}

func TestCursorSurvivesARestartAndHasOneHolder(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "client.db")
	c := openCursors(t, path)
	if seq, err := c.Get(ctx, "http://a"); err != nil || seq != 0 {
		t.Fatalf("unread stream: %d, %v; want 0", seq, err)
	}
	if err := c.Set(ctx, "http://a", 41); err != nil {
		t.Fatalf("set: %v", err)
	}
	if err := c.Set(ctx, "http://a", 42); err != nil {
		t.Fatalf("set: %v", err)
	}
	if _, err := OpenCursors(ctx, path); !errors.Is(err, ErrClientRunning) {
		t.Errorf("second open: %v, want ErrClientRunning", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	c = openCursors(t, path)
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Errorf("close cursors: %v", err)
		}
	})
	if seq, err := c.Get(ctx, "http://a"); err != nil || seq != 42 {
		t.Errorf("after restart: %d, %v; want 42", seq, err)
	}
	if seq, err := c.Get(ctx, "http://b"); err != nil || seq != 0 {
		t.Errorf("another daemon: %d, %v; want 0", seq, err)
	}
}
