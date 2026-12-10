package run

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/validate"
)

var (
	hopperRepo = Target{Repo: "column/hopper"}
	depotOrgT  = Target{Org: "zplb3wf156"}
)

func TestComposeCIBuildsTheExactArgumentList(t *testing.T) {
	tests := []struct {
		name string
		step Step
		want []string
		verb string
	}{
		{
			"gh rerun",
			Step{Tool: ToolGH, Target: hopperRepo, Args: Args{"run", "rerun", "48456711922"}},
			[]string{"gh", "run", "rerun", "48456711922", "--repo", "column/hopper"},
			"run rerun",
		},
		{
			"gh rerun of the failed jobs",
			Step{Tool: ToolGH, Target: hopperRepo, Args: Args{"run", "rerun", "48456711922", "--failed"}},
			[]string{"gh", "run", "rerun", "48456711922", "--failed", "--repo", "column/hopper"},
			"run rerun",
		},
		{
			"depot retry",
			Step{Tool: ToolDepot, Target: depotOrgT, Args: Args{"ci", "retry", "kc6x4dhxrn", "--failed", "--workflow", "k1d8btm9gw"}},
			[]string{"depot", "ci", "retry", "kc6x4dhxrn", "--failed", "--workflow", "k1d8btm9gw", "--org", "zplb3wf156"},
			"ci retry",
		},
		{
			"depot workflow show, for the run ID",
			Step{Tool: ToolDepot, Target: depotOrgT, Args: Args{"ci", "workflow", "show", "k1d8btm9gw", "--output", "json"}},
			[]string{"depot", "ci", "workflow", "show", "k1d8btm9gw", "--output", "json", "--org", "zplb3wf156"},
			"ci workflow show",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, err := composeOne(tt.step)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(cmd.Argv, tt.want) {
				t.Errorf("argv = %s\nwant   %s", FormatArgv(cmd.Argv), FormatArgv(tt.want))
			}
			if cmd.Action.String() != tt.verb {
				t.Errorf("action = %q, want %q", cmd.Action, tt.verb)
			}
		})
	}
}

