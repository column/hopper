package e2e

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// TestIngest: Ben tracks a parent with three Todo tickets. The plain one
// starts in a worktree and moves to In Progress, the blocked one waits on its
// blocker, the human one is left alone. Resolving the blocker in Linear starts
// the second. Untracking stops ingest and leaves the tasks.
func TestIngest(t *testing.T) {
	parallel(t)
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-9", Title: "Somebody else's", State: "In Review"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Title: "Ready to go", Parent: "ENG-1", Description: "Make it go."})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-3", Title: "Waits on ENG-9", Parent: "ENG-1", BlockedBy: []string{"ENG-9"}})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-4", Title: "For Ben", Parent: "ENG-1", Labels: []string{"human"}})
	origin := gitorigin.New(t)
	worktrees := filepath.Join(t.TempDir(), "worktrees")
	d := startDaemonWith(t, setup{
		config: fmt.Sprintf("worktrees_dir: %s\ndefault_repo: hopper\nrepos:\n  hopper: {path: %s}\nlinear: {poll: 250ms}\n", worktrees, origin.Clone),
		args:   []string{"--linear-url", fake.URL()},
		env:    []string{"LINEAR_API_KEY=lin_api_fake"},
	})

	tracked := d.hopper("parent", "track", "ENG-1")
	m := regexp.MustCompile(`^Tracking ENG-1 \((prnt_\S+)\): Phase 1\n$`).FindStringSubmatch(tracked)
	if m == nil {
		t.Fatalf("hopper parent track printed %q", tracked)
	}
	parent := m[1]

	taskOf := func(ticket string) string {
		t.Helper()
		return d.waitForEvent(ticket+" becomes a task", func(e event) bool {
			return e.Type == "task.created" && e.field("ticket") == ticket
		}).Task
	}
	ready, blocked := taskOf("ENG-2"), taskOf("ENG-3")
	d.waitForEvent("ENG-2's session launches", func(e event) bool {
		return e.Type == "session.launched" && e.Task == ready
	})
	d.waitFor("ENG-2 moves to In Progress", func() bool { return fake.State("ENG-2") == "In Progress" })
	wantInOrder(t, d.events(), blocked, "task.created", "wait.created")

	var view struct {
		Rows []struct {
			ID       string `json:"id"`
			Ticket   string `json:"ticket"`
			Stage    string `json:"stage"`
			State    string `json:"state"`
			Reason   string `json:"reason"`
			ParentID string `json:"parent_id"`
			Worktree string `json:"worktree"`
			Branch   string `json:"branch"`
		} `json:"rows"`
		Groups []struct {
			Parent *struct {
				ID     string `json:"id"`
				Ticket string `json:"ticket"`
			} `json:"parent"`
			Tasks []string `json:"tasks"`
		} `json:"groups"`
	}
	d.http("GET", "/v1/view", nil, &view)
	if len(view.Groups) != 1 || view.Groups[0].Parent == nil || view.Groups[0].Parent.ID != parent || len(view.Groups[0].Tasks) != 2 {
		t.Errorf("groups = %+v, want ENG-1 holding both tasks", view.Groups)
	}
	for _, r := range view.Rows {
		switch r.Ticket {
		case "ENG-2":
			if r.Stage != "coding" || r.ParentID != parent || r.Worktree != filepath.Join(worktrees, "hopper", "ENG-2") || r.Branch != "eng-2-ready-to-go" {
				t.Errorf("ENG-2 row = %+v", r)
			}
		case "ENG-3":
			if r.Stage != "queued" || r.State != "waiting" || r.Reason != "Blocked by ENG-9" {
				t.Errorf("ENG-3 row = %+v", r)
			}
		default:
			t.Errorf("unexpected row %+v", r)
		}
	}
	if out := d.hopper("parent", "ls"); !regexp.MustCompile(parent + `\s+issue\s+ENG-1\s+-\s+2\s`).MatchString(out) {
		t.Errorf("hopper parent ls printed:\n%s", out)
	}

	session := d.waitForEvent("ENG-2's session", func(e event) bool {
		return e.Type == "session.launched" && e.Task == ready
	}).field("session")
	own, err := d.runAs([]string{"HOPPER_SESSION=" + session}, "ticket")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(own, "ENG-2: Ready to go\nState: In Progress\n") || !strings.Contains(own, "Make it go.") {
		t.Errorf("hopper ticket in ENG-2's session printed:\n%s", own)
	}
	if out := d.hopper("ticket", "ENG-9"); !strings.HasPrefix(out, "ENG-9: Somebody else's\nState: In Review\n") {
		t.Errorf("hopper ticket ENG-9 printed:\n%s", out)
	}

	fake.SetState("ENG-9", "Done")
	d.waitForEvent("ENG-3's session launches once ENG-9 is done", func(e event) bool {
		return e.Type == "session.launched" && e.Task == blocked
	})
	wantInOrder(t, d.events(), blocked, "task.created", "wait.created", "wait.ended", "task.updated", "session.launched")
	d.waitFor("ENG-3 moves to In Progress", func() bool { return fake.State("ENG-3") == "In Progress" })

	untracked := d.hopper("parent", "untrack", "ENG-1")
	if !strings.HasPrefix(untracked, "Stopped tracking ENG-1 ("+parent+")") {
		t.Errorf("hopper parent untrack printed %q", untracked)
	}
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-5", Title: "After untracking", Parent: "ENG-1"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-20", Title: "Phase 2", State: "In Progress"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-21", Title: "Next phase", Parent: "ENG-20"})
	d.hopper("parent", "track", "ENG-20")
	taskOf("ENG-21")

	events := d.events()
	var tickets []string
	for _, e := range events {
		if e.Type == "task.created" {
			tickets = append(tickets, e.field("ticket"))
		}
	}
	if !slices.Equal(tickets, []string{"ENG-2", "ENG-3", "ENG-21"}) {
		t.Errorf("tasks were made for %v; want ENG-2, ENG-3 and ENG-21 (not ENG-4, for Ben, or ENG-5, after untracking)", tickets)
	}
	moves := fake.Moves()
	if len(moves) < 2 || moves[0] != (fakelinear.Move{Identifier: "ENG-2", From: "Todo", To: "In Progress"}) ||
		moves[1] != (fakelinear.Move{Identifier: "ENG-3", From: "Todo", To: "In Progress"}) {
		t.Errorf("moves = %+v", moves)
	}
	d.http("GET", "/v1/view", nil, &view)
	if len(view.Groups) != 2 || view.Groups[0].Parent.Ticket != "ENG-20" || view.Groups[1].Parent.ID != parent || len(view.Groups[1].Tasks) != 2 {
		t.Errorf("groups after untracking ENG-1 = %+v", view.Groups)
	}
}
