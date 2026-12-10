package approve

import (
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/tailnet"
)

func pciRun() run.Request {
	return run.Request{
		Site:    run.SitePCI,
		Summary: "List the PCI cluster's nodes and pods",
		Steps: []run.Step{
			{Tool: run.ToolKubectl, Target: run.Target{Context: "eks-pci-prod-west"}, Args: run.Args{"get", "nodes"}},
			{Tool: run.ToolKubectl, Target: run.Target{Context: "eks-pci-prod-west"}, Args: run.Args{"get", "pods", "-A"}},
		},
	}
}

func pciAWSRun() run.Request {
	return run.Request{
		Site:    run.SitePCI,
		Summary: "List the PCI account's clusters",
		Steps: []run.Step{
			{Tool: run.ToolAWS, Target: run.Target{Profile: "pci-prod", Region: "us-west-2"}, Args: run.Args{"eks", "list-clusters"}},
		},
	}
}

func laptopRun() run.Request {
	return run.Request{
		Site:    run.SiteLaptop,
		Summary: "List the staging cluster's nodes",
		Steps: []run.Step{
			{Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging"}, Args: run.Args{"get", "nodes"}},
		},
	}
}

func laptopAWSRun() run.Request {
	r := clustersThenNodes()
	r.Steps = r.Steps[:1]
	r.Steps[0].Capture = nil
	return r
}

func (h *harness) setMode(mode tailnet.Mode) {
	h.t.Helper()
	if _, err := h.svc.SetSwitchMode(mode); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) approve(id string) {
	h.t.Helper()
	if _, err := h.svc.Approve(h.ctx, id, h.status(id).Digest, nil); err != nil {
		h.t.Fatalf("approve %s: %v", id, err)
	}
}

func (h *harness) waitFor(what string, ok func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s; tailnet view %+v", what, h.svc.Tailnet())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (h *harness) switchedBack() {
	h.t.Helper()
	h.waitFor("the switch back", func() bool { return h.ts.on() == tailnet.Main && h.svc.Tailnet().Switched == nil })
}

func (h *harness) hasRecord() bool {
	_, err := os.Stat(h.recordPath())
	return err == nil
}

func allOn(names []tailnet.Name, want tailnet.Name) bool {
	return len(names) > 0 && !slices.ContainsFunc(names, func(n tailnet.Name) bool { return n != want })
}

func TestAPCIRunApprovedOnTheMainTailnetSwitchesRunsAndSwitchesBack(t *testing.T) {
	h := newHarness(t)
	h.setMode(tailnet.ModeAuto)
	v := h.offer(pciRun())

	shown := h.status(v.ID)
	if shown.Tailnet != tailnet.PCI || shown.Problem != "" {
		t.Fatalf("shown = tailnet %q, problem %q", shown.Tailnet, shown.Problem)
	}
	h.approve(v.ID)
	st := h.settle(v.ID)
	h.switchedBack()

	if want := []StepState{StepSucceeded, StepSucceeded}; !slices.Equal(h.states(st), want) {
		t.Fatalf("states = %v, want %v", h.states(st), want)
	}
	if got := h.pci.tailnets(); len(got) != 2 || !allOn(got, tailnet.PCI) {
		t.Errorf("steps ran on %v; want both on %s", got, tailnet.PCI)
	}
	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.Main}) {
		t.Errorf("switches = %v; want to PCI and back", got)
	}
	if got := h.ts.waited; len(got) != 1 || !slices.Equal(got[0], []string{"eks-pci-prod-west.tail95b85b.ts.net"}) {
		t.Errorf("waited for %q; want the kubectl step's cluster host", got)
	}
	if h.hasRecord() {
		t.Error("the switch record is still there after switching back")
	}
}

func TestAStepThatNeedsNoTailnetRunsWithoutASwitch(t *testing.T) {
	h := newHarness(t)
	h.setMode(tailnet.ModeAuto)
	v := h.offer(pciAWSRun())

	if shown := h.status(v.ID); shown.Tailnet != "" || shown.Problem != "" {
		t.Fatalf("shown = tailnet %q, problem %q; want no tailnet", shown.Tailnet, shown.Problem)
	}
	h.approve(v.ID)
	if st := h.settle(v.ID); st.Steps[0].State != StepSucceeded {
		t.Fatalf("states = %v", h.states(st))
	}
	if got := h.pci.tailnets(); !slices.Equal(got, []tailnet.Name{tailnet.Main}) || len(h.ts.switched()) != 0 {
		t.Errorf("ran on %v with switches %v; want it to run on column.com with none", got, h.ts.switched())
	}
}

