package run

import (
	"slices"
	"strings"
	"testing"
)

const testSHA = "0123456789abcdef0123456789abcdef01234567"

func terraformStep(args ...string) Step {
	return Step{
		Tool:   ToolTerraform,
		Target: Target{Repo: TerraformRepo, Ref: testSHA, Root: "terraform/scratch"},
		Args:   args,
	}
}

func terraformRun(steps ...Step) Request {
	return Request{Site: SiteBastion, Summary: "Plan the scratch root", Steps: steps}
}

func TestATerraformPlanRunsHoppersScriptOnTheBastion(t *testing.T) {
	r := terraformRun(terraformStep(TerraformPlan))
	commands, err := r.Compose()
	if err != nil {
		t.Fatal(err)
	}
	c := commands[0]
	want := []string{"bash", TerraformScript, TerraformPlan, testSHA, "terraform/scratch", "-"}
	if !slices.Equal(c.Argv, want) || c.Tool != ToolTerraform || c.Action.Verb != TerraformPlan {
		t.Fatalf("command = %+v; want argv %v", c, want)
	}
	script := string(c.Files[TerraformScript])
	for _, line := range []string{"terraform plan -lock=false", `cat "$work/plan.tfplan" >&3`, "worktree add"} {
		if !strings.Contains(script, line) {
			t.Errorf("the script does not hold %q", line)
		}
	}
	if r.Steps[0].Grantable() {
		t.Error("a plan runs the commit's providers with admin roles, so no grant can cover it")
	}
}

func TestATerraformApplyCarriesItsPlansDigest(t *testing.T) {
	step := terraformStep(TerraformApply, "rqst_2mW0b1Vq3zU0dJ6mRk5nYc1Qe7T")
	step.Plan = &PlanRef{Run: step.Args[1], Step: 1, SHA256: strings.Repeat("ab", 32)}
	r := terraformRun(step)
	commands, err := r.Compose()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"bash", TerraformScript, TerraformApply, testSHA, "terraform/scratch", "-", strings.Repeat("ab", 32)}
	if !slices.Equal(commands[0].Argv, want) {
		t.Errorf("argv = %v; want %v", commands[0].Argv, want)
	}
	if step.Grantable() {
		t.Error("an apply is grantable; every apply is Ben's")
	}
	if step.PlanRun() != step.Args[1] {
		t.Errorf("PlanRun = %q", step.PlanRun())
	}
}

func TestTerraformStepsRefuseWhatTheyCannotRun(t *testing.T) {
	tests := []struct {
		name   string
		site   Site
		change func(*Step)
		want   string
	}{
		{"laptop", SiteLaptop, func(*Step) {}, "terraform steps run only on the bastion"},
		{"another repo", SiteBastion, func(s *Step) { s.Target.Repo = "column/hopper" }, "target.repo must be column/column"},
		{"a branch", SiteBastion, func(s *Step) { s.Target.Ref = "main" }, "a full 40-character commit SHA"},
		{"no root", SiteBastion, func(s *Step) { s.Target.Root = "" }, "target.root is required"},
		{"a root out of the repo", SiteBastion, func(s *Step) { s.Target.Root = "terraform/../../etc" }, "is not a directory in the repo"},
		{"an absolute root", SiteBastion, func(s *Step) { s.Target.Root = "/etc" }, "is not a directory in the repo"},
		{"a bad profile", SiteBastion, func(s *Step) { s.Target.Profile = "-prod" }, "target.profile"},
		{"destroy", SiteBastion, func(s *Step) { s.Args = Args{"destroy"} }, terraformShape},
		{"plan flags", SiteBastion, func(s *Step) { s.Args = Args{"plan", "-target=x"} }, terraformShape},
		{"apply of nothing", SiteBastion, func(s *Step) { s.Args = Args{"apply"} }, terraformShape},
		{"apply of a file", SiteBastion, func(s *Step) { s.Args = Args{"apply", "plan.tfplan"} }, "takes the ID of the run that planned it"},
		{"a capture", SiteBastion, func(s *Step) { s.Capture = map[string]string{"x": ".x"} }, "captures nothing"},
		{"a bad plan digest", SiteBastion, func(s *Step) {
			s.Args = Args{"apply", "rqst_2mW0b1Vq3zU0dJ6mRk5nYc1Qe7T"}
			s.Plan = &PlanRef{SHA256: "nope"}
		}, "is not one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			step := terraformStep(TerraformPlan)
			tt.change(&step)
			r := terraformRun(step)
			r.Site = tt.site
			_, err := r.Compose()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v; want %q", err, tt.want)
			}
		})
	}
}

func TestARunFileCannotSetThePlan(t *testing.T) {
	r, err := Parse([]byte(`site: bastion
summary: apply
steps:
  - tool: terraform
    target: {repo: column/column, ref: ` + testSHA + `, root: terraform/scratch}
    args: [apply, rqst_2mW0b1Vq3zU0dJ6mRk5nYc1Qe7T]
    plan: {run: x, step: 1, sha256: y}
`))
	if err == nil {
		t.Fatalf("parsed %+v; want plan refused", r.Steps[0].Plan)
	}
}

func TestNoGrantCoversTerraform(t *testing.T) {
	for _, verb := range []string{TerraformPlan, TerraformApply} {
		g := Grant{
			Scope:    Scope{Site: SiteBastion, Tool: ToolTerraform, Verbs: []string{verb}},
			Duration: "1h",
			Reason:   "Plan the WAF roots as I change them",
		}
		checkGrantErr(t, g.Validate(), "Ben approves every plan and apply")
	}
}

func TestATerraformStepRunsAsItsProfile(t *testing.T) {
	step := terraformStep(TerraformPlan)
	step.Target.Profile = "prod"
	r := terraformRun(step)
	commands, err := r.Compose()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bash", TerraformScript, TerraformPlan, testSHA, "terraform/scratch", "prod"}; !slices.Equal(commands[0].Argv, want) {
		t.Errorf("argv = %v; want %v", commands[0].Argv, want)
	}
}
