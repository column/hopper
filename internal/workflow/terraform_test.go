package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

const scratchRoot = "terraform/scratch"

// withRunFiles gives the daemon directories for run files and docs.
func (h *harness) withRunFiles() {
	h.t.Helper()
	h.flow.runsDir = filepath.Join(h.t.TempDir(), "runs")
	h.flow.docsDir = filepath.Join(h.t.TempDir(), "docs")
}

// commitTerraform commits a change to the scratch root in the task's
// worktree and returns HEAD.
func (h *harness) commitTerraform(o *gitorigin.Origin, body string) string {
	h.t.Helper()
	h.writeTerraform(o, body)
	o.Git(o.Clone, "add", "--all")
	o.Git(o.Clone, "commit", "--quiet", "-m", "change the scratch root")
	return o.Head(o.Clone, "HEAD")
}

func (h *harness) writeTerraform(o *gitorigin.Origin, body string) {
	h.t.Helper()
	dir := filepath.Join(o.Clone, scratchRoot)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(body), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

// plan raises a terraform plan of the scratch root at ref and reports it
// ended in state, with output, keeping its files on the devbox as the laptop
// sends them.
func (h *harness) plan(ref string, state store.RunState, output string) string {
	h.t.Helper()
	return h.planRoot(ref, scratchRoot, state, output)
}

func (h *harness) planRoot(ref, root string, state store.RunState, output string) string {
	h.t.Helper()
	raised, err := h.flow.RaiseRun(h.ctx, h.sess.ID, run.Request{
		Site: run.SiteBastion, Summary: "Plan " + root,
		Steps: []run.Step{{Title: "Plan it", Tool: run.ToolTerraform, Target: run.Target{Repo: run.TerraformRepo, Ref: ref, Root: root}, Args: run.Args{run.TerraformPlan}}},
	})
	if err != nil {
		h.t.Fatalf("raise plan: %v", err)
	}
	steps, err := h.store.ListRuns(h.ctx, raised.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	h.approve(steps...)
	if _, err := h.flow.SaveRunFile(h.ctx, steps[0].ID, RunFileOutput, []byte(output)); err != nil {
		h.t.Fatalf("save output: %v", err)
	}
	if state == store.RunSucceeded {
		if _, err := h.flow.SaveRunFile(h.ctx, steps[0].ID, RunFilePlan, []byte("PLAN "+ref)); err != nil {
			h.t.Fatalf("save plan: %v", err)
		}
	}
	code := 0
	if state != store.RunSucceeded {
		code = 1
	}
	t0 := time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)
	h.report(steps[0].ID, ran(state, code, t0, time.Minute, run.Tail(output, 2048)))
	if err := h.flow.DeliverRuns(h.ctx); err != nil {
		h.t.Fatalf("deliver the plan: %v", err)
	}
	return raised.ID
}

func TestAStepsFullOutputIsKeptOnTheDevboxAndNamedInTheResult(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withRunFiles()
	raised, steps := h.raiseTwoStepRun()
	h.approve(steps...)
	full := strings.Repeat("line of output\r\n\x1b[1mbold\x1b[0m\n", 4000) + "the last line\n"
	saved, err := h.flow.SaveRunFile(h.ctx, steps[0].ID, RunFileOutput, []byte(full))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(saved.Path)
	if err != nil || string(data) != full || saved.Path != filepath.Join(h.flow.runsDir, raised.ID, "step-1.output") {
		t.Fatalf("kept %d bytes at %s, %v; want all %d byte for byte", len(data), saved.Path, err, len(full))
	}
	if _, err := h.flow.SaveRunFile(h.ctx, steps[0].ID, RunFilePlan, []byte("x")); err == nil {
		t.Error("kept a plan file for an aws step")
	}
	t0 := time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)
	h.report(steps[0].ID, ran(store.RunSucceeded, 0, t0, time.Second, run.Tail(full, 2048)))
	h.report(steps[1].ID, ran(store.RunSucceeded, 0, t0, time.Second, "nodes"))
	if err := h.flow.DeliverRuns(h.ctx); err != nil || len(h.sent) != 1 {
		t.Fatalf("sent %v, %v", h.sent, err)
	}
	if !strings.Contains(h.sent[0], "    Full output: "+saved.Path) || strings.Contains(h.sent[0], "out of your reach") {
		t.Errorf("message does not name the file:\n%s", h.sent[0])
	}
}

