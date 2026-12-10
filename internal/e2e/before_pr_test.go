package e2e

import (
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// beforePRRules add the coder's answers to Ben's card to the review loop's:
// opening the PR is a brief, and a redirect adds a file.
func beforePRRules() []fakeagent.Rule {
	brief := fakeagent.Step{Hopper: []string{"brief", "set", "--goal", "Rename x", "--status", "Renamed x to y", "--todo", "Open the PR"}}
	rules := []fakeagent.Rule{
		{When: "Ben approved the diff for ", Steps: []fakeagent.Step{brief}},
		{When: "Ben reviewed the diff and wants changes", Steps: []fakeagent.Step{
			{Write: &fakeagent.Write{Path: "redirect.txt", Text: "z\n"}},
			brief,
		}},
	}
	return append(rules, reviewLoopRules(fakeagent.Rule{Steps: []fakeagent.Step{
		{Hopper: []string{"review-loop", "approve", "Looks good: x is renamed to y."}},
	}})...)
}

type reviewCard struct {
	ID      string `json:"id"`
	Payload struct {
		Summary    string `json:"summary"`
		Round      int    `json:"round"`
		Checkpoint string `json:"checkpoint"`
		Items      []struct {
			Kind  string `json:"kind"`
			Title string `json:"title"`
			DocID string `json:"doc_id"`
		} `json:"items"`
	} `json:"payload"`
}

type taskDetail struct {
	Task struct {
		Stage    string       `json:"stage"`
		Requests []reviewCard `json:"requests"`
	} `json:"task"`
	Docs []struct {
		ID    string `json:"id"`
		Kind  string `json:"kind"`
		Round int    `json:"round"`
	} `json:"docs"`
}

func (d *daemon) detail(task string) taskDetail {
	d.t.Helper()
	var detail taskDetail
	d.http("GET", "/v1/tasks/"+task, nil, &detail)
	return detail
}

// card waits for Ben's review card for round and returns it with its diff.
func (d *daemon) card(task string, round int) (reviewCard, string) {
	d.t.Helper()
	var card reviewCard
	d.waitFor("Ben's review card", func() bool {
		detail := d.detail(task)
		if len(detail.Task.Requests) != 1 {
			return false
		}
		card = detail.Task.Requests[0]
		return card.Payload.Round == round
	})
	if card.Payload.Checkpoint != "before_pr" || len(card.Payload.Items) != 1 || card.Payload.Items[0].Kind != "diff" {
		d.t.Fatalf("card = %+v, want before_pr with the diff", card)
	}
	return card, d.raw("/v1/docs/" + card.Payload.Items[0].DocID + "/raw")
}

// raw GETs path and returns the body, which must be plain text.
func (d *daemon) raw(path string) string {
	d.t.Helper()
	req, err := http.NewRequest("GET", "http://"+d.addr+path, nil)
	if err != nil {
		d.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+d.token)
	resp, err := (&http.Client{Timeout: waitTimeout}).Do(req)
	if err != nil {
		d.t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		d.t.Fatalf("GET %s: read: %v", path, err)
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" {
		d.t.Fatalf("GET %s: %s %q: %s", path, resp.Status, resp.Header.Get("Content-Type"), body)
	}
	return string(body)
}

// coderPrompts are what the task's coder (the Claude session) was sent.
func (d *daemon) coderPrompts(task string) []string {
	d.t.Helper()
	for _, e := range d.events() {
		if e.Task == task && e.Type == "session.started" && e.field("harness") == "claude" {
			return d.prompts()["fake-"+e.field("session")]
		}
	}
	return nil
}

// TestBeforePR: after the agent reviewer approves, Ben's card lists a diff
// snapshot the HTTP API serves as text. Approving it queues the pr skill to
// the coder and moves the task to stage pr, where the coder's finished turn
// raises nothing. Redirecting sends Ben's text to the coder, puts the task
// back in coding, and the coder's next finished turn runs the agent review
// again and raises round two with a new snapshot. The task page can take a
// snapshot at any time.
func TestBeforePR(t *testing.T) {
	parallel(t)
	start := func(t *testing.T) *daemon {
		t.Helper()
		origin := gitorigin.New(t)
		worktrees := filepath.Join(t.TempDir(), "worktrees")
		return startDaemonWith(t, setup{rules: beforePRRules(), config: fmt.Sprintf(`worktrees_dir: %q
default_repo: hopper
repos:
  hopper: {path: %q}
`, worktrees, origin.Clone)})
	}

	t.Run("approve", func(t *testing.T) {
		d := start(t)
		task := d.queueTask("e2e: before pr")
		card, diff := d.card(task, 1)
		if card.Payload.Summary != "Looks good: x is renamed to y." {
			t.Errorf("summary = %q", card.Payload.Summary)
		}
		if !strings.Contains(diff, "diff --git a/feature.txt b/feature.txt") || !strings.Contains(diff, "+y") {
			t.Errorf("diff:\n%s", diff)
		}

		var doc struct {
			ID    string `json:"id"`
			Kind  string `json:"kind"`
			Round int    `json:"round"`
		}
		d.http("POST", "/v1/tasks/"+task+"/actions/diff", nil, &doc)
		if doc.Kind != "diff" || doc.Round != 0 || d.raw("/v1/docs/"+doc.ID+"/raw") != diff {
			t.Errorf("snapshot on request = %+v, want the same diff at round 0", doc)
		}
		if docs := d.detail(task).Docs; len(docs) != 2 {
			t.Errorf("docs = %+v, want the card's and the requested one", docs)
		}

		d.http("POST", "/v1/requests/"+card.ID+"/answer", map[string]any{"option": 1}, nil)
		d.waitFor("the coder to be sent to open the PR", func() bool {
			prompts := d.coderPrompts(task)
			return len(prompts) == 3 && strings.Contains(prompts[2], "Ben approved the diff for")
		})
		d.waitForEvent("the coder's pr turn to end", func(e event) bool {
			return e.Task == task && e.Type == "session.turn_ended" && e.field("harness") == "claude" && e.field("turn") == "3"
		})
		detail := d.detail(task)
		if detail.Task.Stage != "pr" || len(detail.Task.Requests) != 0 {
			t.Errorf("task = %+v, want stage pr with nothing open", detail.Task)
		}
		if n := countTask(d.events(), task, "request.raised"); n != 1 {
			t.Errorf("%d requests raised, want only Ben's card", n)
		}
	})

	t.Run("redirect", func(t *testing.T) {
		d := start(t)
		task := d.queueTask("e2e: before pr redirect")
		card, first := d.card(task, 1)
		if strings.Contains(first, "redirect.txt") {
			t.Fatalf("round 1 diff has the redirect's file:\n%s", first)
		}

		d.http("POST", "/v1/requests/"+card.ID+"/answer", map[string]any{"text": "Add redirect.txt too."}, nil)
		second, diff := d.card(task, 2)
		if second.ID == card.ID || !strings.Contains(diff, "diff --git a/redirect.txt b/redirect.txt") {
			t.Errorf("round 2 card %s diff:\n%s", second.ID, diff)
		}

		prompts := d.coderPrompts(task)
		if len(prompts) < 3 || !strings.Contains(prompts[2], "Ben reviewed the diff and wants changes before the PR:\n\nAdd redirect.txt too.") {
			t.Errorf("the coder was sent %q", prompts)
		}
		events := d.events()
		wantInOrder(t, events, task, "loop.approve", "request.raised", "loop.reset", "message.queued", "request.answered",
			"session.turn_ended", "loop.updated", "message.queued", "loop.feedback", "loop.approve", "request.raised")
		if n := countTask(events, task, "doc.added"); n != 2 {
			t.Errorf("%d diff snapshots, want one per card", n)
		}
		if detail := d.detail(task); detail.Task.Stage != "review" {
			t.Errorf("stage = %s, want review", detail.Task.Stage)
		}
	})
}
