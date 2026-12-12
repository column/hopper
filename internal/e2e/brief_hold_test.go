package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// TestBriefHoldOnlyForChange: the coder of a task in a worktree is held to
// the brief on its first turn, which has none. A later turn that changes
// nothing ends without a hold; one that edits a file in the worktree is held
// again and writes the brief.
func TestBriefHoldOnlyForChange(t *testing.T) {
	parallel(t)
	origin := gitorigin.New(t)
	worktrees := filepath.Join(t.TempDir(), "worktrees")
	brief := fakeagent.Step{Hopper: []string{"brief", "set", "--next", "Ship it", "--goal", "- g", "--status", "- where it stands"}}
	d := startDaemonWith(t, setup{
		config: fmt.Sprintf("worktrees_dir: %s\ndefault_repo: hopper\nrepos:\n  hopper: {path: %s}\n", worktrees, origin.Clone),
		rules: []fakeagent.Rule{
			// git's reflog keeps whole seconds, so a brief written in the
			// second the worktree was made counts it as a change.
			{When: "Do not end your turn yet: rewrite the task brief", Times: 1, Steps: []fakeagent.Step{{Run: []string{"sleep", "1.1"}}, brief}},
			{When: "Do not end your turn yet: rewrite the task brief", Steps: []fakeagent.Step{brief}},
			{When: "edit ", Steps: []fakeagent.Step{{Write: &fakeagent.Write{Path: "edited.txt", Text: "{{rest}}\n"}}}},
		},
	})

	queued := d.hopper("task", "new", "--title", "e2e: brief hold", "--repo", "hopper")
	task := strings.TrimSuffix(strings.Fields(queued)[1], ":")
	started := d.waitForEvent("the coder starts", func(e event) bool {
		return e.Type == "session.started" && e.Task == task
	})
	session := started.field("session")
	turnEnded := func(turn string) {
		t.Helper()
		d.waitForEvent("turn "+turn+" ends", func(e event) bool {
			return e.Type == "session.turn_ended" && e.field("session") == session && e.field("turn") == turn
		})
	}
	turnEnded("1")

	d.hopper("send", session, "what does the brief say?")
	turnEnded("2")
	d.hopper("send", session, "edit a change")
	turnEnded("3")

	events := d.events()
	wantInOrder(t, events, task,
		"session.turn_started", "brief.stop_blocked", "brief.updated", "session.turn_ended",
		"session.turn_started", "session.turn_ended",
		"session.turn_started", "brief.stop_blocked", "brief.updated", "session.turn_ended",
	)
	if n := count(events, "brief.stop_blocked"); n != 2 {
		t.Errorf("%d brief.stop_blocked events, want 2: turns 1 and 3", n)
	}
	if n := count(events, "brief.stale"); n != 0 {
		t.Errorf("%d brief.stale events, want none", n)
	}
	if t.Failed() {
		for _, e := range events {
			if e.Task == task {
				t.Logf("%d %s %s", e.Seq, e.Type, e.Detail)
			}
		}
		t.Logf("pane:\n%s", d.pane(session))
	}
}
