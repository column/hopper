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

// TestCloseByHand closes two tasks with no PR from the CLI: one the default
// way, which removes its worktree and moves its ticket to Validation, and one
// with --keep-worktree --no-linear, which leaves both.
func TestCloseByHand(t *testing.T) {
	parallel(t)
	linear := fakelinear.New(t)
	linear.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	linear.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Title: "Rename x", Parent: "ENG-1", State: "Todo"})
	linear.AddIssue(fakelinear.Issue{Identifier: "ENG-3", Title: "Rename z", Parent: "ENG-1", State: "Todo"})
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
	for _, ticket := range []string{"ENG-2", "ENG-3"} {
		tasks[ticket] = d.waitForEvent(ticket+" becomes a task", func(e event) bool {
			return e.Type == "task.created" && e.field("ticket") == ticket
		}).Task
		d.waitFor(ticket+" is in progress with its worktree", func() bool {
			_, err := os.Stat(filepath.Join(worktrees, "hopper", ticket))
			return err == nil && linear.State(ticket) == "In Progress"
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
	if posted := linear.Posted(); len(posted) != 0 {
		t.Errorf("a close by hand posted %+v", posted)
	}
}
