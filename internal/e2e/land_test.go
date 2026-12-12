package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
	"github.com/column/hopper/internal/testkit/fakegh"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// fakeLand is a land command like hopper's make land: it refuses a dirty
// tree or a HEAD behind origin/main, pushes HEAD's tree to main as one
// squash titled $1, records the title in log and prints the commit.
const fakeLand = `#!/bin/sh
set -eu
[ -z "$(git status --porcelain)" ] || { echo "land: uncommitted files" >&2; exit 1; }
git fetch -q origin main
base=$(git rev-parse origin/main)
git merge-base --is-ancestor "$base" HEAD || { echo "land: HEAD is not on top of origin/main" >&2; exit 1; }
sq=$(git -c user.name=lander -c user.email=lander@example.com commit-tree "HEAD^{tree}" -p "$base" -m "$1")
git push -q origin "$sq:main"
printf '%%s\n' "$1" >>%q
echo "landed $sq"
`

// landOnMain is what the coder's land skill does: commit, rebase, run the
// land command, tell hopper the commit, deploy from origin/main, write the
// brief and say it is deployed.
func landOnMain(land, deploy string) fakeagent.Rule {
	return landsWhen("Use the `land` skill for ", land, deploy)
}

func landsWhen(when, land, deploy string) fakeagent.Rule {
	return fakeagent.Rule{When: when, Steps: []fakeagent.Step{
		{Run: []string{"sh", "-c", fmt.Sprintf(`set -e
git add -A
git -c user.name=coder -c user.email=coder@example.com commit -qm "Rename x to y"
git fetch -q origin
git rebase -q origin/main
sha=$(sh %q "ENG-2: Rename x" | sed -n 's/^landed //p')
hopper landed "$sha"
git checkout -q --detach origin/main
sh %q
hopper brief set --goal "Rename x" --next "Close it" --live "x is y on main" --status "Landed and deployed"
hopper todo add "Renamed x to y" --done
hopper deployed`, land, deploy)}},
	}}
}

type landDetail struct {
	Task struct {
		Stage     string `json:"stage"`
		Step      string `json:"step"`
		LandedSHA string `json:"landed_sha"`
		Deploys   []struct {
			Attempt int    `json:"attempt"`
			Kind    string `json:"kind"`
			SHA     string `json:"sha"`
		} `json:"deploys"`
		Requests []prCard `json:"requests"`
	} `json:"task"`
}

// deployedAs reports whether the task is landed as sha, with that commit
// recorded as attempt 1's deploy.
func (d landDetail) deployedAs(sha string) bool {
	t := d.Task
	return t.Stage == "landed" && t.Step == "done" && t.LandedSHA == sha && len(t.Deploys) == 1 &&
		t.Deploys[0].Attempt == 1 && t.Deploys[0].Kind == "deploy" && t.Deploys[0].SHA == sha
}

