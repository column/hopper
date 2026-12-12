package approve

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/run"
)

const (
	planSHA    = "0123456789abcdef0123456789abcdef01234567"
	planRunID  = "rqst_2mW0b1Vq3zU0dJ6mRk5nYc1Qe7T"
	planOutput = "Terraform will perform the following actions:\n  # terraform_data.marker will be created\nPlan: 1 to add, 0 to change, 0 to destroy."
)

func terraformTarget() run.Target {
	return run.Target{Repo: run.TerraformRepo, Ref: planSHA, Root: "terraform/scratch"}
}

func planRequest() run.Request {
	return run.Request{Site: run.SiteBastion, Summary: "Plan the scratch root", Steps: []run.Step{
		{Title: "Plan scratch", Tool: run.ToolTerraform, Target: terraformTarget(), Args: run.Args{run.TerraformPlan}},
	}}
}

func applyRequest(plan []byte) run.Request {
	sum := sha256.Sum256(plan)
	return run.Request{Site: run.SiteBastion, Summary: "Apply the scratch plan", Steps: []run.Step{{
		Title: "Apply scratch", Tool: run.ToolTerraform, Target: terraformTarget(), Args: run.Args{run.TerraformApply, planRunID},
		Plan: &run.PlanRef{Run: planRunID, Step: 1, SHA256: hex.EncodeToString(sum[:])},
	}}}
}

// devboxKeeps has the fake devbox keep the plan step's output and its plan
// file, sealed as this laptop seals it, and returns the sealed file.
func (h *harness) devboxKeeps(plan []byte, output string) []byte {
	h.t.Helper()
	sealed, err := testPlans(h.t).Seal(planRunID, 1, plan, []byte(output))
	if err != nil {
		h.t.Fatal(err)
	}
	h.daemon.mu.Lock()
	defer h.daemon.mu.Unlock()
	h.daemon.plans = map[string][]byte{planRunID: sealed}
	h.daemon.outputs = map[string][]byte{planRunID: []byte(output)}
	return sealed
}

func TestAPlanAsksBenAndKeepsItsPlanFileApartFromItsOutput(t *testing.T) {
	h := newHarness(t)
	h.bastion.mu.Lock()
	h.bastion.script = []scripted{{stdout: "PLANFILE\x00bytes", stderr: planOutput}}
	h.bastion.mu.Unlock()

	v := h.offer(planRequest())
	h.asks(v.ID)
	if ss := h.status(v.ID).Steps[0]; !ss.NeverGrantable {
		t.Errorf("plan step = %+v; a plan runs the commit's providers with admin roles, so no grant covers it", ss)
	}
	h.approve(v.ID)
	st := h.settle(v.ID)
	if st.Steps[0].State != StepSucceeded {
		t.Fatalf("plan step = %+v", st.Steps[0])
	}
	files := stepFiles(h.svc.runDir(v.ID), 1)
	plan, err := os.ReadFile(files.Plan)
	if err != nil || string(plan) != "PLANFILE\x00bytes" {
		t.Errorf("plan file = %q, %v; want the command's stdout", plan, err)
	}
	output, err := os.ReadFile(files.Output)
	if err != nil || string(output) != planOutput {
		t.Errorf("output = %q, %v; want what terraform printed, without the plan file", output, err)
	}
	if !strings.Contains(st.Steps[0].Summary, "Plan: 1 to add") {
		t.Errorf("summary = %q", st.Steps[0].Summary)
	}
}

func TestAnApplyShowsThePlanAndSendsTheBastionTheOpenedPlanBenApproved(t *testing.T) {
	h := newHarness(t)
	plan := []byte("PLANFILE\x00bytes")
	sealed := h.devboxKeeps(plan, planOutput)

	v := h.offer(applyRequest(sealed))
	h.asks(v.ID)
	ss := h.status(v.ID).Steps[0]
	if !ss.NeverGrantable || ss.Action != run.TerraformApply {
		t.Errorf("apply step = %+v; want it never grantable", ss)
	}
	if ss.Plan == nil || ss.Plan.Run != planRunID || ss.Plan.Output != planOutput || ss.Plan.Cut {
		t.Errorf("plan on the card = %+v; want %s's whole output from the devbox", ss.Plan, planRunID)
	}
	if !slices.Contains(ss.Argv, v.Run.Steps[0].Plan.SHA256) {
		t.Errorf("argv %v does not carry the sealed plan's sha256", ss.Argv)
	}

	h.approve(v.ID)
	if st := h.settle(v.ID); st.Steps[0].State != StepSucceeded {
		t.Fatalf("apply = %+v", st.Steps[0])
	}
	h.bastion.mu.Lock()
	sent := h.bastion.commands[0].Files
	h.bastion.mu.Unlock()
	if string(sent[run.PlanFile]) != string(plan) || len(sent[run.TerraformScript]) == 0 {
		t.Errorf("sent files %v; want the opened plan file beside the script", slices.Collect(maps.Keys(sent)))
	}
}

