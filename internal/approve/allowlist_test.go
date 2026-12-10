package approve

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/pci"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/tailnet"
	"github.com/column/hopper/internal/workflow"
)

func (h *harness) allowlistOn() {
	h.svc.mu.Lock()
	h.svc.pciAllowlist = true
	h.svc.mu.Unlock()
}

func pciStep(args ...string) run.Step {
	return run.Step{Tool: run.ToolKubectl, Target: run.Target{Context: "eks-pci-prod-west", Namespace: "app"}, Args: args}
}

func decisions(st RunStatus) []string {
	var ds []string
	for _, ss := range st.Steps {
		ds = append(ds, ss.Decision)
	}
	return ds
}

func TestAnAllowTablePCIRunStartsWithNoCard(t *testing.T) {
	h := newHarness(t)
	h.allowlistOn()
	v := h.offer(pciAWSRun())

	st := h.settle(v.ID)
	if st.Next != 0 || st.Steps[0].State != StepSucceeded || st.Steps[0].Decision != string(Allowlisted) {
		t.Fatalf("next %d, step %s decided %q; want it run with no card, allowlisted", st.Next, st.Steps[0].State, st.Steps[0].Decision)
	}
	if got := h.pci.ran(); len(got) != 1 || !slices.Contains(got[0], "list-clusters") {
		t.Errorf("ran %q", got)
	}
	past, err := h.svc.History(h.ctx, "t-1")
	if err != nil || len(past) != 1 || past[0].Steps[0].Decision != string(Allowlisted) {
		t.Errorf("history = %+v, %v; want the run, allowlisted", past, err)
	}
}

func TestTheAllowlistIsOffUnlessBenTurnsItOn(t *testing.T) {
	h := newHarness(t)
	v := h.offer(pciAWSRun())

	if st := h.status(v.ID); st.Next != 1 {
		t.Fatalf("next = %d; want a card", st.Next)
	}
	time.Sleep(30 * time.Millisecond)
	if got := h.pci.ran(); len(got) != 0 {
		t.Fatalf("ran %q with the allowlist off", got)
	}
	h.approve(v.ID)
	if st := h.settle(v.ID); st.Steps[0].Decision != string(Approved) {
		t.Errorf("decision = %q; want approved", st.Steps[0].Decision)
	}
}

func TestARunWithAnyStepOffTheAllowTableGetsACard(t *testing.T) {
	for name, steps := range map[string][]run.Step{
		"ask row": {
			{Tool: run.ToolAWS, Target: run.Target{Profile: "pci-prod", Region: "us-west-2"}, Args: run.Args{"eks", "list-clusters"}},
			{Tool: run.ToolAWS, Target: run.Target{Profile: "pci-prod", Region: "us-west-2"}, Args: run.Args{"guardduty", "list-findings", "--detector-id", "d"}},
		},
		"configmaps": {pciStep("get", "configmaps")},
		"write":      {pciStep("delete", "pod", "api-1")},
		"captured value": {
			{Tool: run.ToolAWS, Target: run.Target{Profile: "pci-prod", Region: "us-west-2"}, Args: run.Args{"eks", "list-clusters"}, Capture: map[string]string{"c": ".clusters[0]"}},
			pciStep("get", "pods", "-l", "cluster={{c}}"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.allowlistOn()
			r := pciAWSRun()
			r.Steps = steps
			v := h.offer(r)
			if st := h.status(v.ID); st.Next != 1 || st.Problem != "" {
				t.Fatalf("next %d, problem %q; want a card", st.Next, st.Problem)
			}
			time.Sleep(30 * time.Millisecond)
			if got := h.pci.ran(); len(got) != 0 {
				t.Fatalf("ran %q with no card", got)
			}
		})
	}
}

func TestAnAllowlistedRunNeverSwitchesTheTailnet(t *testing.T) {
	for _, mode := range []tailnet.Mode{tailnet.ModeAsk, tailnet.ModeAuto} {
		t.Run(string(mode), func(t *testing.T) {
			h := newHarness(t)
			h.setMode(mode)
			h.allowlistOn()
			v := h.offer(pciRun())

			var st RunStatus
			h.waitFor("the run to wait without switching", func() bool {
				st = h.status(v.ID)
				return strings.Contains(st.Waiting, "never switches the tailnet")
			})
			if st.Switch != nil || h.svc.Tailnet().Pending != nil {
				t.Errorf("pending switch %+v; want none", h.svc.Tailnet().Pending)
			}
			if view := h.svc.Tailnet(); view.Held != 2 || !slices.Equal(view.HeldRuns, []string{v.ID}) {
				t.Errorf("held %d %v; want both steps of %s", view.Held, view.HeldRuns, v.ID)
			}
			if got := st.Steps[0].Summary; got != workflow.HeldSummary {
				t.Errorf("summary = %q; want the held note the daemon is told", got)
			}
			time.Sleep(30 * time.Millisecond)
			if len(h.ts.switched()) != 0 || len(h.pci.ran()) != 0 {
				t.Fatalf("switched %v and ran %q; want the run held on column.com", h.ts.switched(), h.pci.ran())
			}

			h.ts.set(tailnet.PCI)
			st = h.settle(v.ID)
			if !slices.Equal(h.states(st), []StepState{StepSucceeded, StepSucceeded}) {
				t.Fatalf("states once Ben is on PCI = %v", h.states(st))
			}
			if st.Steps[0].Summary == workflow.HeldSummary {
				t.Error("the held note outlived the step starting")
			}
			if !slices.Equal(decisions(st), []string{"allowlisted", "allowlisted"}) {
				t.Errorf("decisions = %q", decisions(st))
			}
			if len(h.ts.switched()) != 0 {
				t.Errorf("switches = %v; want none", h.ts.switched())
			}
		})
	}
}