// TestApproveLandsOnMain takes a ticket in a repo that lands on main from
// Ben's approval to closed: the coder is sent to the land skill with the
// repo's commands, lands one squash on origin's main and deploys it, the task
// goes landing, landed, deployed, and Ben's close card moves the ticket to
// Validation. No PR is opened.
func TestApproveLandsOnMain(t *testing.T) {
	parallel(t)
	linear := fakelinear.New(t)
	linear.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	linear.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Title: "Rename x", Parent: "ENG-1", Description: "Rename x to y."})
	origin := gitorigin.New(t)
	scripts := t.TempDir()
	landed, deployed := filepath.Join(scripts, "landed.log"), filepath.Join(scripts, "deployed.log")
	land, deploy := filepath.Join(scripts, "land.sh"), filepath.Join(scripts, "deploy.sh")
	if err := os.WriteFile(land, []byte(fmt.Sprintf(fakeLand, landed)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(deploy, []byte(fmt.Sprintf("#!/bin/sh\ngit rev-parse HEAD >>%q\n", deployed)), 0o755); err != nil {
		t.Fatal(err)
	}
	github := fakegh.New(t, "column/hopper")
	d := startDaemonWith(t, setup{
		rules: append([]fakeagent.Rule{landOnMain(land, deploy)}, beforePRRules()...),
		config: fmt.Sprintf(`worktrees_dir: %q
default_repo: hopper
repos:
  hopper: {path: %q, github: column/hopper, land: main, land_command: 'sh %s "{title}"', deploy_command: 'sh %s'}
linear: {poll: 250ms}
github: {poll: 250ms}
`, filepath.Join(t.TempDir(), "worktrees"), origin.Clone, land, deploy),
		args: []string{"--linear-url", linear.URL()},
		env:  []string{"LINEAR_API_KEY=lin_api_fake"},
		gh:   github,
	})

	d.hopper("parent", "track", "ENG-1")
	task := d.waitForEvent("ENG-2 becomes a task", func(e event) bool {
		return e.Type == "task.created" && e.field("ticket") == "ENG-2"
	}).Task
	before, _ := d.card(task, 1)
	d.http("POST", "/v1/requests/"+before.ID+"/answer", map[string]any{"option": 1}, nil)

	closeCard := d.prCardOf(task, "close", "")
	sha := origin.Head(origin.Bare, "refs/heads/main")
	var detail landDetail
	d.http("GET", "/v1/tasks/"+task, nil, &detail)
	if !detail.deployedAs(sha) {
		t.Errorf("task = %+v, want landed as %s and deployed", detail.Task, sha)
	}
	if got := d.readFile(landed); got != "ENG-2: Rename x\n" {
		t.Errorf("land command ran with titles %q, want the ticket's once", got)
	}
	if got := d.readFile(deployed); got != sha+"\n" {
		t.Errorf("deploy ran at %q, want origin's main %s", got, sha)
	}
	if msg := origin.Git(origin.Bare, "log", "-1", "--format=%s", "main"); msg != "ENG-2: Rename x" {
		t.Errorf("main's head is %q, want the squash", msg)
	}
	prompts := d.coderPrompts(task)
	if !slices.ContainsFunc(prompts, func(p string) bool {
		return strings.HasPrefix(p, "Use the `land` skill for Linear issue ENG-2 (Rename x).") && strings.Contains(p, `sh `+land+` "ENG-2: Rename x"`)
	}) {
		t.Errorf("the coder was not sent the land command; prompts: %q", prompts)
	}
	url := "https://github.com/column/hopper/commit/" + sha
	if !strings.HasPrefix(closeCard.Payload.Comment, "Landed on main in "+url+". Deployed.\n\nLanded and deployed") ||
		closeCard.Payload.CloseState != "Validation" {
		t.Errorf("close card = %+v", closeCard.Payload)
	}

	d.http("POST", "/v1/requests/"+closeCard.ID+"/answer", map[string]any{"option": 1}, nil)
	d.waitFor("the task closes", func() bool { return d.prDetail(task).Task.Stage == "closed" })
	if linear.State("ENG-2") != "Validation" {
		t.Errorf("ENG-2 is %s, want Validation", linear.State("ENG-2"))
	}
	if posted := linear.Posted(); len(posted) != 1 || !strings.HasPrefix(posted[0].Body, "Landed on main in "+url) {
		t.Errorf("posted = %+v, want the landed comment on ENG-2", posted)
	}
	for _, call := range github.State().Calls {
		if len(call) > 0 && call[0] == "pr" {
			t.Errorf("a repo that lands on main ran gh %q", call)
		}
	}
	if len(github.State().PRs) != 0 {
		t.Errorf("PRs = %+v, want none", github.State().PRs)
	}
}

// TestBenSaysPushToMain is Ben answering the diff card of a repo that opens
// PRs with his own words, "push it to main": that grants the diff he saw, so
// the coder lands it with the repo's land command and deploys it, and no PR
// is opened. A land of anything else is refused.
func TestBenSaysPushToMain(t *testing.T) {
	parallel(t)
	linear := fakelinear.New(t)
	linear.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	linear.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Title: "Rename x", Parent: "ENG-1", Description: "Rename x to y."})
	origin := gitorigin.New(t)
	scripts := t.TempDir()
	landed, deployed := filepath.Join(scripts, "landed.log"), filepath.Join(scripts, "deployed.log")
	land, deploy := filepath.Join(scripts, "land.sh"), filepath.Join(scripts, "deploy.sh")
	if err := os.WriteFile(land, []byte(fmt.Sprintf(fakeLand, landed)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(deploy, []byte(fmt.Sprintf("#!/bin/sh\ngit rev-parse HEAD >>%q\n", deployed)), 0o755); err != nil {
		t.Fatal(err)
	}
	github := fakegh.New(t, "column/hopper")
	d := startDaemonWith(t, setup{
		rules: append([]fakeagent.Rule{landsWhen("Ben reviewed the diff and sent comments", land, deploy)}, beforePRRules()...),
		config: fmt.Sprintf(`worktrees_dir: %q
default_repo: hopper
repos:
  hopper: {path: %q, github: column/hopper, land_command: 'sh %s "{title}"', deploy_command: 'sh %s'}
linear: {poll: 250ms}
github: {poll: 250ms}
`, filepath.Join(t.TempDir(), "worktrees"), origin.Clone, land, deploy),
		args: []string{"--linear-url", linear.URL()},
		env:  []string{"LINEAR_API_KEY=lin_api_fake"},
		gh:   github,
	})

	d.hopper("parent", "track", "ENG-1")
	task := d.waitForEvent("ENG-2 becomes a task", func(e event) bool {
		return e.Type == "task.created" && e.field("ticket") == "ENG-2"
	}).Task
	card, _ := d.card(task, 1)
	d.http("POST", "/v1/requests/"+card.ID+"/answer", map[string]any{"text": "Looks good, just push it to main."}, nil)

	closeCard := d.prCardOf(task, "close", "")
	sha := origin.Head(origin.Bare, "refs/heads/main")
	var detail landDetail
	d.http("GET", "/v1/tasks/"+task, nil, &detail)
	if !detail.deployedAs(sha) {
		t.Errorf("task = %+v, want landed as %s and deployed", detail.Task, sha)
	}
	if got := d.readFile(deployed); got != sha+"\n" {
		t.Errorf("deploy ran at %q, want origin's main %s", got, sha)
	}
	prompts := d.coderPrompts(task)
	if !slices.ContainsFunc(prompts, func(p string) bool {
		return strings.Contains(p, "just push it to main") && strings.Contains(p, `can also land on main: `+"`"+`sh `+land+` "ENG-2: Rename x"`+"`")
	}) {
		t.Errorf("Ben's words did not reach the coder with the land command; prompts: %q", prompts)
	}
	if closeCard.Payload.CloseState != "Validation" {
		t.Errorf("close card = %+v", closeCard.Payload)
	}
	for _, call := range github.State().Calls {
		if len(call) > 0 && call[0] == "pr" && len(call) > 1 && call[1] == "create" {
			t.Errorf("Ben's push to main opened a PR: gh %q", call)
		}
	}
	if len(github.State().PRs) != 0 {
		t.Errorf("PRs = %+v, want none", github.State().PRs)
	}
}