func TestAMixedRunSwitchesOnlyForItsClusterStep(t *testing.T) {
	h := newHarness(t)
	h.setMode(tailnet.ModeAuto)
	r := pciRun()
	r.Steps[0] = pciAWSRun().Steps[0]
	v := h.offer(r)

	h.approve(v.ID)
	st := h.settle(v.ID)
	h.switchedBack()
	if want := []StepState{StepSucceeded, StepSucceeded}; !slices.Equal(h.states(st), want) {
		t.Fatalf("states = %v, want %v", h.states(st), want)
	}
	if got := h.pci.tailnets(); !slices.Equal(got, []tailnet.Name{tailnet.Main, tailnet.PCI}) {
		t.Errorf("steps ran on %v; want the aws step before the switch and the kubectl step after", got)
	}
	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.Main}) {
		t.Errorf("switches = %v", got)
	}
}

func TestNoSwitchCutsAcrossAStepThatNeedsNoTailnet(t *testing.T) {
	hold := make(chan struct{})
	h := newHarness(t, scripted{stdout: "{}", hold: hold})
	h.setMode(tailnet.ModeAuto)
	aws := h.offer(laptopAWSRun())
	pci := h.offer(pciRun())

	h.approve(aws.ID)
	<-h.site.started
	h.approve(pci.ID)
	var st RunStatus
	h.waitFor("the pci run to wait", func() bool {
		st = h.status(pci.ID)
		return st.Waiting != ""
	})
	time.Sleep(30 * time.Millisecond)
	if len(h.ts.switched()) != 0 || !strings.Contains(st.Waiting, "once the runs on column.com finish") {
		t.Fatalf("switches %v, waiting %q; want no switch while the aws step runs", h.ts.switched(), st.Waiting)
	}

	close(hold)
	h.settle(aws.ID)
	h.settle(pci.ID)
	h.switchedBack()
	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.Main}) {
		t.Errorf("switches = %v", got)
	}
}

func TestOnlyStepsThatNeedATailnetNeedTailscale(t *testing.T) {
	h := newHarness(t, scripted{stdout: "{}"})
	h.site.notReady = "Tailscale is Stopped"
	aws := h.offer(laptopAWSRun())
	kube := h.offer(laptopRun())

	h.approve(aws.ID)
	if st := h.settle(aws.ID); st.Steps[0].State != StepSucceeded {
		t.Errorf("aws run = %v; want it to run with Tailscale stopped", h.states(st))
	}
	_, err := h.svc.Approve(h.ctx, kube.ID, h.status(kube.ID).Digest, nil)
	if err == nil || !strings.Contains(err.Error(), "Tailscale is Stopped") {
		t.Errorf("approve a kubectl run with Tailscale stopped: %v", err)
	}
}

func TestAStepApprovedAloneWaitsOnlyForItsOwnCluster(t *testing.T) {
	const later = "eks-pci-sandbox-west.tail95b85b.ts.net"
	h := newHarness(t)
	h.setMode(tailnet.ModeAuto)
	h.ts.setResolves(later, false)
	r := pciRun()
	r.Steps[1].Target.Context = "eks-pci-sandbox-west"
	v := h.offer(r)

	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, []int{1}); err != nil {
		t.Fatal(err)
	}
	h.waitFor("step 1 to run", func() bool { return h.status(v.ID).Steps[0].State == StepSucceeded })
	h.switchedBack()
	if got := h.ts.waited; len(got) != 1 || !slices.Equal(got[0], []string{"eks-pci-prod-west.tail95b85b.ts.net"}) {
		t.Errorf("waited for %q; want only the approved step's cluster", got)
	}
}

