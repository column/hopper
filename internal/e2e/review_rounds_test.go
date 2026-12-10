package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// reviewRoundsRules script a coder that shows Ben its plan, and answers his
// comments one thread per turn: the second reply only comes once hopper
// blocks the turn for it.
func reviewRoundsRules() []fakeagent.Rule {
	brief := fakeagent.Step{Hopper: []string{"brief", "set", "--goal", "Rename x", "--status", "Renamed x to y", "--todo", "Open the PR"}}
	rules := []fakeagent.Rule{
		{When: "Implement ", Steps: []fakeagent.Step{
			{Write: &fakeagent.Write{Path: "feature.txt", Text: "x\n"}},
			{Write: &fakeagent.Write{Path: "../plan.md", Text: "# Plan\n\nRename x to y.\n"}},
			{Hopper: []string{"show", "../plan.md", "--title", "Plan"}},
			brief,
		}},
		{When: "Ben reviewed your work (round 1)", Steps: []fakeagent.Step{
			{Write: &fakeagent.Write{Path: "feature.txt", Text: "z\n"}},
			{Hopper: []string{"thread", "reply", "{{comment1}}", "Renamed it to z."}},
			brief,
		}},
		{When: "Ben's threads ", Steps: []fakeagent.Step{
			{Hopper: []string{"thread", "reply", "{{comment1}}", "The plan still holds."}},
		}},
	}
	return append(rules, beforePRRules()...)
}

type thread struct {
	ID       string `json:"id"`
	DocID    string `json:"doc_id"`
	Round    int    `json:"round"`
	Comments []struct {
		Author string `json:"author"`
		State  string `json:"state"`
		Body   string `json:"body"`
	} `json:"comments"`
}

// TestReviewRounds: the coder shows Ben a plan; Ben drafts a comment on the
// diff and one on the plan and sends them on his card. The coder's turn ends
// with one thread unanswered, so hopper blocks it once; after both replies
// the next round is raised with a new snapshot, and approving it queues the
// pr skill.
func TestReviewRounds(t *testing.T) {
	parallel(t)
	origin := gitorigin.New(t)
	worktrees := filepath.Join(t.TempDir(), "worktrees")
	d := startDaemonWith(t, setup{rules: reviewRoundsRules(), config: fmt.Sprintf(`worktrees_dir: %q
default_repo: hopper
repos:
  hopper: {path: %q}
`, worktrees, origin.Clone)})

	task := d.queueTask("e2e: review rounds")
	card, first := d.card(task, 1)
	if !strings.Contains(first, "+y") {
		t.Fatalf("round 1 diff:\n%s", first)
	}
	var diffDoc, plan string
	for _, doc := range d.detail(task).Docs {
		switch doc.Kind {
		case "markdown":
			plan = doc.ID
		case "diff":
			diffDoc = doc.ID
		}
	}
	if plan == "" || d.raw("/v1/docs/"+plan+"/raw") != "# Plan\n\nRename x to y.\n" {
		t.Fatalf("docs = %+v, want the shown plan", d.detail(task).Docs)
	}

	var onDiff, onPlan struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	d.http("POST", "/v1/comments", map[string]any{
		"doc_id": diffDoc,
		"anchor": map[string]any{"file": "feature.txt", "side": "new", "from": 1, "to": 1},
		"quote":  "y",
		"body":   "Call it z.",
	}, &onDiff)
	d.http("POST", "/v1/comments", map[string]any{
		"doc_id": plan,
		"anchor": map[string]any{"from": 3, "to": 3},
		"body":   "Does the plan change?",
	}, &onPlan)
	if onDiff.State != "draft" || onPlan.State != "draft" {
		t.Fatalf("drafts = %+v %+v", onDiff, onPlan)
	}
	d.http("POST", "/v1/tasks/"+task+"/comments/send", nil, nil)

	second, diff := d.card(task, 2)
	if second.ID == card.ID || !strings.Contains(diff, "+z") {
		t.Errorf("round 2 card %s diff:\n%s", second.ID, diff)
	}

	prompts := d.coderPrompts(task)
	sent := prompts[len(prompts)-1]
	if !strings.HasPrefix(sent, "Ben reviewed your work (round 1)") ||
		!strings.Contains(sent, "Thread "+onDiff.ID+" on feature.txt, line 1 of the new file") ||
		!strings.Contains(sent, "Thread "+onPlan.ID+` on "Plan"`) {
		t.Errorf("the coder was sent:\n%s", sent)
	}

	var detail struct {
		Threads []thread `json:"threads"`
	}
	d.http("GET", "/v1/tasks/"+task, nil, &detail)
	replies := map[string]string{onDiff.ID: "Renamed it to z.", onPlan.ID: "The plan still holds."}
	if len(detail.Threads) != 2 {
		t.Fatalf("threads = %+v", detail.Threads)
	}
	for _, th := range detail.Threads {
		c := th.Comments
		if th.Round != 1 || len(c) != 2 || c[0].Author != "ben" || c[0].State != "answered" ||
			c[1].Author != "coder" || c[1].Body != replies[th.ID] {
			t.Errorf("thread %s = %+v", th.ID, th)
		}
	}

	events := d.events()
	if n := countTask(events, task, "loop.threads_blocked"); n != 1 {
		t.Errorf("%d blocks for unanswered threads, want 1", n)
	}
	wantInOrder(t, events, task, "request.raised", "comment.updated", "message.queued", "request.answered",
		"comment.created", "loop.threads_blocked", "comment.created", "request.raised")
	if n := countTask(events, task, "doc.added"); n != 3 {
		t.Errorf("%d docs added, want the plan and one diff per round", n)
	}

	d.http("POST", "/v1/requests/"+second.ID+"/answer", map[string]any{"option": 1}, nil)
	d.waitFor("the coder to be sent to open the PR", func() bool {
		prompts := d.coderPrompts(task)
		return strings.Contains(prompts[len(prompts)-1], "Ben approved the diff for")
	})
}