func TestAPCIStepsOutputIsNotKept(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withRunFiles()
	raised, err := h.flow.RaiseRun(h.ctx, h.sess.ID, run.Request{Site: run.SitePCI, Summary: "nodes", Steps: []run.Step{
		{Title: "List nodes", Tool: run.ToolKubectl, Target: run.Target{Context: "eks-pci-prod-west"}, Args: run.Args{"get", "nodes"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	steps, err := h.store.ListRuns(h.ctx, raised.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.flow.SaveRunFile(h.ctx, steps[0].ID, RunFileOutput, []byte("x"))
	wantInvalid(t, err, "stays on the laptop")
}

func TestAnApplyIsPinnedToThePlanItNames(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withRunFiles()
	sha := strings.Repeat("a", 40)
	planID := h.plan(sha, store.RunSucceeded, "Plan: 1 to add")
	apply := func(ref, planRun string) (*store.Request, error) {
		return h.flow.RaiseRun(h.ctx, h.sess.ID, run.Request{Site: run.SiteBastion, Summary: "Apply", Steps: []run.Step{{
			Title: "Apply scratch", Tool: run.ToolTerraform, Target: run.Target{Repo: run.TerraformRepo, Ref: ref, Root: scratchRoot}, Args: run.Args{run.TerraformApply, planRun},
			Plan: &run.PlanRef{Run: planRun, Step: 1, SHA256: strings.Repeat("0", 64)},
		}}})
	}
	raised, err := apply(sha, planID)
	if err != nil {
		t.Fatal(err)
	}
	v, err := h.flow.GetRun(h.ctx, raised.ID)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("PLAN " + sha))
	want := hex.EncodeToString(sum[:])
	if p := v.Run.Steps[0].Plan; p == nil || p.Run != planID || p.Step != 1 || p.SHA256 != want {
		t.Errorf("plan = %+v; want %s step 1 at %s, not the agent's", p, planID, want)
	}
	if argv := v.Steps[0].Argv; argv[len(argv)-1] != want {
		t.Errorf("argv = %v; want the plan's sha256 last", argv)
	}

	_, err = apply(strings.Repeat("b", 40), planID)
	wantInvalid(t, err, "the apply's target must be the same repo, ref and root")
	failed := h.plan(strings.Repeat("c", 40), store.RunFailed, "Error: nope")
	_, err = apply(strings.Repeat("c", 40), failed)
	wantInvalid(t, err, "is failed, not succeeded")
	_, err = apply(sha, "rqst_2mW0b1Vq3zU0dJ6mRk5nYc1Qe7T")
	wantInvalid(t, err, "there is no run")
}

// inTerraformReview has the coder answering round 1's feedback on a
// committed change to the scratch root, and returns the worktree.
func (h *harness) inTerraformReview() *gitorigin.Origin {
	h.t.Helper()
	h.withRunFiles()
	o := h.inWorktree()
	rev := h.inAgentReview()
	h.feedback(rev, "Tighten the rule.")
	return o
}

func TestReadyIsRefusedUntilAPlanOfHEADSucceeded(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.inTerraformReview()
	first := h.commitTerraform(o, `resource "terraform_data" "marker" {}`)

	_, err := h.flow.Ready(h.ctx, h.sess.ID, "tightened")
	wantInvalid(t, err, "no successful terraform plan of HEAD "+first[:12]+" covers "+scratchRoot+"/main.tf")

	h.plan(first, store.RunFailed, "Error: bad")
	_, err = h.flow.Ready(h.ctx, h.sess.ID, "tightened")
	wantInvalid(t, err, "no successful terraform plan of HEAD")

	h.planRoot(first, "terraform/other", store.RunSucceeded, "No changes.")
	_, err = h.flow.Ready(h.ctx, h.sess.ID, "tightened")
	wantInvalid(t, err, "covers "+scratchRoot+"/main.tf")

	h.plan(first, store.RunSucceeded, "Plan: 1 to add, 0 to change, 0 to destroy.")
	head := h.commitTerraform(o, `resource "terraform_data" "marker" { input = 2 }`)
	_, err = h.flow.Ready(h.ctx, h.sess.ID, "tightened")
	wantInvalid(t, err, "no successful terraform plan of HEAD "+head[:12])

	h.writeTerraform(o, `resource "terraform_data" "marker" { input = 3 }`)
	_, err = h.flow.Ready(h.ctx, h.sess.ID, "tightened")
	wantInvalid(t, err, "Your terraform changes are not all committed ("+scratchRoot+"/main.tf)")
	o.Git(o.Clone, "checkout", "--", ".")

	planID := h.plan(head, store.RunSucceeded, "Plan: 1 to add, 1 to change, 0 to destroy.")
	if _, err := h.flow.Ready(h.ctx, h.sess.ID, "tightened"); err != nil {
		t.Fatalf("ready with a plan of HEAD: %v", err)
	}
	h.coderTurn()
	pending := h.pending(store.SessionRoleReview)
	if len(pending) != 1 || pending[0].Kind != MessageLoopRereview {
		t.Fatalf("reviewer messages = %+v", pending)
	}
	for _, want := range []string{
		"These plans of HEAD " + head[:12],
		"Run " + planID + " planned " + scratchRoot + ".",
		filepath.Join(h.flow.runsDir, planID, "step-1.output"),
		"Plan: 1 to add, 1 to change, 0 to destroy.",
	} {
		if !strings.Contains(pending[0].Body, want) {
			t.Errorf("the reviewer's prompt lacks %q:\n%s", want, pending[0].Body)
		}
	}
}

func TestAChangeWithNoTerraformNeedsNoPlan(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withRunFiles()
	o := h.inWorktree()
	rev := h.inAgentReview()
	h.feedback(rev, "Rename x.")
	h.change(o)
	if _, err := h.flow.Ready(h.ctx, h.sess.ID, "renamed"); err != nil {
		t.Errorf("ready: %v", err)
	}
}

func TestAModuleChangeNeedsAPlanOfARootThatLoadsIt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.inTerraformReview()
	o.Commit("main", "a root that loads the waf module through another", map[string]string{
		"terraform/prodv2/main.tf":       `module "edge" { source = "../modules/edge" }`,
		"terraform/modules/edge/main.tf": "module \"waf\" {\n  source = \"../waf\"\n}\n",
		"terraform/modules/waf/main.tf":  `variable "x" {}`,
		"terraform/other/main.tf":        "/*\nmodule \"waf\" {\n  source = \"../modules/waf\"\n}\n*/\nresource \"terraform_data\" \"y\" {}\n",
	})
	o.Git(o.Clone, "fetch", "--quiet", "origin")
	o.Git(o.Clone, "merge", "--quiet", "--no-edit", "origin/main")
	if err := os.WriteFile(filepath.Join(o.Clone, "terraform/modules/waf/main.tf"), []byte(`variable "x" { default = 1 }`), 0o644); err != nil {
		t.Fatal(err)
	}
	o.Git(o.Clone, "commit", "--quiet", "-am", "change the waf module")
	head := o.Head(o.Clone, "HEAD")

	_, err := h.flow.Ready(h.ctx, h.sess.ID, "changed the module")
	wantInvalid(t, err, "for a module, a root that loads it")
	// other names the module only in a comment, so its plan never read it.
	h.planRoot(head, "terraform/other", store.RunSucceeded, "No changes.")
	_, err = h.flow.Ready(h.ctx, h.sess.ID, "changed the module")
	wantInvalid(t, err, "covers terraform/modules/waf/main.tf")

	planID := h.planRoot(head, "terraform/prodv2", store.RunSucceeded, "Plan: 0 to add, 1 to change, 0 to destroy.")
	if _, err := h.flow.Ready(h.ctx, h.sess.ID, "changed the module"); err != nil {
		t.Fatalf("ready with a plan of a root that loads it: %v", err)
	}
	h.coderTurn()
	pending := h.pending(store.SessionRoleReview)
	if len(pending) != 1 || !strings.Contains(pending[0].Body, "Run "+planID+" planned terraform/prodv2.") || strings.Contains(pending[0].Body, "terraform/other") {
		t.Errorf("reviewer messages = %+v; want only the plan that covers the change", pending)
	}
}

func TestATerraformChangeWithNoPlanStaysOutOfReview(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withRunFiles()
	o := h.inWorktree()
	h.commitTerraform(o, `resource "terraform_data" "marker" {}`)
	h.ready(h.sess.ID)
	h.coderTurn()

	if stage := h.stage(); stage != store.StageCoding {
		t.Errorf("stage = %s; want coding until it is planned", stage)
	}
	coder := h.pending(store.SessionRoleMain)
	if len(coder) != 1 || coder[0].Kind != MessageTerraformPlan || !strings.Contains(coder[0].Body, "no successful terraform plan of HEAD") {
		t.Fatalf("coder messages = %+v", coder)
	}

	for range 2 {
		h.coderTurn()
		if stage := h.stage(); stage != store.StageCoding {
			t.Fatalf("stage = %s; a turn end without a plan never goes to review", stage)
		}
	}
	if reviewer := h.pending(store.SessionRoleReview); len(reviewer) != 0 {
		t.Errorf("reviewer messages = %+v", reviewer)
	}
	if coder := h.pending(store.SessionRoleMain); len(coder) != 0 {
		t.Errorf("coder messages = %+v; want the problem told once", coder)
	}
	open := h.open()
	if len(open) != 1 {
		t.Fatalf("open = %+v; want one question for Ben", open)
	}
	if q := payloadOf[request.Question](t, open[0]); !strings.Contains(q.Text, "no plan of HEAD") {
		t.Errorf("question = %+v", q)
	}
}

func TestBensCardShowsThePlanOfHEAD(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withRunFiles()
	o := h.inWorktree()
	head := h.commitTerraform(o, `resource "terraform_data" "marker" {}`)
	planID := h.plan(head, store.RunSucceeded, "# terraform_data.marker will be created\nPlan: 1 to add, 0 to change, 0 to destroy.")
	rev := h.inAgentReview()
	if _, err := h.flow.Approve(h.ctx, rev.ID, "The marker is fine."); err != nil {
		t.Fatalf("approve: %v", err)
	}
	open := h.open()
	if len(open) != 1 {
		t.Fatalf("open = %+v", open)
	}
	r := payloadOf[request.Review](t, open[0])
	if len(r.Items) != 2 || r.Items[1].Kind != request.ItemDoc || r.Items[1].Title != "Terraform plan of "+scratchRoot {
		t.Fatalf("items = %+v; want the diff, then the plan", r.Items)
	}
	doc, err := h.store.GetDoc(h.ctx, r.Items[1].DocID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(doc.Path)
	if err != nil || !strings.Contains(string(data), "Plan: 1 to add") || !strings.Contains(string(data), planID) {
		t.Errorf("plan doc = %q, %v", data, err)
	}
}