func TestALeftOutStepsClusterNeedNotResolve(t *testing.T) {
	const skipped = "eks-pci-sandbox-west.tail95b85b.ts.net"
	h := newHarness(t)
	h.setMode(tailnet.ModeAuto)
	h.ts.setResolves(skipped, false)
	r := pciRun()
	r.Steps = append(r.Steps, r.Steps[0])
	r.Steps[1].Target.Context = "eks-pci-sandbox-west"
	v := h.offer(r)

	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, []int{1, 3}); err != nil {
		t.Fatal(err)
	}
	st := h.settle(v.ID)
	h.switchedBack()
	if want := []StepState{StepSucceeded, StepState(store.RunOmitted), StepSucceeded}; !slices.Equal(h.states(st), want) {
		t.Errorf("states = %v, want %v", h.states(st), want)
	}
	if got := h.ts.waited; len(got) != 1 || !slices.Equal(got[0], []string{"eks-pci-prod-west.tail95b85b.ts.net"}) {
		t.Errorf("waited for %q; want only the selected steps' cluster", got)
	}
}

func TestASwitchWaitsForBensClickWhenHopperAsks(t *testing.T) {
	h := newHarness(t)
	v := h.offer(pciRun())
	h.approve(v.ID)

	var st RunStatus
	h.waitFor("the switch to need a click", func() bool {
		st = h.status(v.ID)
		return st.Switch != nil && st.Switch.NeedsClick
	})
	if st.Switch.To != tailnet.PCI || !slices.Equal(st.Switch.Runs, []string{v.ID}) || st.Switch.DropSeconds < 10 {
		t.Errorf("pending switch = %+v", st.Switch)
	}
	if !strings.HasPrefix(st.Waiting, "waiting for _column_pci: confirm the switch") {
		t.Errorf("waiting = %q", st.Waiting)
	}
	time.Sleep(30 * time.Millisecond)
	if len(h.ts.switched()) != 0 || len(h.pci.ran()) != 0 {
		t.Fatalf("switched %v and ran %q before Ben clicked", h.ts.switched(), h.pci.ran())
	}
	if _, err := h.svc.ConfirmSwitch(tailnet.Main); err == nil {
		t.Error("confirmed a switch nothing waits for")
	}

	if _, err := h.svc.ConfirmSwitch(tailnet.PCI); err != nil {
		t.Fatal(err)
	}
	st = h.settle(v.ID)
	h.switchedBack()
	if want := []StepState{StepSucceeded, StepSucceeded}; !slices.Equal(h.states(st), want) || st.Waiting != "" {
		t.Errorf("states = %v, waiting %q", h.states(st), st.Waiting)
	}
}

func TestPCIRunsShareOneSwitch(t *testing.T) {
	holdFirst, holdSecond := make(chan struct{}), make(chan struct{})
	h := newHarness(t)
	h.pci.script = []scripted{{stdout: "{}", hold: holdFirst}, {stdout: "{}", hold: holdSecond}}
	h.setMode(tailnet.ModeAuto)
	first := h.offer(pciRun())
	second := h.offer(pciRun())

	h.approve(first.ID)
	<-h.pci.started
	h.approve(second.ID)
	<-h.pci.started
	if batch := h.svc.Tailnet().Batch; !slices.Equal(batch, []string{first.ID, second.ID}) {
		t.Fatalf("batch = %v while both runs' steps run; want both runs in it", batch)
	}
	close(holdFirst)
	close(holdSecond)
	h.settle(first.ID)
	h.settle(second.ID)
	h.switchedBack()

	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.Main}) {
		t.Errorf("switches = %v; want one switch for both runs", got)
	}
	if got := h.pci.tailnets(); len(got) != 4 || !allOn(got, tailnet.PCI) {
		t.Errorf("steps ran on %v; want all four on %s", got, tailnet.PCI)
	}
}

