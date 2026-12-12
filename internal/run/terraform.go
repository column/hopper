package run

import (
	_ "embed"
	"regexp"

	"github.com/column/hopper/internal/ids"
	"github.com/column/hopper/internal/validate"
)

const (
	TerraformPlan  = "plan"
	TerraformApply = "apply"
	// TerraformRepo is the one repo the bastion clones.
	TerraformRepo = "column/column"
	// TerraformScript and PlanFile are the names the step's script and an
	// apply's plan file have in the directory the bastion runs it in.
	TerraformScript = "hopper-terraform.sh"
	PlanFile        = "plan.tfplan"
	// MaxPlanBytes bounds a saved plan file, which holds the root's state.
	MaxPlanBytes = 64 << 20
)

//go:embed terraform.sh
var terraformScript []byte

var (
	commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
	// Each part of a root starts with a letter, digit or _, so none is ..
	rootPattern   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(/[A-Za-z0-9_][A-Za-z0-9_.-]*)*$`)
	sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

const terraformShape = "terraform args are [plan], or [apply, <the ID of the run that planned it>]"

// PlanRef is the saved plan a terraform apply step applies: the step of an
// earlier run that planned it, and the plan file's sha256.
type PlanRef struct {
	Run    string `json:"run"`
	Step   int    `json:"step"`
	SHA256 string `json:"sha256"`
}

// TerraformMode is plan or apply for a terraform step, and empty for any
// other.
func (s Step) TerraformMode() string {
	if s.Tool != ToolTerraform || len(s.Args) == 0 {
		return ""
	}
	return s.Args[0]
}

// PlanRun is the run an apply step names as its plan, or empty.
func (s Step) PlanRun() string {
	if s.TerraformMode() != TerraformApply || len(s.Args) != 2 {
		return ""
	}
	return s.Args[1]
}

// composeTerraform runs hopper's terraform script on the bastion, which
// checks out the pushed commit and runs terraform in the root. The plan's
// sha256 is in an apply's arguments, so Ben's approval binds that plan file.
// noProfile is the script's profile argument when the step names none: the
// bastion's default credentials, or the profile the root's backend names.
const noProfile = "-"

func (s Step) composeTerraform(site Site) (Command, error) {
	if site != SiteBastion {
		return Command{}, validate.Errorf("terraform steps run only on the bastion, which clones %s and can read its state", TerraformRepo)
	}
	if err := s.onlyFields("target", "args"); err != nil {
		return Command{}, err
	}
	if len(s.Capture) > 0 {
		return Command{}, validate.Errorf("a terraform step captures nothing; its output is saved on the devbox")
	}
	t := s.Target
	if err := requireEmpty(ToolTerraform, map[string]string{"region": t.Region, "context": t.Context, "namespace": t.Namespace, "org": t.Org}); err != nil {
		return Command{}, err
	}
	profile := noProfile
	if t.Profile != "" {
		if err := checkTargetValue("profile", t.Profile, profilePattern, 128, "an AWS profile name, set as AWS_PROFILE for a root whose backend names none"); err != nil {
			return Command{}, err
		}
		profile = t.Profile
	}
	if t.Repo != TerraformRepo {
		return Command{}, validate.Errorf("target.repo must be %s, the only repo the bastion clones", TerraformRepo)
	}
	if err := checkTargetValue("ref", t.Ref, commitPattern, 40, "a full 40-character commit SHA; push the commit, then give its SHA"); err != nil {
		return Command{}, err
	}
	if err := checkTargetValue("root", t.Root, rootPattern, 200, "a directory in the repo, such as terraform/prodv2"); err != nil {
		return Command{}, err
	}
	argv := []string{"bash", TerraformScript}
	switch {
	case len(s.Args) == 1 && s.Args[0] == TerraformPlan:
		argv = append(argv, TerraformPlan, t.Ref, t.Root, profile)
	case len(s.Args) == 2 && s.Args[0] == TerraformApply:
		if ids.Kind(s.Args[1]) != ids.Request {
			return Command{}, validate.Errorf("terraform apply takes the ID of the run that planned it, such as %s_..., not %q", ids.Request, s.Args[1])
		}
		argv = append(argv, TerraformApply, t.Ref, t.Root, profile)
		if s.Plan != nil {
			if !sha256Pattern.MatchString(s.Plan.SHA256) {
				return Command{}, validate.Errorf("the plan's sha256 %q is not one", s.Plan.SHA256)
			}
			argv = append(argv, s.Plan.SHA256)
		}
	default:
		return Command{}, validate.Errorf("%s", terraformShape)
	}
	return Command{
		Tool:   ToolTerraform,
		Argv:   argv,
		Action: Action{Verb: s.Args[0]},
		Files:  map[string][]byte{TerraformScript: terraformScript},
	}, nil
}
