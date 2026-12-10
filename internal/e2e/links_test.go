package e2e

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
)

// TestLinks: a task's agent adds a link with hopper link, relabels it by
// adding it again, removes it with hopper link rm, and cannot link the
// daemon's own port. The task detail the page reads follows each step.
func TestLinks(t *testing.T) {
	d := startDaemon(t,
		fakeagent.Rule{When: "link ", Steps: []fakeagent.Step{{Hopper: []string{"link", "{{rest}}"}}}},
		fakeagent.Rule{When: "relabel ", Steps: []fakeagent.Step{{Hopper: []string{"link", "{{rest}}", "--label", "Dev server"}}}},
		fakeagent.Rule{When: "unlink ", Steps: []fakeagent.Step{{Hopper: []string{"link", "rm", "{{rest}}"}}}},
		fakeagent.Rule{When: "Do not end your turn yet: rewrite the task brief", Steps: []fakeagent.Step{{Hopper: []string{
			"brief", "set", "--goal", "Link the dev server", "--status", "Working on links",
		}}}},
	)
	created := d.hopper("task", "new", "--title", "e2e: links", "--dir", t.TempDir())
	taskID := regexp.MustCompile(`Created (t-\S+):`).FindStringSubmatch(created)
	sessionID := regexp.MustCompile(`Session (s-\S+) `).FindStringSubmatch(created)
	if taskID == nil || sessionID == nil {
		t.Fatalf("hopper task new printed:\n%s", created)
	}
	task, session := taskID[1], sessionID[1]
	d.waitForEvent("the fake agent reports SessionStart", func(e event) bool {
		return e.Type == "session.started" && e.field("session") == session
	})

	const dev = "http://localhost:3000/app"
	turn := 0
	step := func(prompt string) {
		t.Helper()
		turn++
		d.hopper("send", session, prompt)
		d.waitForEvent(fmt.Sprintf("turn %d ends", turn), func(e event) bool {
			return e.Type == "session.turn_ended" && e.field("session") == session && e.field("turn") == fmt.Sprint(turn)
		})
	}
	type link struct {
		URL    string `json:"url"`
		Text   string `json:"text"`
		Source string `json:"source"`
	}
	links := func() []link {
		t.Helper()
		var detail struct {
			Links []link `json:"links"`
		}
		d.http("GET", "/v1/tasks/"+task, nil, &detail)
		return detail.Links
	}

	step("link " + dev)
	if got, want := links(), []link{{dev, "box:3000/app", "agent"}}; !slices.Equal(got, want) {
		t.Errorf("after adding: links = %+v, want %+v", got, want)
	}
	step("relabel " + dev)
	if got, want := links(), []link{{dev, "Dev server", "agent"}}; !slices.Equal(got, want) {
		t.Errorf("after relabelling: links = %+v, want %+v", got, want)
	}
	step("link http://" + d.addr + "/v1/view")
	step("unlink " + dev)
	if got := links(); len(got) != 0 {
		t.Errorf("after removing: links = %+v, want none", got)
	}

	var linkEvents []string
	for _, e := range d.events() {
		if e.Task == task && strings.HasPrefix(e.Type, "link.") {
			linkEvents = append(linkEvents, e.Type+" "+e.Detail)
		}
	}
	want := []string{
		"link.set url=" + dev + ` label="" session=` + session,
		"link.set url=" + dev + ` label="Dev server" session=` + session,
		"link.removed url=" + dev + " session=" + session,
	}
	if !slices.Equal(linkEvents, want) {
		t.Errorf("link events:\n%s\nwant:\n%s", strings.Join(linkEvents, "\n"), strings.Join(want, "\n"))
	}
	entries, err := fakeagent.ReadLog(d.agentLog)
	if err != nil {
		t.Fatal(err)
	}
	own := slices.IndexFunc(entries, func(e fakeagent.Entry) bool {
		return e.Event == "hopper" && slices.Equal(e.Argv, []string{"link", "http://" + d.addr + "/v1/view"})
	})
	if own < 0 || entries[own].Err == "" {
		t.Errorf("linking the daemon's own port did not fail: %+v", entries[max(own, 0)])
	}
}
