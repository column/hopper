package e2e

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

type viewRow struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Ticket   string `json:"ticket"`
	Title    string `json:"title"`
	Stage    string `json:"stage"`
	State    string `json:"state"`
	Reason   string `json:"reason"`
	ParentID string `json:"parent_id"`
	Branch   string `json:"branch"`
	Worktree string `json:"worktree"`
}

type chatView struct {
	Rows   []viewRow `json:"rows"`
	Chats  []string  `json:"chats"`
	Groups []struct {
		Tasks []string `json:"tasks"`
	} `json:"groups"`
}

func (v chatView) row(id string) (viewRow, bool) {
	i := slices.IndexFunc(v.Rows, func(r viewRow) bool { return r.ID == id })
	if i < 0 {
		return viewRow{}, false
	}
	return v.Rows[i], true
}

// startLinearDaemon runs a daemon on a fake Linear with the repo "hopper" as
// default, with the config's other keys after.
func startLinearDaemon(t *testing.T, fake *fakelinear.Server, extra string, rules ...fakeagent.Rule) (*daemon, *gitorigin.Origin, string) {
	t.Helper()
	origin := gitorigin.New(t)
	worktrees := filepath.Join(t.TempDir(), "worktrees")
	d := startDaemonWith(t, setup{
		rules:  rules,
		config: fmt.Sprintf("worktrees_dir: %s\ndefault_repo: hopper\nrepos:\n  hopper: {path: %s}\nlinear: {poll: 250ms}\n%s", worktrees, origin.Clone, extra),
		args:   []string{"--linear-url", fake.URL()},
		env:    []string{"LINEAR_API_KEY=lin_api_fake"},
	})
	return d, origin, worktrees
}

func (d *daemon) readySpare(not ...string) string {
	d.t.Helper()
	created := d.waitForEvent("a spare chat is made", func(e event) bool {
		return e.Type == "chat.created" && e.field("spare") == "true" && !slices.Contains(not, e.Task)
	})
	d.waitForEvent("the spare's session launches", func(e event) bool {
		return e.Type == "session.launched" && e.Task == created.Task
	})
	return created.Task
}

// allPrompts are what every session of the fake agent was sent, in order.
func (d *daemon) allPrompts() []string {
	d.t.Helper()
	entries, err := fakeagent.ReadLog(d.agentLog)
	if err != nil {
		d.t.Fatal(err)
	}
	var texts []string
	for _, e := range entries {
		if e.Event == "prompt" {
			texts = append(texts, e.Text)
		}
	}
	return texts
}

