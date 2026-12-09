package runlog

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

type post struct {
	runID string
	state store.RunState
}

type fakeDaemon struct {
	posts []post
	fail  map[string]error
}

func (d *fakeDaemon) post(_ context.Context, runID string, rep workflow.StepReport) error {
	if err := d.fail[runID]; err != nil {
		return err
	}
	d.posts = append(d.posts, post{runID, rep.State})
	return nil
}

func openLog(t *testing.T) *Log {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "client.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	l, err := Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func record(
	t *testing.T,
	l *Log,
	requestID string,
	step int,
	state store.RunState,
) string {
	t.Helper()
	e := Entry{
		RunID:     requestID + "-" + string(rune('0'+step)),
		RequestID: requestID,
		TaskID:    "t-1",
		Step:      step,
		Site:      "laptop",
		Argv:      []string{"aws", "sts", "get-caller-identity"},
		State:     state,
	}
	if err := l.Create(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	return e.RunID
}

func TestReporterSendsStepsInOrderAndHoldsBackAfterAFailure(t *testing.T) {
	ctx := context.Background()
	l := openLog(t)
	a1 := record(t, l, "r-a", 1, store.RunSucceeded)
	a2 := record(t, l, "r-a", 2, store.RunRunning)
	b1 := record(t, l, "r-b", 1, store.RunFailed)
	d := &fakeDaemon{fail: map[string]error{a1: errors.New("connection refused")}}
	r := NewReporter(l, d.post)

	if err := r.Poll(ctx); err == nil {
		t.Error("Poll hid the failed post")
	}
	if want := []post{{b1, store.RunFailed}}; !slices.Equal(d.posts, want) {
		t.Errorf("posts = %v, want %v: step 2 of r-a must wait for step 1", d.posts, want)
	}

	delete(d.fail, a1)
	if err := r.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Update(ctx, a2, func(e *Entry) { e.State = store.RunSucceeded }); err != nil {
		t.Fatal(err)
	}
	if err := r.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	want := []post{{b1, store.RunFailed}, {a1, store.RunSucceeded}, {a2, store.RunRunning}, {a2, store.RunSucceeded}}
	if !slices.Equal(d.posts, want) {
		t.Errorf("posts = %v, want %v", d.posts, want)
	}
	if left, err := l.ListUnreported(ctx); err != nil || len(left) != 0 {
		t.Errorf("unreported = %v, %v; want none", left, err)
	}
}

func TestReporterDropsAReportTheDaemonRefuses(t *testing.T) {
	ctx := context.Background()
	l := openLog(t)
	gone := record(t, l, "r-gone", 1, store.RunSucceeded)
	d := &fakeDaemon{fail: map[string]error{gone: &api.Error{Code: api.CodeNotFound, Message: "no run"}}}
	if err := NewReporter(l, d.post).Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if left, err := l.ListUnreported(ctx); err != nil || len(left) != 0 {
		t.Errorf("unreported = %v, %v; want the refused report dropped", left, err)
	}
}
