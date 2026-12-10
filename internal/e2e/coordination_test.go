package e2e

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// TestCoordination: task A comments on B's ticket and on its own, and only B
// is nudged, once, without the comment. A comment from the key's own user
// nudges B too. Alice's comment becomes a note and a card, and reaches B only
// when Ben sends it. The fourth nudge in the hour becomes a note instead.
func TestCoordination(t *testing.T) {
	parallel(t)
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Title: "Task A", Parent: "ENG-1"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-3", Title: "Task B", Parent: "ENG-1"})
	origin := gitorigin.New(t)
	d := startDaemonWith(t, setup{
		rules: []fakeagent.Rule{{When: "Do not end your turn yet: rewrite the task brief", Steps: []fakeagent.Step{{Hopper: []string{
			"brief", "set", "--goal", "Coordinate", "--status", "Working", "--todo", "Carry on",
		}}}}},
		config: fmt.Sprintf("worktrees_dir: %s\ndefault_repo: hopper\nrepos:\n  hopper: {path: %s}\nlinear: {poll: 250ms}\n",
			filepath.Join(t.TempDir(), "worktrees"), origin.Clone),
		args: []string{"--linear-url", fake.URL()},
		env:  []string{"LINEAR_API_KEY=lin_api_fake"},
	})
	d.hopper("parent", "track", "ENG-1")
	taskOf := func(ticket string) string {
		t.Helper()
		return d.waitForEvent(ticket+" becomes a task", func(e event) bool {
			return e.Type == "task.created" && e.field("ticket") == ticket
		}).Task
	}
	a, b := taskOf("ENG-2"), taskOf("ENG-3")
	sessionOf := func(task string) string {
		t.Helper()
		return d.waitForEvent("the session of "+task+" launches", func(e event) bool {
			return e.Type == "session.launched" && e.Task == task
		}).field("session")
	}
	sessA, sessB := sessionOf(a), sessionOf(b)
	messages := func(task, kind, state string) int {
		n := 0
		for _, e := range d.events() {
			if e.Task == task && e.Type == "message."+state && e.field("kind") == kind {
				n++
			}
		}
		return n
	}
	waitMessages := func(what, task, kind, state string, want int) {
		t.Helper()
		d.waitFor(what, func() bool { return messages(task, kind, state) == want })
	}
	// settle waits out two more reads of the comments, so what has not
	// happened by then is not going to.
	commentReads := func() int {
		n := 0
		for _, op := range fake.Ops() {
			if op == "Comments" {
				n++
			}
		}
		return n
	}
	settle := func() {
		t.Helper()
		after := commentReads() + 2
		d.waitFor("two more passes", func() bool { return commentReads() >= after })
	}

	out, err := d.runAs([]string{"HOPPER_SESSION=" + sessA}, "comment", "ENG-3", "A here: the schema changed")
	if err != nil || !regexp.MustCompile(`^Commented on ENG-3 \(comment-\d+\)\.\n`).MatchString(out) {
		t.Fatalf("hopper comment on ENG-3: %v\n%s", err, out)
	}
	if _, err := d.runAs([]string{"HOPPER_SESSION=" + sessA}, "comment", "ENG-2", "A's note to itself"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.runAs([]string{"HOPPER_SESSION=" + sessA}, "comment", "ENG-3", strings.Repeat("x", 2001)); err == nil ||
		!strings.Contains(err.Error(), "comment is 2001 characters; the limit is 2000") {
		t.Errorf("an over-long comment was not refused for its length: %v", err != nil)
	}
	if got := fake.Comments("ENG-3"); len(got) != 1 || !got[0].Mine || got[0].Body != "A here: the schema changed" {
		t.Fatalf("ENG-3's comments in Linear = %+v", got)
	}
	waitMessages("B is nudged", b, "nudge", "delivered", 1)
	settle()
	if n := messages(b, "nudge", "queued"); n != 1 {
		t.Errorf("B was nudged %d times for one comment", n)
	}
	if n := messages(a, "nudge", "queued"); n != 0 {
		t.Errorf("A was nudged %d times for its own comments", n)
	}
	if pane := d.pane(sessB); !strings.Contains(pane, "There is a new comment on ENG-3") || strings.Contains(pane, "schema") {
		t.Errorf("B's pane after the nudge:\n%s", pane)
	}

	fake.AddComment("ENG-3", fakelinear.Comment{Body: "Ben: also rename it", Mine: true})
	waitMessages("Ben's own comment nudges B", b, "nudge", "queued", 2)

	fake.AddComment("ENG-3", fakelinear.Comment{Author: "Alice", Body: "Alice: please use the v2 endpoint"})
	card := d.waitForEvent("Alice's comment raises a card", func(e event) bool {
		return e.Type == "request.raised" && e.Task == b && strings.Contains(e.Detail, "by=daemon") && strings.Contains(e.Detail, "Alice commented on ENG-3")
	})
	held := 0
	for _, e := range d.events() {
		if e.Type == "note.created" && e.field("state") == "new" {
			held++
		}
	}
	if held != 1 {
		t.Errorf("%d notes held for Ben, want Alice's", held)
	}
	settle()
	if n := messages(b, "note", "queued"); n != 0 || strings.Contains(d.pane(sessB), "v2 endpoint") {
		t.Fatalf("Alice's comment reached B before Ben sent it")
	}
	if n := messages(b, "nudge", "queued"); n != 2 {
		t.Errorf("Alice's comment nudged B: %d nudges", n)
	}
	d.http("POST", "/v1/requests/"+card.field("request")+"/answer", map[string]any{"option": 1}, nil)
	waitMessages("Ben sends Alice's comment", b, "note", "delivered", 1)
	d.waitFor("B's pane shows Alice's comment", func() bool { return strings.Contains(d.pane(sessB), "v2 endpoint") })

	fake.AddComment("ENG-3", fakelinear.Comment{Body: "Ben: third", Mine: true})
	waitMessages("a third nudge", b, "nudge", "queued", 3)
	fourth := fake.AddComment("ENG-3", fakelinear.Comment{Body: "Ben: fourth", Mine: true})
	fourthNote := d.waitForEvent("the fourth nudge in the hour becomes a note", func(e event) bool {
		return e.Type == "note.created" && e.field("external_id") == fourth
	})
	if fourthNote.Task != b || fourthNote.field("state") != "new" {
		t.Errorf("the held nudge is %v on %s, want a new note on %s", fourthNote, fourthNote.Task, b)
	}
	d.waitForEvent("and a card", func(e event) bool {
		return e.Type == "request.raised" && e.Task == b && strings.Contains(e.Detail, "Ben Doyle commented on ENG-3")
	})
	settle()
	if n := messages(b, "nudge", "queued"); n != 3 {
		t.Errorf("%d nudges in the hour, want 3", n)
	}
	if n := messages(a, "nudge", "queued"); n != 0 {
		t.Errorf("A was nudged %d times", n)
	}
}
