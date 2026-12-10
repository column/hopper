package approve

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/store"
)

func TestStepOutputHoldsBothStreamsInOrder(t *testing.T) {
	h := newHarness(t, scripted{stdout: `{"clusters": ["staging-main"]}`, stderr: "warning: slow\n"})
	v := h.offer(clustersThenNodes())

	if _, err := h.svc.StepOutput(h.ctx, v.ID, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("output before a decision: %v; want ErrNotFound", err)
	}
	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, []int{1}); err != nil {
		t.Fatal(err)
	}
	h.settle(v.ID)

	out, err := h.svc.StepOutput(h.ctx, v.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Final() || out.State != store.RunSucceeded || out.ExitCode == nil || len(out.Files) != 1 {
		t.Fatalf("output = %+v; want one file of a finished step", out)
	}
	data, err := os.ReadFile(out.Files[0])
	if want := `{"clusters": ["staging-main"]}warning: slow` + "\n"; err != nil || string(data) != want {
		t.Errorf("output file = %q, %v; want %q", data, err, want)
	}
}

func TestStepOutputFallsBackToStdoutThenStderr(t *testing.T) {
	h := newHarness(t, scripted{stdout: `{"clusters": ["staging-main"]}`})
	v := h.offer(clustersThenNodes())
	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, []int{1}); err != nil {
		t.Fatal(err)
	}
	h.settle(v.ID)
	files := stepFiles(h.svc.runDir(v.ID), 1)
	if err := os.Remove(files.Output); err != nil {
		t.Fatal(err)
	}

	out, err := h.svc.StepOutput(h.ctx, v.ID, 1)
	if err != nil || !slices.Equal(out.Files, []string{files.Stdout, files.Stderr}) {
		t.Errorf("output = %+v, %v; want stdout then stderr", out, err)
	}
}

func TestHistoryOutlivesTheDaemonsCopyAndARestart(t *testing.T) {
	h := newHarness(t, scripted{stdout: `{"clusters": ["staging-main"]}`}, scripted{stdout: "ok"})
	ran := h.offer(clustersThenNodes())
	if _, err := h.svc.Approve(h.ctx, ran.ID, h.status(ran.ID).Digest, nil); err != nil {
		t.Fatal(err)
	}
	h.settle(ran.ID)
	denied := h.offer(clustersThenNodes())
	if _, err := h.svc.Deny(h.ctx, denied.ID, "Not now"); err != nil {
		t.Fatal(err)
	}
	h.offer(clustersThenNodes())
	h.daemon.mu.Lock()
	h.daemon.runs = nil
	h.daemon.mu.Unlock()
	h.shutdown()
	h.svc = h.newService()

	past, err := h.svc.History(h.ctx, "t-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(past) != 2 || past[0].ID != denied.ID || past[1].ID != ran.ID {
		t.Fatalf("history = %+v; want the denied run, then the one that ran, and not the undecided one", past)
	}
	got := past[1]
	if got.DecidedAt.IsZero() || got.Summary != "List the staging cluster's nodes" || got.Digest == "" {
		t.Errorf("past run = %+v", got)
	}
	if want := []StepState{StepSucceeded, StepSucceeded}; !slices.Equal(h.states(got), want) {
		t.Errorf("states = %v, want %v", h.states(got), want)
	}
	step2 := got.Steps[1]
	if step2.Resolved == nil || step2.Resolved.Cluster != "eks-staging" || !strings.HasSuffix(step2.Argv[len(step2.Argv)-1], "staging-main") || step2.OutputDir == "" || step2.Action != "get nodes" {
		t.Errorf("step 2 = %+v; want what ran, where, and its output", step2)
	}
	if want := []StepState{StepState(store.RunDenied), StepState(store.RunSkipped)}; !slices.Equal(h.states(past[0]), want) || past[0].Steps[0].Summary != "Not now" {
		t.Errorf("denied run = %+v", past[0].Steps)
	}
	if other, err := h.svc.History(h.ctx, "t-2"); err != nil || len(other) != 0 {
		t.Errorf("another task's history = %+v, %v", other, err)
	}
}
