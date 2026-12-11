package e2e

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// reviewLoopRules script a coder (Claude) and a reviewer (Codex): the coder
// changes the worktree and answers feedback; the reviewer writes its feedback
// outside the worktree and sends it, then does what reviewed does on each
// re-review.
func reviewLoopRules(reviewed fakeagent.Rule) []fakeagent.Rule {
	brief := fakeagent.Step{Hopper: []string{"brief", "set", "--goal", "Rename x", "--status", "Renamed x to y", "--todo", "Open the PR"}}
	reviewed.When, reviewed.Has = "Use the `review-loop` skill for ", "You are the reviewer agent"
	return []fakeagent.Rule{
		{When: "Use the `code` skill", Steps: []fakeagent.Step{
			{Write: &fakeagent.Write{Path: "feature.txt", Text: "x\n"}},
			brief,
		}},
		{When: "Use the `review` skill", Steps: []fakeagent.Step{
			{Write: &fakeagent.Write{Path: "../feedback.md", Text: "Rename x to y."}},
			{Hopper: []string{"review-loop", "feedback", "-f", "../feedback.md"}},
		}},
		{When: "Use the `review-loop` skill for ", Has: "You are the coder agent", Steps: []fakeagent.Step{
			{Write: &fakeagent.Write{Path: "feature.txt", Text: "y\n"}},
			{Hopper: []string{"review-loop", "ready", "Renamed x to y"}},
			brief,
		}},
		reviewed,
	}
}

func startReviewLoopDaemon(t *testing.T, reviewed fakeagent.Rule) *daemon {
	t.Helper()
	origin := gitorigin.New(t)
	worktrees := filepath.Join(t.TempDir(), "worktrees")
	return startDaemonWith(t, setup{rules: reviewLoopRules(reviewed), config: fmt.Sprintf(`worktrees_dir: %q
default_repo: hopper
repos:
  hopper: {path: %q}
`, worktrees, origin.Clone)})
}

func (d *daemon) queueTask(title string) string {
	d.t.Helper()
	queued := d.hopper("task", "new", "--title", title, "--repo", "hopper")
	if !strings.HasPrefix(queued, "Queued task_") {
		d.t.Fatalf("hopper task new printed:\n%s", queued)
	}
	return strings.TrimSuffix(strings.Fields(queued)[1], ":")
}

// prompts are what each session of the fake agent was sent, by its native ID.
func (d *daemon) prompts() map[string][]string {
	d.t.Helper()
	entries, err := fakeagent.ReadLog(d.agentLog)
	if err != nil {
		d.t.Fatal(err)
	}
	byAgent := map[string][]string{}
	for _, e := range entries {
		if e.Event == "prompt" {
			byAgent[e.Session] = append(byAgent[e.Session], e.Text)
		}
	}
	return byAgent
}

func loopEvents(events []event, task string) []string {
	var got []string
	for _, e := range events {
		if e.Task == task && strings.HasPrefix(e.Type, "loop.") {
			got = append(got, e.Type+" "+e.Detail)
		}
	}
	return got
}