func TestBensKeyReleasesHeldReadsIntoOneBatch(t *testing.T) {
	h := newHarness(t)
	h.allowlistOn()
	if _, err := h.svc.ReleaseHeld(); !errors.Is(err, ErrRefused) {
		t.Fatalf("release with nothing held: %v; want refused", err)
	}
	first, second := h.offer(pciRun()), h.offer(pciRun())
	h.waitFor("both reads to be held", func() bool {
		h.status(first.ID)
		h.status(second.ID)
		return h.svc.Tailnet().Held == 4
	})
	time.Sleep(30 * time.Millisecond)
	if len(h.ts.switched()) != 0 {
		t.Fatalf("switched %v before the key", h.ts.switched())
	}

	view, err := h.svc.ReleaseHeld()
	if err != nil {
		t.Fatal(err)
	}
	if view.Held != 0 {
		t.Errorf("held after the key = %d; want 0", view.Held)
	}
	for _, id := range []string{first.ID, second.ID} {
		if st := h.settle(id); !slices.Equal(h.states(st), []StepState{StepSucceeded, StepSucceeded}) {
			t.Fatalf("%s = %v", id, h.states(st))
		}
	}
	h.switchedBack()
	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.Main}) {
		t.Errorf("switches = %v; want one switch for both and one back, with no click in ask mode", got)
	}
	if got := h.pci.tailnets(); len(got) != 4 || !allOn(got, tailnet.PCI) {
		t.Errorf("steps ran on %v; want all four on %s", got, tailnet.PCI)
	}
}

func TestBensKeyDuringASwitchBackStartsTheNextBatch(t *testing.T) {
	h := newHarness(t)
	h.allowlistOn()
	h.ts.mu.Lock()
	h.ts.pauseAt, h.ts.paused, h.ts.resume = tailnet.Main, make(chan struct{}), make(chan struct{})
	h.ts.mu.Unlock()
	asked := pciRun()
	asked.Steps = []run.Step{pciStep("get", "configmaps")}
	approved := h.offer(asked)
	h.approve(approved.ID)
	h.waitFor("the switch to wait for a click", func() bool { return h.status(approved.ID).Switch != nil })
	if _, err := h.svc.ConfirmSwitch(tailnet.PCI); err != nil {
		t.Fatal(err)
	}
	h.settle(approved.ID)
	<-h.ts.paused

	read := h.offer(pciRun())
	h.waitFor("the read to be held", func() bool {
		h.status(read.ID)
		return h.svc.Tailnet().Held == 2
	})
	if _, err := h.svc.ReleaseHeld(); err != nil {
		t.Fatal(err)
	}
	close(h.ts.resume)
	if st := h.settle(read.ID); !slices.Equal(h.states(st), []StepState{StepSucceeded, StepSucceeded}) {
		t.Fatalf("released read = %v", h.states(st))
	}
	h.switchedBack()
	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.Main, tailnet.PCI, tailnet.Main}) {
		t.Errorf("switches = %v; want the key to start the next batch with no second click", got)
	}
}

func TestAReadRaisedDuringASwitchBackIsMarkedHeld(t *testing.T) {
	h := newHarness(t)
	h.setMode(tailnet.ModeAuto)
	h.allowlistOn()
	h.ts.mu.Lock()
	h.ts.pauseAt, h.ts.paused, h.ts.resume = tailnet.Main, make(chan struct{}), make(chan struct{})
	h.ts.mu.Unlock()
	asked := pciRun()
	asked.Steps = []run.Step{pciStep("get", "configmaps")}
	approved := h.offer(asked)
	h.approve(approved.ID)
	h.settle(approved.ID)
	<-h.ts.paused

	read := h.offer(pciRun())
	h.status(read.ID)
	close(h.ts.resume)
	h.waitFor("the read to be held once the laptop is back on column.com", func() bool {
		return h.status(read.ID).Steps[0].Summary == workflow.HeldSummary
	})
	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.Main}) {
		t.Errorf("switches = %v; want the read held, with no switch for it", got)
	}
}

