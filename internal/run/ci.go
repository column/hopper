package run

import (
	"regexp"
	"slices"

	"github.com/column/hopper/internal/validate"
)

// gh and depot rerun CI on the laptop, which holds Ben's GitHub and Depot
// logins: the box's token has no Actions write. Each takes exactly the
// argument lists below and nothing else, so neither can do more than rerun
// a check.
var (
	repoPattern   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	ghRunID       = regexp.MustCompile(`^[0-9]{1,20}$`)
	depotID       = regexp.MustCompile(`^[a-z0-9]{1,40}$`)
	depotOrg      = regexp.MustCompile(`^[a-z0-9]{1,40}$`)
	placeholderID = regexp.MustCompile(`^\{\{[a-z_][a-z0-9_]*\}\}$`)
)

const (
	ghShape    = "gh args are [run, rerun, <run-id>] with an optional --failed"
	depotShape = "depot args are [ci, retry, <run-id>, --failed, --workflow, <workflow-id>], " +
		"or [ci, workflow, show, <workflow-id>, --output, json] to find the run ID"
)

var ghTargetFlags = map[string]string{"repo": "which comes from target.repo"}

var depotTargetFlags = map[string]string{
	"org":   "which comes from target.org",
	"token": "which would run as another Depot login",
}

func composeGH(t Target, args Args) (Command, error) {
	if err := requireEmpty(ToolGH, map[string]string{"profile": t.Profile, "region": t.Region, "context": t.Context, "namespace": t.Namespace, "org": t.Org, "ref": t.Ref, "root": t.Root}); err != nil {
		return Command{}, err
	}
	if err := checkTargetValue("repo", t.Repo, repoPattern, 200, "a GitHub repo like owner/name"); err != nil {
		return Command{}, err
	}
	if err := checkCIFlags(args, ghTargetFlags, map[rune]string{'R': "repo"}); err != nil {
		return Command{}, err
	}
	failed := len(args) == 4 && args[3] == "--failed"
	if !(len(args) == 3 || failed) || args[0] != "run" || args[1] != "rerun" {
		return Command{}, validate.Errorf("%s; anything else is refused", ghShape)
	}
	if !ghRunID.MatchString(args[2]) {
		return Command{}, validate.Errorf("gh run rerun takes a numeric workflow run ID, not %q", args[2])
	}
	argv := []string{"gh", "run", "rerun", args[2]}
	if failed {
		argv = append(argv, "--failed")
	}
	argv = append(argv, "--repo", t.Repo)
	return Command{Tool: ToolGH, Argv: argv, Action: Action{Verb: "run rerun"}}, nil
}

func composeDepot(t Target, args Args) (Command, error) {
	if err := requireEmpty(ToolDepot, map[string]string{"profile": t.Profile, "region": t.Region, "context": t.Context, "namespace": t.Namespace, "repo": t.Repo, "ref": t.Ref, "root": t.Root}); err != nil {
		return Command{}, err
	}
	if err := checkTargetValue("org", t.Org, depotOrg, 40, "a Depot organization ID"); err != nil {
		return Command{}, err
	}
	if err := checkCIFlags(args, depotTargetFlags, nil); err != nil {
		return Command{}, err
	}
	switch {
	case len(args) == 6 && args[0] == "ci" && args[1] == "retry" && args[3] == "--failed" && args[4] == "--workflow":
		run, workflow := args[2], args[5]
		if !depotID.MatchString(run) && !placeholderID.MatchString(run) {
			return Command{}, validate.Errorf("depot ci retry takes a Depot run ID or a {{capture}} of one, not %q", run)
		}
		if !depotID.MatchString(workflow) {
			return Command{}, validate.Errorf("--workflow takes a Depot workflow ID, not %q", workflow)
		}
		argv := []string{"depot", "ci", "retry", run, "--failed", "--workflow", workflow, "--org", t.Org}
		return Command{Tool: ToolDepot, Argv: argv, Action: Action{Verb: "ci retry"}}, nil
	case len(args) == 6 && slices.Equal(args[:3], []string{"ci", "workflow", "show"}) && args[4] == "--output" && args[5] == "json":
		if !depotID.MatchString(args[3]) {
			return Command{}, validate.Errorf("depot ci workflow show takes a Depot workflow ID, not %q", args[3])
		}
		argv := []string{"depot", "ci", "workflow", "show", args[3], "--output", "json", "--org", t.Org}
		return Command{Tool: ToolDepot, Argv: argv, Action: Action{Verb: "ci workflow show"}}, nil
	}
	return Command{}, validate.Errorf("%s; anything else is refused", depotShape)
}

// checkCIFlags refuses a flag that sets what the target sets, in any of the
// forms the CLIs accept, so the refusal names it instead of only the shape.
func checkCIFlags(args Args, long map[string]string, short map[rune]string) error {
	for i, arg := range args {
		if name, ok := longFlagName(arg); ok {
			if why, refused := long[name]; refused {
				return argError(i, arg, "sets --%s, %s", name, why)
			}
			continue
		}
		if len(arg) < 2 || arg[0] != '-' || arg[1] == '-' {
			continue
		}
		for _, c := range arg[1:] {
			if name, refused := short[c]; refused {
				return argError(i, arg, "sets -%c (--%s), %s", c, name, long[name])
			}
		}
	}
	return nil
}