// TestReviewLoop: a started task's coder gets its first message and changes
// the worktree; its finished turn starts a reviewer on the other harness in
// the same worktree. The reviewer's feedback goes to the coder, the coder's
// next turn end sends it back for re-review, and the approval raises Ben's
// review card with the reviewer's summary. With feedback every round, the
// fifth round asks Ben whether to go on, and taking it himself raises his
// card.
func TestReviewLoop(t *testing.T) {
	parallel(t)
	t.Run("approved after one round of feedback", func(t *testing.T) {
		d := startReviewLoopDaemon(t, fakeagent.Rule{Steps: []fakeagent.Step{
			{Hopper: []string{"review-loop", "approve", "Looks good: x is renamed to y."}},
		}})
		task := d.queueTask("e2e: review loop")
		review := d.waitForEvent("Ben's review card", func(e event) bool {
			return e.Type == "request.raised" && e.Task == task && strings.Contains(e.Detail, "type=review by=daemon")
		})
		if !strings.HasSuffix(review.Detail, "Looks good: x is renamed to y.") {
			t.Errorf("review = %v, want the reviewer's summary", review)
		}

		events := d.events()
		wantInOrder(t, events, task,
			"task.created", "agent.set", "agent.set", "message.queued", "session.created", "session.started",
			"session.turn_ended", "task.updated", "loop.updated", "message.queued", "session.created", "session.started",
			"loop.feedback", "loop.updated", "message.queued", "loop.ready", "session.turn_ended",
			"loop.rereview", "loop.updated", "message.queued", "loop.approve", "loop.updated", "task.updated", "request.raised",
		)
		wantLoop := []string{
			"loop.updated round=1 phase=agent waiting_on=reviewer extended=0",
			"loop.feedback round=1 type=feedback",
			"loop.updated round=2 phase=agent waiting_on=coder extended=0",
			"loop.ready round=1 type=ready",
			"loop.rereview round=2 type=rereview",
			"loop.updated round=2 phase=agent waiting_on=reviewer extended=0",
			"loop.approve round=2 type=approve",
			"loop.updated round=3 phase=ben waiting_on=ben extended=0",
		}
		if got := loopEvents(events, task); !matchPrefixes(got, wantLoop) {
			t.Errorf("loop events:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(wantLoop, "\n"))
		}

		var coder, reviewer string
		for _, e := range events {
			if e.Task == task && e.Type == "session.started" {
				switch e.field("harness") {
				case "claude":
					coder = e.field("session")
				case "codex":
					reviewer = e.field("session")
				}
			}
		}
		if coder == "" || reviewer == "" {
			t.Fatalf("want a Claude coder and a Codex reviewer; sessions started: %v", events)
		}
		var detail struct {
			Task struct {
				Stage    string `json:"stage"`
				State    string `json:"state"`
				Requests []struct {
					ID        string `json:"id"`
					SessionID string `json:"session_id"`
				} `json:"requests"`
				Loop struct {
					Phase string `json:"phase"`
				} `json:"loop"`
			} `json:"task"`
		}
		d.http("GET", "/v1/tasks/"+task, nil, &detail)
		if detail.Task.Stage != "review" || detail.Task.State != "needs you" || detail.Task.Loop.Phase != "ben" ||
			len(detail.Task.Requests) != 1 || detail.Task.Requests[0].SessionID != coder {
			t.Errorf("task = %+v, want in review, Ben's, with the card for the coder %s", detail.Task, coder)
		}

		prompts := d.prompts()
		coderPrompts, reviewerPrompts := prompts["fake-"+coder], prompts["fake-"+reviewer]
		if len(coderPrompts) != 2 ||
			!strings.HasPrefix(coderPrompts[0], "Use the `code` skill for e2e: review loop") ||
			!strings.HasPrefix(coderPrompts[1], "Use the `review-loop` skill for e2e: review loop. You are the coder agent.") ||
			!strings.HasSuffix(coderPrompts[1], "\n\nRename x to y.") {
			t.Errorf("the coder was sent %q", coderPrompts)
		}
		if len(reviewerPrompts) != 2 ||
			!strings.HasPrefix(reviewerPrompts[0], "Use the `review` skill for e2e: review loop.") ||
			!strings.HasPrefix(reviewerPrompts[1], "Use the `review-loop` skill for e2e: review loop. You are the reviewer agent.") ||
			!strings.HasSuffix(reviewerPrompts[1], "The coder's note:\n\nRenamed x to y") {
			t.Errorf("the reviewer was sent %q", reviewerPrompts)
		}
		if t.Failed() {
			t.Logf("coder pane:\n%s\nreviewer pane:\n%s", d.pane(coder), d.pane(reviewer))
		}
	})

	t.Run("five rounds of feedback ask Ben", func(t *testing.T) {
		d := startReviewLoopDaemon(t, fakeagent.Rule{Steps: []fakeagent.Step{
			{Write: &fakeagent.Write{Path: "../feedback.md", Text: "Still not right."}},
			{Hopper: []string{"review-loop", "feedback", "-f", "../feedback.md"}},
		}})
		task := d.queueTask("e2e: review loop cap")
		asked := d.waitForEvent("the loop_cap question", func(e event) bool {
			return e.Type == "request.raised" && e.Task == task && strings.Contains(e.Detail, "type=question by=daemon")
		})
		if !strings.Contains(asked.Detail, "has had 5 rounds of feedback without approval") {
			t.Errorf("question = %v", asked)
		}
		events := d.events()
		if n := countTask(events, task, "loop.feedback"); n != 5 {
			t.Errorf("%d rounds of feedback, want 5", n)
		}
		if n := countTask(events, task, "loop.rereview"); n != 4 {
			t.Errorf("%d re-reviews, want 4: the fifth round's answer goes to Ben's question", n)
		}

		var question struct {
			ID      string `json:"id"`
			Payload struct {
				Action  string   `json:"action"`
				Options []string `json:"options"`
			} `json:"payload"`
		}
		var requests []json.RawMessage
		var view struct {
			Rows []struct {
				ID       string            `json:"id"`
				Requests []json.RawMessage `json:"requests"`
			} `json:"rows"`
		}
		d.http("GET", "/v1/view", nil, &view)
		for _, row := range view.Rows {
			if row.ID == task {
				requests = row.Requests
			}
		}
		if len(requests) != 1 {
			t.Fatalf("open requests = %s, want the question", requests)
		}
		if err := json.Unmarshal(requests[0], &question); err != nil {
			t.Fatal(err)
		}
		if question.Payload.Action != "loop_cap" || !slices.Equal(question.Payload.Options, []string{"One more round", "Review it myself"}) {
			t.Errorf("question = %+v", question)
		}

		d.http("POST", "/v1/requests/"+question.ID+"/answer", map[string]any{"option": 2}, nil)
		review := d.waitForEvent("Ben's review card", func(e event) bool {
			return e.Type == "request.raised" && e.Task == task && strings.Contains(e.Detail, "type=review by=daemon")
		})
		if !strings.Contains(review.Detail, "Sent to you after 5 rounds of agent review without approval.") {
			t.Errorf("review = %v", review)
		}
		if last := loopEvents(d.events(), task); len(last) == 0 || !strings.HasPrefix(last[len(last)-1], "loop.updated round=6 phase=ben waiting_on=ben") {
			t.Errorf("loop events end %q, want Ben's phase after round 5", last)
		}
	})
}

func matchPrefixes(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			return false
		}
	}
	return true
}

func countTask(events []event, task, typ string) int {
	n := 0
	for _, e := range events {
		if e.Task == task && e.Type == typ {
			n++
		}
	}
	return n
}