func TestBensOwnSwitchWins(t *testing.T) {
	h := newHarness(t, scripted{stdout: `{"clusters": []}`})
	h.setMode(tailnet.ModeAuto)
	h.ts.set(tailnet.PCI)
	onMain := h.offer(laptopRun())
	onPCI := h.offer(pciRun())
	anywhere := h.offer(laptopAWSRun())

	h.approve(onMain.ID)
	h.approve(onPCI.ID)
	h.approve(anywhere.ID)
	if st := h.settle(onPCI.ID); st.Steps[1].State != StepSucceeded {
		t.Fatalf("pci run = %v", h.states(st))
	}
	if st := h.settle(anywhere.ID); st.Steps[0].State != StepSucceeded || st.Tailnet != "" {
		t.Fatalf("the laptop's aws run = %v on tailnet %q; want it to run on any tailnet", h.states(st), st.Tailnet)
	}
	var waiting RunStatus
	h.waitFor("the laptop run to wait", func() bool {
		waiting = h.status(onMain.ID)
		return waiting.Waiting != ""
	})
	if !strings.HasPrefix(waiting.Waiting, "waiting for column.com") || waiting.Steps[0].State != StepApproved {
		t.Errorf("laptop run = %s, waiting %q", waiting.Steps[0].State, waiting.Waiting)
	}
	time.Sleep(30 * time.Millisecond)
	if len(h.ts.switched()) != 0 || len(h.site.ran()) != 1 {
		t.Fatalf("switched %v and ran %q while Ben was on PCI by choice; want only the aws step", h.ts.switched(), h.site.ran())
	}

	h.ts.set(tailnet.Main)
	if st := h.settle(onMain.ID); st.Steps[0].State != StepSucceeded {
		t.Errorf("laptop run after Ben came back = %v", h.states(st))
	}
	if got := h.site.tailnets(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.Main}) {
		t.Errorf("laptop steps ran on %v; want the aws step on PCI and the kubectl step on column.com", got)
	}
	if len(h.ts.switched()) != 0 {
		t.Errorf("switches = %v; want none", h.ts.switched())
	}
}

func TestATailnetChangeUnderABatchHoldsTheNextStep(t *testing.T) {
	hold := make(chan struct{})
	h := newHarness(t)
	h.pci.script = []scripted{{stdout: "{}", hold: hold}}
	h.setMode(tailnet.ModeAuto)
	v := h.offer(pciRun())
	h.approve(v.ID)
	<-h.pci.started

	h.ts.set(tailnet.Main)
	close(hold)
	var st RunStatus
	h.waitFor("step 2 to be held", func() bool {
		st = h.status(v.ID)
		return st.Steps[0].State == StepSucceeded && st.Switch != nil && st.Switch.NeedsClick
	})
	if st.Steps[1].State != StepApproved || !strings.HasPrefix(st.Waiting, "waiting for _column_pci") {
		t.Errorf("step 2 = %s, waiting %q; want it held, not failed", st.Steps[1].State, st.Waiting)
	}
	if h.hasRecord() || h.svc.Tailnet().Switched != nil {
		t.Error("hopper still owns a switch Ben undid")
	}
	time.Sleep(30 * time.Millisecond)
	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.PCI}) {
		t.Fatalf("switches = %v; want no switch back to PCI without a click, even in auto mode", got)
	}

	if _, err := h.svc.ConfirmSwitch(tailnet.PCI); err != nil {
		t.Fatal(err)
	}
	st = h.settle(v.ID)
	h.switchedBack()
	if want := []StepState{StepSucceeded, StepSucceeded}; !slices.Equal(h.states(st), want) {
		t.Errorf("states = %v, want %v", h.states(st), want)
	}
	if got := h.pci.tailnets(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.PCI}) {
		t.Errorf("steps ran on %v", got)
	}
}

func TestAFailedSwitchHoldsTheRunAndSaysWhy(t *testing.T) {
	h := newHarness(t)
	h.setMode(tailnet.ModeAuto)
	h.ts.mu.Lock()
	h.ts.fail = errors.New("tailscale has no logged-in account on _column_pci")
	h.ts.mu.Unlock()
	v := h.offer(pciRun())
	h.approve(v.ID)

	var view TailnetView
	h.waitFor("the failure to show", func() bool {
		view = h.svc.Tailnet()
		return view.Error != "" && view.Pending != nil && view.Pending.NeedsClick
	})
	if !strings.Contains(view.Error, "no logged-in account on _column_pci") || h.hasRecord() {
		t.Errorf("view = %+v, record kept %v", view, h.hasRecord())
	}
	if st := h.status(v.ID); st.Steps[0].State != StepApproved || len(h.pci.ran()) != 0 {
		t.Errorf("step 1 = %s, ran %q; want it held", st.Steps[0].State, h.pci.ran())
	}
}