func TestAnApplyCardSaysWhenThePlansOutputWasCut(t *testing.T) {
	h := newHarness(t)
	sealed := h.devboxKeeps([]byte("p"), run.OutputCutNote(5000)+planOutput)
	v := h.offer(applyRequest(sealed))
	if p := h.status(v.ID).Steps[0].Plan; p == nil || !p.Cut {
		t.Errorf("plan on the card = %+v; want it marked cut", p)
	}
}

// wantNoApproval checks the apply's card cannot be approved, and why.
func (h *harness) wantNoApproval(id, why string) {
	h.t.Helper()
	st := h.status(id)
	if !strings.Contains(st.Problem, why) {
		h.t.Errorf("problem = %q; want %q", st.Problem, why)
	}
	if _, err := h.svc.Approve(h.ctx, id, st.Digest, nil); err == nil {
		h.t.Error("approved an apply whose plan Ben could not read")
	}
}

func TestAnApplyWithoutThePlansOutputCannotBeApproved(t *testing.T) {
	h := newHarness(t)
	sealed := h.devboxKeeps([]byte("p"), planOutput)
	h.daemon.mu.Lock()
	h.daemon.outputs = nil
	h.daemon.mu.Unlock()
	v := h.offer(applyRequest(sealed))
	h.wantNoApproval(v.ID, "no verified output of plan "+planRunID)
}

func TestAnApplyWhosePlansOutputChangedCannotBeApproved(t *testing.T) {
	h := newHarness(t)
	sealed := h.devboxKeeps([]byte("p"), planOutput)
	h.daemon.mu.Lock()
	h.daemon.outputs[planRunID] = []byte("No changes. Your infrastructure matches the configuration.")
	h.daemon.mu.Unlock()
	v := h.offer(applyRequest(sealed))
	h.wantNoApproval(v.ID, "not what the plan printed")
	if p := h.status(v.ID).Steps[0].Plan; p != nil && p.Output != "" {
		t.Errorf("the card shows %q", p.Output)
	}
}

func TestAnApplyOfAnotherPlanFileCannotBeApproved(t *testing.T) {
	h := newHarness(t)
	h.devboxKeeps([]byte("another plan"), planOutput)
	v := h.offer(applyRequest([]byte("the plan Ben read")))
	h.wantNoApproval(v.ID, "which Ben approved")
}

func TestAnApplyOfAPlanSealedForAnotherStepCannotBeApproved(t *testing.T) {
	h := newHarness(t)
	h.devboxKeeps([]byte("p"), planOutput)
	other, err := testPlans(t).Seal("rqst_another", 1, []byte("another plan"), []byte(planOutput))
	if err != nil {
		t.Fatal(err)
	}
	h.daemon.mu.Lock()
	h.daemon.plans[planRunID] = other
	h.daemon.mu.Unlock()
	v := h.offer(applyRequest(other))
	h.wantNoApproval(v.ID, "not sealed by this laptop for that step")
}

func TestAnApplyChecksThePlanFileAgainWhenItRuns(t *testing.T) {
	h := newHarness(t)
	sealed := h.devboxKeeps([]byte("the plan Ben read"), planOutput)
	r := applyRequest(sealed)
	commands, err := r.Compose()
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := h.svc.attachPlan(h.ctx, r.Steps[0], commands[0])
	if err != nil || string(cmd.Files[run.PlanFile]) != "the plan Ben read" {
		t.Fatalf("attach = %q, %v", cmd.Files[run.PlanFile], err)
	}
	h.devboxKeeps([]byte("another plan"), planOutput)
	if _, err := h.svc.attachPlan(h.ctx, r.Steps[0], commands[0]); err == nil || !strings.Contains(err.Error(), "which Ben approved") {
		t.Errorf("attach after the plan file changed: %v", err)
	}
}

func TestAnApplyTheDaemonGaveNoPlanCannotBeApproved(t *testing.T) {
	h := newHarness(t)
	r := applyRequest(nil)
	r.Steps[0].Plan = nil
	v := h.offer(r)
	if st := h.status(v.ID); !strings.Contains(st.Problem, "no plan file") {
		t.Errorf("problem = %q", st.Problem)
	}
}
