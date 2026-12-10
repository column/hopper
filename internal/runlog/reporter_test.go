package runlog

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/client"
	"github.com/column/hopper/internal/pci"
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
	cursors, err := client.OpenCursors(context.Background(), filepath.Join(t.TempDir(), "client.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cursors.Close() })
	return New(cursors.DB())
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

func TestReporterSendsLeftOutStepsBeforeAnEarlierFailure(t *testing.T) {
	ctx := context.Background()
	l := openLog(t)
	failed := record(t, l, "r-a", 1, store.RunFailed)
	omitted := record(t, l, "r-a", 2, store.RunOmitted)
	skipped := record(t, l, "r-a", 3, store.RunSkipped)
	d := &fakeDaemon{}
	if err := NewReporter(l, d.post).Poll(ctx); err != nil {
		t.Fatal(err)
	}
	want := []post{{omitted, store.RunOmitted}, {failed, store.RunFailed}, {skipped, store.RunSkipped}}
	if !slices.Equal(d.posts, want) {
		t.Errorf("posts = %v, want %v: the daemon must hear step 2 was left out before step 1 fails the rest", d.posts, want)
	}
}

func TestAPCISummaryThatTripsTheScanIsWithheld(t *testing.T) {
	card := "row 1: 4111111111111111\n"
	for _, c := range []struct {
		site, summary, want string
	}{
		{"pci", card, pci.Withheld},
		{"pci", "-----BEGIN PRIVATE KEY-----", pci.Withheld},
		{"pci", "NAME READY\napi-1 1/1\n", "NAME READY\napi-1 1/1\n"},
		{"laptop", card, card},
	} {
		e := Entry{Site: c.site, State: store.RunSucceeded, Summary: c.summary}
		if got := e.Report().Summary; got != c.want {
			t.Errorf("%s %q reported %q, want %q", c.site, c.summary, got, c.want)
		}
	}
}