// TestChats: a spare chat waits ready; `hopper chat new` claims it and
// another spare starts. Ben's text from the page reaches the chat's agent,
// which names the chat in its brief and then promotes it: the issue is filed In Progress
// in fake Linear, the chat's worktree gets the ticket's branch, the chat is a
// task in coding, and the agent is told to carry on with the code skill.
func TestChats(t *testing.T) {
	parallel(t)
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	d, origin, worktrees := startLinearDaemon(t, fake, "spare: {repo: hopper}\n",
		fakeagent.Rule{When: "name it ", Steps: []fakeagent.Step{{Hopper: []string{
			"brief", "set", "--title", "{{rest}}", "--goal", "- Find the flaky test", "--status", "- Looking",
		}}}, Reply: "Named it {{rest}}."},
		fakeagent.Rule{When: "promote it", Steps: []fakeagent.Step{{Hopper: []string{
			"chat", "promote", "--title", "Speed up CI", "--parent", "ENG-1",
		}}}},
	)

	spare := d.readySpare()
	if out, err := d.run("chat", "new"); err == nil || !strings.Contains(out+err.Error(), "--repo is required") {
		t.Errorf("hopper chat new without --repo: %q, %v", out, err)
	}
	out := d.hopper("chat", "new", "--repo", "hopper")
	m := regexp.MustCompile(`^Chat (task_\S+) in (\S+) \(repo hopper\)\n$`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("hopper chat new printed %q", out)
	}
	chat, worktree := m[1], m[2]
	if chat != spare || worktree != filepath.Join(worktrees, "hopper", spare) {
		t.Errorf("hopper chat new opened %s in %s, want the spare %s", chat, worktree, spare)
	}
	d.waitForEvent("the spare is claimed", func(e event) bool { return e.Type == "chat.claimed" && e.Task == chat })
	next := d.readySpare(spare)

	var view chatView
	d.http("GET", "/v1/view", nil, &view)
	if !slices.Equal(view.Chats, []string{chat}) {
		t.Errorf("view chats = %v, want %s alone", view.Chats, chat)
	}
	if _, ok := view.row(next); ok {
		t.Errorf("the new spare %s is shown", next)
	}
	if r, _ := view.row(chat); r.Kind != "chat" || r.State != "needs you" || r.Reason != "Your turn" {
		t.Errorf("chat row = %+v", r)
	}
	for _, g := range view.Groups {
		if slices.Contains(g.Tasks, chat) {
			t.Errorf("the chat is in the queue's group %v", g.Tasks)
		}
	}

	var row viewRow
	d.http("POST", "/v1/tasks/"+chat+"/actions/say", map[string]string{"text": "name it Flaky CI"}, &row)
	d.waitFor("the agent names the chat", func() bool {
		var detail struct {
			Task viewRow `json:"task"`
		}
		d.http("GET", "/v1/tasks/"+chat, nil, &detail)
		return detail.Task.Title == "Flaky CI"
	})
	if !slices.Contains(d.allPrompts(), "name it Flaky CI") {
		t.Errorf("the agent got %q", d.allPrompts())
	}
	type said struct {
		By     string `json:"by"`
		Body   string `json:"body"`
		Queued bool   `json:"queued"`
	}
	var conversation []said
	d.waitFor("the agent's reply joins the conversation", func() bool {
		var detail struct {
			Conversation []said `json:"conversation"`
		}
		d.http("GET", "/v1/tasks/"+chat, nil, &detail)
		conversation = detail.Conversation
		return len(conversation) == 2
	})
	if want := []said{{By: "ben", Body: "name it Flaky CI"}, {By: "agent", Body: "Named it Flaky CI."}}; !slices.Equal(conversation, want) {
		t.Errorf("conversation = %+v, want %+v", conversation, want)
	}

	d.http("POST", "/v1/tasks/"+chat+"/actions/say", map[string]string{"text": "promote it"}, &row)
	promoted := d.waitForEvent("the chat becomes ENG-2", func(e event) bool {
		return e.Type == "task.updated" && e.Task == chat && e.field("ticket") == "ENG-2"
	})
	if promoted.field("stage") != "coding" || promoted.field("kind") != "" || promoted.field("branch") != "eng-2-speed-up-ci" {
		t.Errorf("promoted = %v", promoted)
	}
	issue, ok := fake.Issue("ENG-2")
	if !ok || issue.State != "In Progress" || issue.Parent != "ENG-1" || issue.Title != "Speed up CI" {
		t.Errorf("ENG-2 in fake Linear = %+v, %t", issue, ok)
	}
	if got := origin.Git(worktree, "rev-parse", "--abbrev-ref", "HEAD"); got != "eng-2-speed-up-ci" {
		t.Errorf("the chat's worktree is on %q", got)
	}
	d.waitFor("the agent is told it is ENG-2", func() bool {
		return slices.ContainsFunc(d.allPrompts(), func(p string) bool { return strings.HasPrefix(p, "This chat is now ENG-2") })
	})
	d.http("GET", "/v1/view", nil, &view)
	if len(view.Chats) != 0 {
		t.Errorf("chats after the promotion = %v", view.Chats)
	}
	if r, _ := view.row(chat); r.Kind != "task" || r.Stage != "coding" || r.Ticket != "ENG-2" {
		t.Errorf("promoted row = %+v", r)
	}
	if created := fake.Created(); !slices.Equal(created, []string{"ENG-2"}) {
		t.Errorf("fake Linear created %v", created)
	}
}