func TestASwitchToAProfileThatNeedsALoginIsUndone(t *testing.T) {
	h := newHarness(t)
	h.setMode(tailnet.ModeAuto)
	h.ts.mu.Lock()
	h.ts.needsLogin = tailnet.PCI
	h.ts.mu.Unlock()
	v := h.offer(pciRun())
	h.approve(v.ID)

	var view TailnetView
	h.waitFor("hopper to switch back", func() bool {
		view = h.svc.Tailnet()
		return h.ts.on() == tailnet.Main && view.Pending != nil && view.Pending.NeedsClick
	})
	if !strings.Contains(view.Error, "Tailscale is NeedsLogin on _column_pci") || h.hasRecord() {
		t.Errorf("view = %+v, record kept %v", view, h.hasRecord())
	}
	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.Main}) {
		t.Errorf("switches = %v", got)
	}
	if st := h.status(v.ID); st.Steps[0].State != StepApproved || len(h.pci.ran()) != 0 {
		t.Errorf("step 1 = %s, ran %q; want it held", st.Steps[0].State, h.pci.ran())
	}
}

func TestARunWaitsForItsHostsThenHopperGivesUpAndRecovers(t *testing.T) {
	const host = "eks-pci-prod-west.tail95b85b.ts.net"
	h := newHarness(t)
	h.svc.switcher.hostWait = 50 * time.Millisecond
	h.setMode(tailnet.ModeAuto)
	h.ts.setResolves(host, false)
	v := h.offer(pciRun())
	h.approve(v.ID)

	var view TailnetView
	h.waitFor("hopper to give up and switch back", func() bool {
		view = h.svc.Tailnet()
		return h.ts.on() == tailnet.Main && view.Pending != nil && view.Pending.NeedsClick
	})
	if !strings.Contains(view.Error, host+" does not resolve yet") || h.hasRecord() {
		t.Errorf("view = %+v, record kept %v", view, h.hasRecord())
	}
	if st := h.status(v.ID); st.Steps[0].State != StepApproved || len(h.pci.ran()) != 0 {
		t.Fatalf("step 1 = %s, ran %q; want nothing started before the cluster resolved", st.Steps[0].State, h.pci.ran())
	}

	h.ts.setResolves(host, true)
	if _, err := h.svc.ConfirmSwitch(tailnet.PCI); err != nil {
		t.Fatal(err)
	}
	st := h.settle(v.ID)
	h.switchedBack()
	if want := []StepState{StepSucceeded, StepSucceeded}; !slices.Equal(h.states(st), want) {
		t.Errorf("states = %v, want %v", h.states(st), want)
	}
	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.Main, tailnet.PCI, tailnet.Main}) {
		t.Errorf("switches = %v", got)
	}
}

func TestAJoiningRunWaitsForItsOwnHosts(t *testing.T) {
	const host = "eks-pci-prod-west.tail95b85b.ts.net"
	hold := make(chan struct{})
	h := newHarness(t)
	h.pci.script = []scripted{{stdout: "{}", hold: hold}}
	h.setMode(tailnet.ModeAuto)
	sandbox := pciRun()
	sandbox.Steps = sandbox.Steps[:1]
	sandbox.Steps[0].Target.Context = "eks-pci-sandbox-west"
	first := h.offer(sandbox)
	second := h.offer(pciRun())
	h.ts.setResolves(host, false)

	h.approve(first.ID)
	<-h.pci.started
	h.approve(second.ID)
	var st RunStatus
	h.waitFor("the joining run to wait for its cluster", func() bool {
		st = h.status(second.ID)
		return strings.Contains(st.Waiting, host+" does not resolve yet")
	})
	h.ts.setResolves(host, true)
	close(hold)
	h.settle(first.ID)
	if st = h.settle(second.ID); st.Steps[1].State != StepSucceeded {
		t.Errorf("second run = %v", h.states(st))
	}
	h.switchedBack()
}

