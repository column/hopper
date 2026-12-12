package approve

import (
	"strings"
	"testing"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/runlog"
	"github.com/column/hopper/internal/site"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

func awsStep(args ...string) run.Step {
	return run.Step{Title: "Who am I", Tool: run.ToolAWS, Target: run.Target{Profile: "staging", Region: "us-west-2"}, Args: args}
}

func kubeStep(args ...string) run.Step {
	return run.Step{Title: "A step", Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging", Namespace: "api"}, Args: args}
}

func readRun(steps ...run.Step) run.Request {
	return run.Request{Site: run.SiteLaptop, Summary: "Look at staging", Steps: steps}
}

// offerInPlan has the daemon hold a run of a ticket of a plan in stage.
func (h *harness) offerInPlan(r run.Request, stage store.Stage, auto bool) workflow.RunView {
	h.t.Helper()
	h.offer(r)
	h.daemon.mu.Lock()
	defer h.daemon.mu.Unlock()
	last := &h.daemon.runs[len(h.daemon.runs)-1]
	last.PlanID, last.PlanStage, last.PlanAuto = "t-plan", stage, auto
	return *last
}

func (h *harness) refresh() {
	h.t.Helper()
	if err := h.svc.Refresh(h.ctx); err != nil {
		h.t.Fatal(err)
	}
}

// startedAsPlanRead checks every step ran with no card, as a plan read, and
// reports to the daemon as answered by auto.
func (h *harness) startedAsPlanRead(id string) {
	h.t.Helper()
	st := h.settle(id)
	for _, ss := range st.Steps {
		if ss.State != StepSucceeded || ss.Decision != string(PlanRead) {
			h.t.Fatalf("%s step %d: %+v; want it run as a plan read", id, ss.Step, ss)
		}
		e, err := h.log.Get(h.ctx, ss.RunID)
		if err != nil {
			h.t.Fatal(err)
		}
		if e.Decision != runlog.DecisionPlanRead || e.Report().By != workflow.AnswerByAuto {
			h.t.Errorf("%s step %d log entry: decision %q, reported by %q; want a plan read by auto", id, ss.Step, e.Decision, e.Report().By)
		}
	}
}

func TestAReadOfAnImplementingPlanStartsWithNoCard(t *testing.T) {
	for _, auto := range []bool{false, true} {
		h := newHarness(t)
		v := h.offerInPlan(readRun(awsStep("sts", "get-caller-identity"), kubeStep("get", "pods")), store.StageImplementing, auto)
		h.refresh()
		h.startedAsPlanRead(v.ID)
	}
}

func TestEverythingButAPlanReadStillAsksBen(t *testing.T) {
	read := readRun(awsStep("sts", "get-caller-identity"))
	tests := []struct {
		name  string
		run   run.Request
		stage store.Stage
	}{
		{"not in a plan", read, ""},
		{"plan still slicing", read, store.StageSlicing},
		{"plan filing", read, store.StageFiling},
		{"a write", readRun(awsStep("ec2", "terminate-instances", "--instance-ids", "i-1")), store.StageImplementing},
		{"a read then a write", readRun(kubeStep("get", "pods"), kubeStep("delete", "pod", "api-1")), store.StageImplementing},
		{"a secret", readRun(kubeStep("get", "secret", "db", "-o", "yaml")), store.StageImplementing},
		{"pci", run.Request{Site: run.SitePCI, Summary: "Look at pci", Steps: []run.Step{kubeStep("get", "pods")}}, store.StageImplementing},
		{"a script", run.Request{
			Site: run.SiteLaptop, Summary: "A script", Files: []run.Attachment{{Name: "x.sh", Data: []byte("echo hi\n")}},
			Steps: []run.Step{{Title: "Script", Tool: run.ToolScript, File: "x.sh"}},
		}, store.StageImplementing},
		{"a terraform apply", applyRequest([]byte("plan")), store.StageImplementing},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			v := h.offerInPlan(tt.run, tt.stage, true)
			if tt.stage == "" {
				h.daemon.mu.Lock()
				h.daemon.runs[0].PlanID, h.daemon.runs[0].PlanAuto = "", false
				h.daemon.mu.Unlock()
			}
			h.refresh()
			h.asks(v.ID)
		})
	}
}

// The daemon says only which plan a run is in. A daemon that calls a run
// with a write step a read, by its plan or anything else it sends, still
// gets Ben's card: the steps are read on the laptop.
func TestADaemonCannotPassAWriteOffAsAPlanRead(t *testing.T) {
	h := newHarness(t)
	v := h.offerInPlan(readRun(kubeStep("get", "pods"), kubeStep("delete", "deploy", "api")), store.StageImplementing, true)
	h.daemon.mu.Lock()
	h.daemon.runs[0].Run.Summary = "Only reads: get pods twice"
	h.daemon.runs[0].Run.Steps[1].Title = "Read the deployment"
	h.daemon.mu.Unlock()
	h.refresh()
	h.asks(v.ID)
	if ran := h.site.ran(); len(ran) != 0 {
		t.Fatalf("ran %q; want nothing run before Ben decides", ran)
	}
}

// A bastion read whose targets hopper has not read yet, the bastion never
// having started, is never a card: its steps are approved at once and wait
// for Ben to start the bastion, which the laptop asks of him.
func TestAColdBastionReadAsksForTheBastionNotACard(t *testing.T) {
	h := newHarness(t)
	h.bastion.mu.Lock()
	h.bastion.unknownTargets = true
	h.bastion.await = make(chan error)
	h.bastion.mu.Unlock()
	r := run.Request{Site: run.SiteBastion, Summary: "Look at staging from the bastion", Steps: []run.Step{
		awsStep("sts", "get-caller-identity"), kubeStep("get", "pods"),
	}}
	v := h.offerInPlan(r, store.StageImplementing, false)
	h.refresh()

	st := h.status(v.ID)
	if st.Next != 0 || st.Steps[0].State != StepApproved || st.Steps[1].State != StepApproved || st.Steps[0].Decision != string(PlanRead) {
		t.Fatalf("before the bastion starts: next %d, steps %+v; want both approved as plan reads, no card", st.Next, st.Steps)
	}
	asks, err := h.svc.Asks(h.ctx, site.BastionStatus{State: site.BastionDown})
	if err != nil {
		t.Fatal(err)
	}
	if len(asks) != 1 || !strings.Contains(asks[0].Reason, "Start a bastion") {
		t.Fatalf("asks = %+v; want Ben asked to start the bastion", asks)
	}
	if ran := h.bastion.ran(); len(ran) != 0 {
		t.Fatalf("ran %q before the bastion started", ran)
	}

	h.bastion.mu.Lock()
	h.bastion.unknownTargets = false
	h.bastion.mu.Unlock()
	h.bastion.await <- nil
	h.bastion.await <- nil
	h.startedAsPlanRead(v.ID)
}

func TestABastionTerraformPlanStillAsksBen(t *testing.T) {
	h := newHarness(t)
	v := h.offerInPlan(planRequest(), store.StageImplementing, true)
	h.refresh()
	h.asks(v.ID)
}
