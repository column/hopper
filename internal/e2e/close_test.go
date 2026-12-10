package e2e

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakegh"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// TestCloseByHand closes three tasks with no PR from the CLI: one the default
// way, which removes its worktree and moves its ticket to Validation, one
// with --keep-worktree --no-linear, which leaves both, and one with
// uncommitted work, which is refused until --discard deletes it.
func TestCloseByHand(t *testing.T) {
	parallel(t)
	linear := fakelinear.New(t)
	linear.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	linear.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Title: "Rename x", Parent: "ENG-1", State: "Todo"})
	linear.AddIssue(fakelinear.Issue{Identifier: "ENG-3", Title: "Rename z", Parent: "ENG-1", State: "Todo"})
	linear.AddIssue(fakelinear.Issue{Identifier: "ENG-4", Title: "Rename w", Parent: "ENG-1", State: "Todo"})
	origin := gitorigin.New(t)
	worktrees := filepath.Join(t.TempDir(), "worktrees")
	d := startDaemonWith(t, setup{
		config: prConfig(worktrees, origin.Clone, ""),
		args:   []string{"--linear-url", linear.URL()},
		env:    []string{"LINEAR_API_KEY=lin_api_fake"},
		gh:     fakegh.New(t, "column/hopper"),
	})

	d.hopper("parent", "track", "ENG-1")
	tasks := map[string]string{}
	for _, ticket := range []string{"ENG-2", "ENG-3", "ENG-4"} {
		tasks[ticket] = d.waitForEvent(ticket+" becomes a task", func(e event) bool {
			return e.Type == "task.created" && e.field("ticket") == ticket
		}).Task
		d.waitFor(ticket+" is in progress with its worktree", func() bool {
			_, err := os.Stat(filepath.Join(worktrees, "hopper", ticket))
			return err == nil && linear.State(ticket) == "In Progress"
		})
		// Each coder finishes its first turn before the closes, so none ends a
		// turn on the uncommitted work below, however slowly it runs.
		task := tasks[ticket]
		d.waitForEvent(ticket+"'s coder ends its first turn", func(e event) bool {
			return e.Task == task && e.Type == "session.turn_ended"
		})
	}

	out := d.hopper("task", "close", tasks["ENG-2"])
	if !strings.HasPrefix(out, "Closed "+tasks["ENG-2"]) {
		t.Errorf("close said %q", out)
	}
	if got := linear.State("ENG-2"); got != "Validation" {
		t.Errorf("ENG-2 is %s", got)
	}
	if _, err := os.Stat(filepath.Join(worktrees, "hopper", "ENG-2")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ENG-2's worktree: %v", err)
	}
	if detail := d.prDetail(tasks["ENG-2"]); detail.Task.Stage != "closed" || len(detail.Task.Requests) != 0 {
		t.Errorf("ENG-2's task = %+v", detail.Task)
	} else {
		for _, s := range detail.Sessions {
			if s.EndedAt.IsZero() {
				t.Errorf("session %s still live", s.ID)
			}
		}
	}
	if _, err := d.run("task", "close", tasks["ENG-2"]); err == nil || !strings.Contains(err.Error(), "already closed") {
		t.Errorf("closing it again: %v", err)
	}

	d.hopper("task", "close", "--keep-worktree", "--no-linear", tasks["ENG-3"])
	if got := linear.State("ENG-3"); got != "In Progress" {
		t.Errorf("ENG-3 is %s after --no-linear", got)
	}
	if _, err := os.Stat(filepath.Join(worktrees, "hopper", "ENG-3")); err != nil {
		t.Errorf("ENG-3's worktree after --keep-worktree: %v", err)
	}
	if detail := d.prDetail(tasks["ENG-3"]); detail.Task.Stage != "closed" {
		t.Errorf("ENG-3's stage = %s", detail.Task.Stage)
	}
	dirty := filepath.Join(worktrees, "hopper", "ENG-4")
	if err := os.WriteFile(filepath.Join(dirty, "work.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := d.run("task", "close", tasks["ENG-4"])
	if err == nil || !strings.Contains(err.Error(), "1 uncommitted change") ||
		!strings.Contains(err.Error(), "--discard") || !strings.Contains(err.Error(), "--keep-worktree") {
		t.Errorf("closing ENG-4 with uncommitted work: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirty, "work.txt")); err != nil {
		t.Errorf("the refused close lost the work: %v", err)
	}
	d.hopper("task", "close", "--discard", tasks["ENG-4"])
	if _, err := os.Stat(dirty); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ENG-4's worktree after --discard: %v", err)
	}
	if out := origin.Git(origin.Clone, "branch", "--list", "eng-4*"); out != "" {
		t.Errorf("ENG-4's branch after --discard: %q", out)
	}
	if detail := d.prDetail(tasks["ENG-4"]); detail.Task.Stage != "closed" {
		t.Errorf("ENG-4's stage = %s", detail.Task.Stage)
	}

	if posted := linear.Posted(); len(posted) != 0 {
		t.Errorf("a close by hand posted %+v", posted)
	}
}
