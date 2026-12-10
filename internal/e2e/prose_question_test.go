package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// TestAProseQuestionIsSentBackOnce: a coder turn that ends asking Ben in
// prose, with nothing raised for him, is held once with the reason, read
// from Claude's transcript; the continued turn ends.
func TestAProseQuestionIsSentBackOnce(t *testing.T) {
	parallel(t)
	origin := gitorigin.New(t)
	worktrees := filepath.Join(t.TempDir(), "worktrees")
	d := startDaemonWith(t, setup{
		config: fmt.Sprintf("worktrees_dir: %s\ndefault_repo: hopper\nrepos:\n  hopper: {path: %s}\n", worktrees, origin.Clone),
		rules: []fakeagent.Rule{{
			When:  "Implement",
			Times: 1,
			Steps: []fakeagent.Step{{Hopper: []string{"brief", "set", "--goal", "- Ask", "--status", "- Asked"}}},
			Reply: "Tests pass. Shall I open the PR?",
		}},
	})

	queued := d.hopper("task", "new", "--title", "e2e: prose question", "--repo", "hopper")
	task := strings.TrimSuffix(strings.Fields(queued)[1], ":")
	d.waitForEvent("the turn ends after the block", func(e event) bool {
		return e.Type == "session.turn_ended" && e.Task == task
	})
	events := d.events()
	wantInOrder(t, events, task, "session.turn_started", "session.prose_question_blocked", "session.turn_ended")
	if n := count(events, "session.prose_question_blocked"); n != 1 {
		t.Errorf("%d session.prose_question_blocked events, want 1", n)
	}
	var blocks []string
	d.waitFor("the fake agent logs the block", func() bool {
		entries, err := fakeagent.ReadLog(d.agentLog)
		if err != nil {
			t.Fatal(err)
		}
		blocks = nil
		for _, e := range entries {
			if e.Event == "blocked" {
				blocks = append(blocks, e.Text)
			}
		}
		return len(blocks) > 0
	})
	want := "You asked Ben something: raise it with `hopper ask` or `hopper ready` with options, or decide it yourself."
	if len(blocks) != 1 || blocks[0] != want {
		t.Errorf("block reasons = %q, want only %q", blocks, want)
	}
}
