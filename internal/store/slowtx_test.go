package store

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A transaction that holds the one connection past slowTx is logged with the
// store method that opened it; a quick one is not.
func TestSlowTransactionIsLogged(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	ctx := context.Background()
	if _, err := s.CreatePairing(ctx); err != nil {
		t.Fatal(err)
	}
	if logs.Len() != 0 {
		t.Fatalf("a quick transaction was logged: %s", logs.String())
	}

	clock := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time {
		clock = clock.Add(slowTx + time.Millisecond)
		return clock
	}
	if _, err := s.CreatePairing(ctx); err != nil {
		t.Fatal(err)
	}
	out := logs.String()
	if !strings.Contains(out, `msg="slow transaction"`) || !strings.Contains(out, "store.(*Store).CreatePairing") {
		t.Errorf("the slow transaction was not logged with its caller: %s", out)
	}
}
