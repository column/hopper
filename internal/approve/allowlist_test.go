package approve

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/tailnet"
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
	h := newHarness(t)
	h.setMode(tailnet.ModeAuto)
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
	time.Sleep(30 * time.Millisecond)
	if len(h.ts.switched()) != 0 || len(h.pci.ran()) != 0 {
		t.Fatalf("switched %v and ran %q; want the run held on column.com", h.ts.switched(), h.pci.ran())
	}

	h.ts.set(tailnet.PCI)
	if st := h.settle(v.ID); !slices.Equal(h.states(st), []StepState{StepSucceeded, StepSucceeded}) {
		t.Fatalf("states once Ben is on PCI = %v", h.states(st))
	}
	if !slices.Equal(decisions(h.status(v.ID)), []string{"allowlisted", "allowlisted"}) {
		t.Errorf("decisions = %q", decisions(h.status(v.ID)))
	}
	if len(h.ts.switched()) != 0 {
		t.Errorf("switches = %v; want none", h.ts.switched())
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
