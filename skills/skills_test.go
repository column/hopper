package skills_test

import (
	"io/fs"
	"strconv"
	"strings"
	"testing"

	"github.com/column/hopper/internal/workflow"
	"github.com/column/hopper/skills"
)

func read(t *testing.T, name string) string {
	t.Helper()
	data, err := fs.ReadFile(skills.FS, name+"/SKILL.md")
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return strings.Join(strings.Fields(string(data)), " ")
}

func TestEverySkillIsEmbeddedUnderItsName(t *testing.T) {
	for _, name := range []string{"hopper", "code", "review", "review-loop", "pr", "land", "plan", "retro"} {
		if body := read(t, name); !strings.HasPrefix(body, "--- name: "+name+" description: ") {
			t.Errorf("%s: frontmatter = %.80q", name, body)
		}
	}
}

func TestTheSkillsStateTheLimitsTheDaemonEnforces(t *testing.T) {
	limits := map[string][]int{
		"review":      {workflow.FeedbackLimit, workflow.ApprovalLimit},
		"review-loop": {workflow.FeedbackLimit, workflow.ApprovalLimit, workflow.ReadyNoteLimit},
	}
	for name, want := range limits {
		body := read(t, name)
		for _, limit := range want {
			if !strings.Contains(body, strconv.Itoa(limit)) {
				t.Errorf("%s does not state the limit %d", name, limit)
			}
		}
	}
}

func TestNoSkillReachesForToolsHopperReplaced(t *testing.T) {
	for _, name := range []string{"hopper", "code", "review", "review-loop", "pr", "land", "plan", "retro"} {
		body := read(t, name)
		for _, gone := range []string{"tape ", "hopper comment", "gh run rerun", "gh workflow run"} {
			if strings.Contains(body, gone) {
				t.Errorf("%s still mentions %q", name, gone)
			}
		}
	}
}

func TestTheHopperSkillSaysHowToSignLinearComments(t *testing.T) {
	body := read(t, "hopper")
	for _, want := range []string{"hopper ticket", "`linear-cli` skill", "— hopper $HOPPER_SESSION", "hopper ticket state"} {
		if !strings.Contains(body, want) {
			t.Errorf("hopper skill does not say %q", want)
		}
	}
}

func TestThePRSkillListsTheTasksImagesWithoutPushingThem(t *testing.T) {
	body := read(t, "pr")
	for _, want := range []string{"hopper images", "### Screenshots (in hopper)", "Never commit, push or upload the images"} {
		if !strings.Contains(body, want) {
			t.Errorf("pr skill does not say %q", want)
		}
	}
	if strings.Contains(body, "images publish") {
		t.Error("pr skill still publishes images")
	}
	if !strings.Contains(read(t, "hopper"), "hopper link --file") {
		t.Error("hopper skill does not say how to attach an image")
	}
}

// TestTheSkillsKeepChoresOffBen: Ben's todo is for what only he can do, and
// nothing tells an agent to hand him screenshots or restate the PR's state.
func TestTheSkillsKeepChoresOffBen(t *testing.T) {
	if hopper := read(t, "hopper"); !strings.Contains(hopper, "never a chore for Ben") {
		t.Error("hopper does not say the todo is never a chore for Ben")
	}
	pr := read(t, "pr")
	for _, chore := range []string{"Ben attaches", "brief with the PR's URL"} {
		if strings.Contains(pr, chore) {
			t.Errorf("pr still says %q", chore)
		}
	}
}

func TestTheLandSkillTellsHopperAndNeverOpensAPR(t *testing.T) {
	body := read(t, "land")
	for _, want := range []string{"hopper landed <commit>", "hopper deployed", "git rebase origin/main", "git checkout --detach origin/main",
		"hopper ask", "Do not open a pull request", "rewrite the brief first"} {
		if !strings.Contains(body, want) {
			t.Errorf("land skill does not say %q", want)
		}
	}
	if strings.Contains(body, "gh pr create") {
		t.Error("land skill opens a PR")
	}
}

func TestThePrimerIsTheHopperSkillWithoutItsFrontmatter(t *testing.T) {
	primer, err := skills.Primer()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(primer, "description:") {
		t.Errorf("primer keeps the frontmatter: %.200q", primer)
	}
	for _, want := range []string{"This is a hopper session", "# hopper", "hopper ask", "hopper brief set"} {
		if !strings.Contains(primer, want) {
			t.Errorf("primer does not say %q", want)
		}
	}
}

func TestTheSkillsPlanTerraformOnTheBastionBeforeReview(t *testing.T) {
	for _, name := range []string{"code", "pr"} {
		body := read(t, name)
		for _, want := range []string{"`terraform` run", "references/runs.md", "review-loop ready"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s skill does not say %q", name, want)
			}
		}
	}
	data, err := fs.ReadFile(skills.FS, "hopper/references/runs.md")
	if err != nil {
		t.Fatal(err)
	}
	runs := strings.Join(strings.Fields(string(data)), " ")
	for _, want := range []string{"tool: terraform", "args: [plan]", "[apply, <run ID of the plan>]", "no grant covers terraform", "raise it on `site: bastion` straight away", "256 KB"} {
		if !strings.Contains(runs, want) {
			t.Errorf("runs.md does not say %q", want)
		}
	}
}
