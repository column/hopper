package runlog

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/client"
	"github.com/column/hopper/internal/pci"
	"github.com/column/hopper/internal/run"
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
	r := NewReporter(l, d.post, nil, nil)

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
	if err := NewReporter(l, d.post, nil, nil).Poll(ctx); err != nil {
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
	if err := NewReporter(l, d.post, nil, nil).Poll(ctx); err != nil {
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

type saved struct {
	runID string
	kind  workflow.RunFileKind
	data  string
}

func TestReporterSendsAStepsFilesBeforeItsResult(t *testing.T) {
	ctx := context.Background()
	l := openLog(t)
	dir := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	long := strings.Repeat("x", workflow.FullOutputLimit) + "the end"
	write("step-1.output", long)
	write("step-1.tfplan", "PLAN")
	write("step-2.output", "card data")
	entries := []Entry{
		{RunID: "bastion-1", RequestID: "r-a", TaskID: "t-1", Step: 1, Site: "bastion", State: store.RunSucceeded, StdoutPath: filepath.Join(dir, "step-1.stdout")},
		{RunID: "pci-1", RequestID: "r-b", TaskID: "t-1", Step: 2, Site: "pci", State: store.RunSucceeded, StdoutPath: filepath.Join(dir, "step-2.stdout")},
	}
	for _, e := range entries {
		if err := l.Create(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	var order []string
	var files []saved
	d := &fakeDaemon{}
	post := func(ctx context.Context, runID string, rep workflow.StepReport) error {
		order = append(order, "result "+runID)
		return d.post(ctx, runID, rep)
	}
	save := func(_ context.Context, runID string, kind workflow.RunFileKind, data []byte) error {
		order = append(order, string(kind)+" "+runID)
		files = append(files, saved{runID, kind, string(data)})
		return nil
	}
	plans, err := run.NewPlanSealer([]byte(strings.Repeat("k", 32)))
	if err != nil {
		t.Fatal(err)
	}
	if err := NewReporter(l, post, save, plans).Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if want := []string{"output bastion-1", "tfplan bastion-1", "result bastion-1", "result pci-1"}; !slices.Equal(order, want) {
		t.Errorf("order = %v, want %v: a pci step's output stays on the laptop", order, want)
	}
	if len(files) < 2 {
		t.Fatalf("sent %d files", len(files))
	}
	note := run.OutputCutNote(int64(len("the end")))
	if out := files[0].data; !strings.HasPrefix(out, note) || len(out) != len(note)+workflow.FullOutputLimit || !strings.HasSuffix(out, "the end") {
		t.Errorf("output starts %q, %d bytes; want the cut note, then the last %d bytes", out[:40], len(out), workflow.FullOutputLimit)
	}
	if strings.Contains(files[1].data, "PLAN") {
		t.Error("the plan file went to the devbox unsealed")
	}
	sp, err := plans.Open("r-a", 1, []byte(files[1].data))
	if err != nil || string(sp.Plan) != "PLAN" {
		t.Errorf("open the sealed plan: %q, %v", sp.Plan, err)
	}
	if err := sp.CheckOutput([]byte(files[0].data)); err != nil {
		t.Errorf("the sealed plan does not vouch for the output sent: %v", err)
	}
	if err := sp.CheckOutput([]byte(files[0].data + "x")); err == nil {
		t.Error("the sealed plan vouches for a changed output")
	}
	if _, err := plans.Open("r-a", 2, []byte(files[1].data)); err == nil {
		t.Error("a plan sealed for step 1 opened as step 2's")
	}
}

func TestReporterSendsAShortOutputByteForByte(t *testing.T) {
	ctx := context.Background()
	l := openLog(t)
	dir := t.TempDir()
	want := "line one\r\n\x1b[31mred\x1b[0m\nlast line\n"
	if err := os.WriteFile(filepath.Join(dir, "step-1.output"), []byte(want), 0o600); err != nil {
		t.Fatal(err)
	}
	e := Entry{RunID: "laptop-1", RequestID: "r-a", TaskID: "t-1", Step: 1, Site: "laptop", State: store.RunSucceeded, StdoutPath: filepath.Join(dir, "step-1.stdout")}
	if err := l.Create(ctx, e); err != nil {
		t.Fatal(err)
	}
	var got string
	save := func(_ context.Context, _ string, _ workflow.RunFileKind, data []byte) error {
		got = string(data)
		return nil
	}
	if err := NewReporter(l, (&fakeDaemon{}).post, save, nil).Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("sent %q, want %q", got, want)
	}
}
