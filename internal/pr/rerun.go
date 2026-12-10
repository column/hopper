package pr

import (
	"net/url"
	"regexp"
	"strings"
)

// Rerunner is the CLI that reruns a check, read from the app that ran it.
type Rerunner string

const (
	// RerunGH is GitHub Actions: gh run rerun <run-id> --failed.
	RerunGH Rerunner = "gh"
	// RerunDepot is Depot CI, which gh run rerun does not reach:
	// depot ci retry <run-id> --failed --workflow <workflow-id>.
	RerunDepot Rerunner = "depot"
)

// Rerun is how to rerun one failing check from the laptop. For GitHub
// Actions, Run is the workflow run. For Depot, Org and Workflow come from the
// check's link; the run ID is looked up on the laptop.
type Rerun struct {
	Tool     Rerunner
	Run      string
	Org      string
	Workflow string
}

var (
	actionsRun = regexp.MustCompile(`^/[^/]+/[^/]+/actions/runs/([0-9]{1,20})(/|$)`)
	depotRun   = regexp.MustCompile(`^/orgs/([a-z0-9]{1,40})/workflows/([a-z0-9]{1,40})/?$`)
)

// RerunOf reads how to rerun a check from the app that ran it and its link,
// or false when hopper cannot rerun it.
func RerunOf(app, link string) (Rerun, bool) {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" {
		return Rerun{}, false
	}
	switch {
	case app == "github-actions" && u.Host == "github.com":
		if m := actionsRun.FindStringSubmatch(u.Path); m != nil {
			return Rerun{Tool: RerunGH, Run: m[1]}, true
		}
	case strings.HasPrefix(app, "depot") && u.Host == "depot.dev":
		if m := depotRun.FindStringSubmatch(u.Path); m != nil {
			return Rerun{Tool: RerunDepot, Org: m[1], Workflow: m[2]}, true
		}
	}
	return Rerun{}, false
}

// Reruns are the distinct reruns that cover checks, in order, and the names
// of the checks none covers.
func Reruns(checks []Check) (reruns []Rerun, left []string) {
	seen := map[Rerun]bool{}
	for _, c := range checks {
		r, ok := RerunOf(c.App, c.URL)
		if !ok {
			left = append(left, c.Name)
			continue
		}
		if !seen[r] {
			seen[r] = true
			reruns = append(reruns, r)
		}
	}
	return reruns, left
}

func (r Rerun) String() string {
	if r.Tool == RerunGH {
		return "GitHub Actions run " + r.Run
	}
	return "Depot workflow " + r.Workflow
}

// Steps is how many run steps the rerun takes: Depot finds the run first.
func (r Rerun) Steps() int {
	if r.Tool == RerunDepot {
		return 2
	}
	return 1
}