func TestTheTripwireScansEachStreamOnItsOwn(t *testing.T) {
	var scan tripwire
	exec := scan.watch(func(_ context.Context, _ run.Command, out run.Output) (run.ExecResult, error) {
		for _, w := range []struct {
			to   io.Writer
			text string
		}{{out.Stdout, "pan=41111111"}, {out.Stderr, "warning\n"}, {out.Stdout, "11111111\n"}} {
			if _, err := io.WriteString(w.to, w.text); err != nil {
				return run.ExecResult{}, err
			}
		}
		return run.ExecResult{}, nil
	})
	if _, err := exec(context.Background(), run.Command{}, run.Output{Stdout: io.Discard, Stderr: io.Discard}); err != nil {
		t.Fatal(err)
	}
	scan.close()
	if what, hit := scan.Found(); !hit || what != "a card number" {
		t.Errorf("Found = %q, %v; want the card number stderr split", what, hit)
	}
}

func TestAStepRecordsItsFullOutputSizeAndAWithheldSummary(t *testing.T) {
	for name, output := range map[string]string{
		"in the summary":              "id,pan\n1,4111111111111111\n",
		"scrolled out of the summary": "id,pan\n1,4111111111111111\n" + strings.Repeat("2,none\n", 1000),
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.pci.script = []scripted{{stdout: output}}
			h.allowlistOn()
			v := h.offer(pciAWSRun())
			st := h.settle(v.ID)
			if !st.Steps[0].Withheld || st.Steps[0].Summary != pci.Withheld {
				t.Errorf("step = %+v; want it withheld", st.Steps[0])
			}
			entries, err := h.log.ListRequest(h.ctx, v.ID)
			if err != nil || len(entries) != 1 {
				t.Fatal(entries, err)
			}
			if e := entries[0]; e.Bytes != int64(len(output)) || e.Report().Summary != pci.Withheld {
				t.Errorf("bytes %d, reported %q; want %d and withheld", e.Bytes, e.Report().Summary, len(output))
			}
		})
	}
}

func TestAnAllowlistedRunRidesAlongWithASwitchBenApproved(t *testing.T) {
	h := newHarness(t)
	h.setMode(tailnet.ModeAuto)
	h.allowlistOn()
	passive := h.offer(pciRun())
	h.waitFor("the allowlisted run to wait", func() bool { return h.status(passive.ID).Waiting != "" })

	asked := pciRun()
	asked.Steps = []run.Step{pciStep("get", "configmaps")}
	approved := h.offer(asked)
	if st := h.status(approved.ID); st.Next != 1 {
		t.Fatalf("configmaps run next = %d; want a card", st.Next)
	}
	h.approve(approved.ID)
	h.settle(approved.ID)
	if st := h.settle(passive.ID); !slices.Equal(h.states(st), []StepState{StepSucceeded, StepSucceeded}) {
		t.Fatalf("allowlisted run = %v; want it run on Ben's switch", h.states(st))
	}
	h.switchedBack()
	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.Main}) {
		t.Errorf("switches = %v; want Ben's one switch and back", got)
	}
	if got := h.pci.tailnets(); len(got) != 3 || !allOn(got, tailnet.PCI) {
		t.Errorf("steps ran on %v; want all three on %s", got, tailnet.PCI)
	}
}

func TestAnAllowlistedRunNeverKeepsTheLaptopOnPCI(t *testing.T) {
	first, second := make(chan struct{}), make(chan struct{})
	h := newHarness(t)
	h.pci.script = []scripted{{stdout: "{}", hold: first}, {stdout: "{}", hold: second}}
	h.setMode(tailnet.ModeAuto)
	h.allowlistOn()
	h.svc.switcher.mu.Lock()
	h.svc.switcher.passiveGrace = 50 * time.Millisecond
	h.svc.switcher.mu.Unlock()
	read := pciRun()
	read.Steps = []run.Step{pciStep("get", "pods")}
	passive := h.offer(read)
	h.waitFor("the allowlisted run to wait", func() bool { return h.status(passive.ID).Waiting != "" })

	asked := pciRun()
	asked.Steps = []run.Step{pciStep("get", "configmaps")}
	approved := h.offer(asked)
	h.approve(approved.ID)
	<-h.pci.started
	<-h.pci.started
	benHold, passiveHold := first, second
	if !slices.Contains(h.pci.ran()[0], "configmaps") {
		benHold, passiveHold = second, first
	}
	close(benHold)
	h.settle(approved.ID)
	h.switchedBack()
	if st := h.status(passive.ID); st.Steps[0].State != StepRunning {
		t.Fatalf("allowlisted step = %s; want it still running as hopper switched back", st.Steps[0].State)
	}
	close(passiveHold)
	h.settle(passive.ID)
	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.Main}) {
		t.Errorf("switches = %v; want one switch for Ben's run and back", got)
	}
}
