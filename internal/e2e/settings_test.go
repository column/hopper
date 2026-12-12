package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

func startSettingsDaemon(t *testing.T, rules []fakeagent.Rule) *daemon {
	t.Helper()
	origin := gitorigin.New(t)
	worktrees := filepath.Join(t.TempDir(), "worktrees")
	return startDaemonWith(t, setup{rules: rules, config: fmt.Sprintf(`worktrees_dir: %q
default_repo: hopper
repos:
  hopper: {path: %q}
`, worktrees, origin.Clone)})
}

func (d *daemon) reviewersStarted(task string) int {
	d.t.Helper()
	n := 0
	for _, e := range d.events() {
		if e.Task == task && e.Type == "session.started" && e.field("harness") == "codex" {
			n++
		}
	}
	return n
}

// TestAgentReviewOffMidRoundAndBackOn: Ben turns agent review off while the
// reviewer is still working. The reviewer is stopped and his review card
// comes up at once. Turning it back on while that card is open closes the
// card and starts a reviewer again, whose approval raises a new card.
func TestAgentReviewOffMidRoundAndBackOn(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "go")
	rules := beforePRRules()
	for i, r := range rules {
		if r.When == "Use the `review` skill" {
			// The reviewer works until the test lets it go on.
			rules[i].Steps = append([]fakeagent.Step{{Run: []string{"sh", "-c", fmt.Sprintf("until [ -e %q ]; do sleep 0.1; done", gate)}}}, r.Steps...)
		}
	}
	d := startSettingsDaemon(t, rules)
	task := d.queueTask("e2e: agent review off and on")
	d.waitFor("the reviewer to start", func() bool { return d.reviewersStarted(task) == 1 })

	out := d.hopper("task", "set", "agent_review", "off", task)
	if !strings.Contains(out, "agent_review      off") || !strings.Contains(out, "before_pr         on") {
		t.Errorf("hopper task set printed:\n%s", out)
	}
	var card reviewCard
	d.waitFor("Ben's review card", func() bool {
		detail := d.detail(task)
		if len(detail.Task.Requests) != 1 {
			return false
		}
		card = detail.Task.Requests[0]
		return true
	})
	if card.Payload.Summary != "Sent to you before the agent review finished, at round 1." || card.Payload.Checkpoint != "before_pr" {
		t.Errorf("card = %+v", card.Payload)
	}
	d.waitForEvent("the reviewer to be stopped", func(e event) bool {
		return e.Task == task && e.Type == "session.ended" && e.field("harness") == "codex"
	})

	d.hopper("task", "set", "agent-review", "on", task)
	d.waitForEvent("Ben's card to be closed", func(e event) bool {
		return e.Task == task && e.Type == "request.cancelled" && strings.Contains(e.Detail, "request="+card.ID)
	})
	d.waitFor("a reviewer to start again", func() bool { return d.reviewersStarted(task) == 2 })
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	second, _ := d.card(task, 2)
	if second.ID == card.ID || second.Payload.Summary != "Looks good: x is renamed to y." {
		t.Errorf("second card = %+v, want the reviewer's approval", second)
	}
	events := d.events()
	wantInOrder(t, events, task, "setting.changed", "request.raised", "setting.changed", "request.cancelled", "loop.updated",
		"message.queued", "loop.feedback", "loop.approve", "request.raised")
}

// TestBeforePROffOpensThePRWithoutACard: with ask-before-the-PR off, the
// reviewer's approval sends the coder to open the PR, and no card is raised.
func TestBeforePROffOpensThePRWithoutACard(t *testing.T) {
	d := startSettingsDaemon(t, beforePRRules())
	task := d.queueTask("e2e: before pr off")
	d.hopper("task", "set", "before_pr", "off", task)

	d.waitFor("the coder to be sent to open the PR", func() bool {
		prompts := d.coderPrompts(task)
		return len(prompts) == 3 && strings.HasPrefix(prompts[2], "Use the `pr` skill for ")
	})
	auto := d.waitForEvent("the step to be recorded", func(e event) bool {
		return e.Task == task && e.Type == "checkpoint.auto"
	})
	if !strings.Contains(auto.Detail, "checkpoint=before_pr") || !strings.Contains(auto.Detail, "sent the coder to open the PR") {
		t.Errorf("recorded %v", auto)
	}
	if detail := d.detail(task); detail.Task.Stage != "pr" || len(detail.Task.Requests) != 0 {
		t.Errorf("task = %+v, want stage pr with nothing open", detail.Task)
	}
	// The card is on record, answered by hopper in the step that raised it.
	events := d.events()
	if raised, answered := countTask(events, task, "request.raised"), countTask(events, task, "request.answered"); raised != 1 || answered != 1 {
		t.Errorf("%d requests raised and %d answered, want the one card answered", raised, answered)
	}
}