func TestASwitchThatFailsAfterTakingEffectIsStillOwned(t *testing.T) {
	h := newHarness(t)
	h.setMode(tailnet.ModeAuto)
	h.ts.mu.Lock()
	h.ts.failAfter = errors.New("tailscale switch: context deadline exceeded")
	h.ts.mu.Unlock()
	v := h.offer(pciRun())
	h.approve(v.ID)

	st := h.settle(v.ID)
	h.waitFor("the switch back", func() bool { return h.ts.on() == tailnet.Main })
	if want := []StepState{StepSucceeded, StepSucceeded}; !slices.Equal(h.states(st), want) {
		t.Errorf("states = %v, want %v", h.states(st), want)
	}
	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.Main}) || h.hasRecord() {
		t.Errorf("switches = %v, record kept %v; want hopper to own and undo the switch", got, h.hasRecord())
	}
}

func TestStartingAgainSwitchesBackFromASwitchHopperMade(t *testing.T) {
	h := newHarness(t)
	h.shutdown()
	if err := tailnet.SaveRecord(h.recordPath(), tailnet.Record{From: tailnet.Main, To: tailnet.PCI, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	h.ts.set(tailnet.PCI)

	h.svc = h.newService()
	h.start()
	h.switchedBack()
	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.Main}) || h.hasRecord() {
		t.Errorf("switches = %v, record kept %v; want one switch back and the record gone", got, h.hasRecord())
	}
}

func TestStartingAgainLeavesATailnetBenChose(t *testing.T) {
	h := newHarness(t)
	h.shutdown()
	if err := tailnet.SaveRecord(h.recordPath(), tailnet.Record{From: tailnet.Main, To: tailnet.PCI, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	h.ts.set("benjaminmarkdoyle@gmail.com")

	h.svc = h.newService()
	h.start()
	h.waitFor("the record to clear", func() bool { return !h.hasRecord() })
	if got := h.ts.switched(); len(got) != 0 {
		t.Errorf("switches = %v; want hopper to leave the tailnet Ben moved to", got)
	}
}

func TestStoppingMidBatchSwitchesBack(t *testing.T) {
	h := newHarness(t)
	h.pci.script = []scripted{{block: true}}
	h.setMode(tailnet.ModeAuto)
	v := h.offer(pciRun())
	h.approve(v.ID)
	<-h.pci.started

	h.shutdown()
	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.Main}) || h.hasRecord() {
		t.Errorf("switches = %v, record kept %v; want hopper up to switch back as it stops", got, h.hasRecord())
	}
}

func TestOnlyTheLaptopsKubectlStepsOnATailnetNeedOne(t *testing.T) {
	steps := pciRun().Steps
	steps[0] = pciAWSRun().Steps[0]
	resolved := []run.Resolved{
		{AccountID: "767828725818"},
		{Server: "https://eks-pci-prod-west.tail95b85b.ts.net"},
	}
	laptop := &fakeSite{tailnet: tailnet.PCI}
	if got := stepTailnets(laptop, steps, resolved); !slices.Equal(got, []tailnet.Name{"", tailnet.PCI}) {
		t.Errorf("on the laptop = %v; want only the kubectl step on %s", got, tailnet.PCI)
	}
	public := slices.Clone(resolved)
	public[1].Server = "https://ABCD.gr7.us-west-2.eks.amazonaws.com"
	if got := stepTailnets(laptop, steps, public); !slices.Equal(got, []tailnet.Name{"", ""}) {
		t.Errorf("a public cluster = %v; want no tailnet", got)
	}
	bastion := &fakeSite{}
	if got := stepTailnets(bastion, steps, resolved); !slices.Equal(got, []tailnet.Name{"", ""}) {
		t.Errorf("on the bastion = %v; want no tailnet, since the bastion reaches its clusters itself", got)
	}
}