func TestComposeCIRefuses(t *testing.T) {
	retry := Args{"ci", "retry", "kc6x4dhxrn", "--failed", "--workflow", "k1d8btm9gw"}
	tests := []struct {
		name string
		step Step
		site Site
		want string
	}{
		{"gh on the bastion", Step{Tool: ToolGH, Target: hopperRepo, Args: Args{"run", "rerun", "1"}}, SiteBastion, "tool gh runs only on the laptop site"},
		{"gh on pci", Step{Tool: ToolGH, Target: hopperRepo, Args: Args{"run", "rerun", "1"}}, SitePCI, "tool gh runs only on the laptop site"},
		{"depot on the bastion", Step{Tool: ToolDepot, Target: depotOrgT, Args: retry}, SiteBastion, "tool depot runs only on the laptop site"},
		{"gh with no repo", Step{Tool: ToolGH, Args: Args{"run", "rerun", "1"}}, SiteLaptop, "target.repo is required"},
		{"gh with a repo that is a flag", Step{Tool: ToolGH, Target: Target{Repo: "--repo=x/y"}, Args: Args{"run", "rerun", "1"}}, SiteLaptop, "is not a GitHub repo"},
		{"gh with a profile", Step{Tool: ToolGH, Target: Target{Repo: "column/hopper", Profile: "prod"}, Args: Args{"run", "rerun", "1"}}, SiteLaptop, "target.profile does not apply to gh"},
		{"gh api", Step{Tool: ToolGH, Target: hopperRepo, Args: Args{"api", "-X", "POST", "repos/column/hopper/actions/runs/1/rerun"}}, SiteLaptop, "gh args are [run, rerun, <run-id>]"},
		{"gh workflow run", Step{Tool: ToolGH, Target: hopperRepo, Args: Args{"workflow", "run", "deploy.yml"}}, SiteLaptop, "gh args are"},
		{"gh run cancel", Step{Tool: ToolGH, Target: hopperRepo, Args: Args{"run", "cancel", "1"}}, SiteLaptop, "gh args are"},
		{"gh rerun of a job", Step{Tool: ToolGH, Target: hopperRepo, Args: Args{"run", "rerun", "1", "--job", "2"}}, SiteLaptop, "gh args are"},
		{"gh rerun with debug", Step{Tool: ToolGH, Target: hopperRepo, Args: Args{"run", "rerun", "1", "--debug"}}, SiteLaptop, "gh args are"},
		{"gh rerun with no ID", Step{Tool: ToolGH, Target: hopperRepo, Args: Args{"run", "rerun"}}, SiteLaptop, "gh args are"},
		{"gh rerun of a flag", Step{Tool: ToolGH, Target: hopperRepo, Args: Args{"run", "rerun", "--failed"}}, SiteLaptop, "takes a numeric workflow run ID"},
		{"gh rerun of a captured ID", Step{Tool: ToolGH, Target: hopperRepo, Args: Args{"run", "rerun", "{{id}}"}}, SiteLaptop, "which no earlier step captures"},
		{"gh with nothing", Step{Tool: ToolGH, Target: hopperRepo}, SiteLaptop, "gh args are"},
		{"depot with no org", Step{Tool: ToolDepot, Args: retry}, SiteLaptop, "target.org is required"},
		{"depot with a repo", Step{Tool: ToolDepot, Target: Target{Org: "zplb3wf156", Repo: "a/b"}, Args: retry}, SiteLaptop, "target.repo does not apply to depot"},
		{"depot run", Step{Tool: ToolDepot, Target: depotOrgT, Args: Args{"ci", "run", "--workflow", "x.yml"}}, SiteLaptop, "depot args are"},
		{"depot build", Step{Tool: ToolDepot, Target: depotOrgT, Args: Args{"build", "."}}, SiteLaptop, "depot args are"},
		{"depot retry of a job", Step{Tool: ToolDepot, Target: depotOrgT, Args: Args{"ci", "retry", "kc6x4dhxrn", "--job", "brpl5w75gj"}}, SiteLaptop, "depot args are"},
		{"depot retry with no workflow", Step{Tool: ToolDepot, Target: depotOrgT, Args: Args{"ci", "retry", "kc6x4dhxrn", "--failed"}}, SiteLaptop, "depot args are"},
		{"depot retry with an extra flag", Step{Tool: ToolDepot, Target: depotOrgT, Args: append(retry, "--output", "json")}, SiteLaptop, "depot args are"},
		{"depot retry in another order", Step{Tool: ToolDepot, Target: depotOrgT, Args: Args{"ci", "retry", "kc6x4dhxrn", "--workflow", "k1d8btm9gw", "--failed"}}, SiteLaptop, "depot args are"},
		{"depot retry of a flag", Step{Tool: ToolDepot, Target: depotOrgT, Args: Args{"ci", "retry", "--job=x", "--failed", "--workflow", "k1d8btm9gw"}}, SiteLaptop, "takes a Depot run ID"},
		{"depot retry of a bad workflow", Step{Tool: ToolDepot, Target: depotOrgT, Args: Args{"ci", "retry", "kc6x4dhxrn", "--failed", "--workflow", "a b"}}, SiteLaptop, "--workflow takes a Depot workflow ID"},
		{"depot workflow show as text", Step{Tool: ToolDepot, Target: depotOrgT, Args: Args{"ci", "workflow", "show", "k1d8btm9gw"}}, SiteLaptop, "depot args are"},
		{"depot logs", Step{Tool: ToolDepot, Target: depotOrgT, Args: Args{"ci", "logs", "brpl5w75gj"}}, SiteLaptop, "depot args are"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := Request{Site: tt.site, Summary: "r", Steps: []Step{tt.step}}
			_, err := r.Compose()
			if err == nil {
				t.Fatal("composed; want it refused")
			}
			if !errors.Is(err, validate.ErrInvalid) {
				t.Errorf("err = %v; want a validation error", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %q\nwant it to contain %q", err, tt.want)
			}
		})
	}
}

// TestDepotRetryOfACapturedRun: the run ID workflow show captures is checked
// again once filled in, so a captured value cannot become a flag.
func TestDepotRetryOfACapturedRun(t *testing.T) {
	r := Request{Site: SiteLaptop, Summary: "r", Steps: []Step{
		{Tool: ToolDepot, Target: depotOrgT, Args: Args{"ci", "workflow", "show", "k1d8btm9gw", "--output", "json"}, Capture: map[string]string{"run_id": ".run.run_id"}},
		{Tool: ToolDepot, Target: depotOrgT, Args: Args{"ci", "retry", "{{run_id}}", "--failed", "--workflow", "k1d8btm9gw"}},
	}}
	if _, err := r.Compose(); err != nil {
		t.Fatal(err)
	}
	cmd, err := r.ComposeStep(1, map[string]string{"run_id": "kc6x4dhxrn"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"depot", "ci", "retry", "kc6x4dhxrn", "--failed", "--workflow", "k1d8btm9gw", "--org", "zplb3wf156"}; !slices.Equal(cmd.Argv, want) {
		t.Errorf("argv = %s", FormatArgv(cmd.Argv))
	}
	for _, bad := range []string{"--org=other", "{{run_id}}", "x y"} {
		if _, err := r.ComposeStep(1, map[string]string{"run_id": bad}); err == nil {
			t.Errorf("a captured run ID %q composed; want it refused", bad)
		}
	}
}