// TestCloseChat: Ben closes one chat with `hopper chat close` and another
// from the page. Each chat's session ends, its worktree goes and it leaves the
// view; a task is not closed as a chat.
func TestCloseChat(t *testing.T) {
	parallel(t)
	fake := fakelinear.New(t)
	d, _, worktrees := startLinearDaemon(t, fake, "")

	out := d.hopper("chat", "new", "--repo", "hopper")
	m := regexp.MustCompile(`^Chat (task_\S+) in `).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("hopper chat new printed %q", out)
	}
	byCLI := m[1]
	var row viewRow
	d.http("POST", "/v1/tasks", map[string]string{"kind": "chat", "repo": "hopper"}, &row)
	byPage := row.ID
	for _, id := range []string{byCLI, byPage} {
		d.waitForEvent("the chat's session launches", func(e event) bool { return e.Type == "session.launched" && e.Task == id })
	}

	if got := d.hopper("chat", "close", byCLI); got != "Closed chat "+byCLI+"\n" {
		t.Errorf("hopper chat close printed %q", got)
	}
	d.http("POST", "/v1/chats/"+byPage+"/close", nil, &row)
	for _, id := range []string{byCLI, byPage} {
		d.waitForEvent("the chat's session ends", func(e event) bool { return e.Type == "session.ended" && e.Task == id })
		d.waitForEvent("the chat's row is deleted", func(e event) bool { return e.Type == "chat.deleted" && e.Task == id })
		if _, err := os.Stat(filepath.Join(worktrees, "hopper", id)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the worktree of %s is still there: %v", id, err)
		}
	}
	var view chatView
	d.http("GET", "/v1/view", nil, &view)
	if len(view.Chats) != 0 {
		t.Errorf("chats after closing both = %v", view.Chats)
	}

	m = regexp.MustCompile(`^Queued (task_\S+):`).FindStringSubmatch(d.hopper("task", "new", "--title", "A task", "--repo", "hopper"))
	if m == nil {
		t.Fatal("hopper task new printed no task")
	}
	task := m[1]
	if _, err := d.run("chat", "close", task); err == nil || !strings.Contains(err.Error(), "only chats are closed this way") {
		t.Errorf("closing a task as a chat: %v", err)
	}
}

// TestQuickTask: Ben files a quick task under a tracked parent from the page.
// The issue is filed in Todo and its task queued in the same call; it starts,
// and later ingest passes make no second task of the ticket.
func TestQuickTask(t *testing.T) {
	parallel(t)
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	d, _, _ := startLinearDaemon(t, fake, "")
	d.hopper("parent", "track", "ENG-1")

	var row viewRow
	d.http("POST", "/v1/tasks", map[string]string{"kind": "task", "title": "Fix the flake", "text": "It fails on linux.", "parent": "ENG-1", "repo": "hopper"}, &row)
	if row.Ticket != "ENG-2" || row.Title != "Fix the flake" || row.ParentID == "" {
		t.Errorf("quick task row = %+v", row)
	}
	issue, _ := fake.Issue("ENG-2")
	if issue.Parent != "ENG-1" || issue.Description != "It fails on linux." {
		t.Errorf("ENG-2 in fake Linear = %+v", issue)
	}
	d.waitForEvent("the quick task's session launches", func(e event) bool {
		return e.Type == "session.launched" && e.Task == row.ID
	})
	d.waitFor("ENG-2 moves to In Progress", func() bool { return fake.State("ENG-2") == "In Progress" })
	if moves := fake.Moves(); !slices.Contains(moves, fakelinear.Move{Identifier: "ENG-2", From: "Todo", To: "In Progress"}) {
		t.Errorf("moves = %+v; want ENG-2 filed in Todo", moves)
	}

	listings := func() int {
		n := 0
		for _, op := range fake.Ops() {
			if op == "IssueChildren" {
				n++
			}
		}
		return n
	}
	after := listings()
	d.waitFor("two more ingest passes", func() bool { return listings() >= after+2 })
	var made []string
	for _, e := range d.events() {
		if e.Type == "task.created" {
			made = append(made, e.field("ticket"))
		}
	}
	if !slices.Equal(made, []string{"ENG-2"}) {
		t.Errorf("tasks were made for %v, want ENG-2 once", made)
	}
	if created := fake.Created(); !slices.Equal(created, []string{"ENG-2"}) {
		t.Errorf("fake Linear created %v", created)
	}
}