func TestConcurrentModeChangesLeaveTheSavedModeInStep(t *testing.T) {
	h := newHarness(t)
	var wg sync.WaitGroup
	for i := range 20 {
		mode := tailnet.ModeAsk
		if i%2 == 0 {
			mode = tailnet.ModeAuto
		}
		wg.Go(func() {
			if _, err := h.svc.SetSwitchMode(mode); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	saved, err := tailnet.LoadMode(h.svc.switcher.settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if shown := h.svc.Tailnet().Mode; saved != shown {
		t.Errorf("saved mode %q, shown %q", saved, shown)
	}
}

func TestAClusterThatChangesMidRunFailsTheStepInsteadOfWaiting(t *testing.T) {
	hold := make(chan struct{})
	h := newHarness(t)
	h.pci.script = []scripted{{stdout: "{}", hold: hold}}
	h.setMode(tailnet.ModeAuto)
	v := h.offer(pciRun())
	h.approve(v.ID)
	<-h.pci.started

	h.pci.mu.Lock()
	h.pci.suffix = "tail3d4e4.ts.net"
	h.pci.mu.Unlock()
	close(hold)
	st := h.settle(v.ID)
	h.switchedBack()
	if st.Steps[1].State != StepState(store.RunFailed) || !strings.Contains(st.Steps[1].Summary, "no longer resolves to what was approved") {
		t.Errorf("step 2 = %s %q; want it failed because its cluster changed", st.Steps[1].State, st.Steps[1].Summary)
	}
	if got := h.ts.switched(); !slices.Equal(got, []tailnet.Name{tailnet.PCI, tailnet.Main}) {
		t.Errorf("switches = %v; want no switch for the changed cluster", got)
	}
}

func TestThePageGetsTheLatestTailnetViewLast(t *testing.T) {
	h := newHarness(t)
	h.shutdown()
	var (
		mu   sync.Mutex
		last TailnetView
	)
	w := h.svc.switcher
	w.published = func(v TailnetView) {
		mu.Lock()
		last = v
		mu.Unlock()
	}
	// publish sends only a view that changed, so start from one the page
	// has not seen: otherwise, if every racing publish reads the mode it
	// was last sent, none is sent here and last stays empty.
	w.mu.Lock()
	w.mode = map[tailnet.Mode]tailnet.Mode{tailnet.ModeAsk: tailnet.ModeAuto, tailnet.ModeAuto: tailnet.ModeAsk}[w.mode]
	w.mu.Unlock()
	w.publish()
	mu.Lock()
	seeded := last.Mode != ""
	mu.Unlock()
	if !seeded {
		t.Fatal("a publish that changed the mode sent nothing")
	}
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			w.mu.Lock()
			w.mode = []tailnet.Mode{tailnet.ModeAsk, tailnet.ModeAuto}[i%2]
			w.mu.Unlock()
			w.publish()
		})
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if want := w.view().Mode; last.Mode != want {
		t.Errorf("the page was last sent mode %q; the switcher's is %q", last.Mode, want)
	}
}

func TestARunLetsGoOfItsTailnetBeforeItEnds(t *testing.T) {
	hold := make(chan struct{})
	h := newHarness(t)
	h.pci.script = []scripted{{stdout: "{}", hold: hold}}
	h.setMode(tailnet.ModeAuto)
	r := pciRun()
	v := h.offer(r)
	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, []int{1}); err != nil {
		t.Fatal(err)
	}
	<-h.pci.started

	// With the switcher locked, an execution that lets go of its tailnet
	// only after it ends is caught between the two.
	w := h.svc.switcher
	w.mu.Lock()
	close(hold)
	heldAfterEnd := false
	for deadline := time.Now().Add(200 * time.Millisecond); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if !h.svc.mu.TryLock() {
			continue
		}
		active := h.svc.active[v.ID]
		_, holds := w.holders[v.ID]
		h.svc.mu.Unlock()
		if !active {
			heldAfterEnd = holds
			break
		}
	}
	w.mu.Unlock()
	if heldAfterEnd {
		t.Fatal("the run's execution ended while it still held the tailnet, so a new execution's hold could be let go")
	}

	st := h.settle(v.ID)
	h.switchedBack()
	if want := []StepState{StepSucceeded, StepState(store.RunOmitted)}; !slices.Equal(h.states(st), want) {
		t.Errorf("states = %v, want %v", h.states(st), want)
	}
	if got := h.pci.tailnets(); !allOn(got, tailnet.PCI) {
		t.Errorf("steps ran on %v", got)
	}
}
