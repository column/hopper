package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
)

type question struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Answer string `json:"answer"`
	State  string `json:"state"`
}

// TestBenAsksTheCoder: Ben asks the coder three questions over HTTP. The
// first arrives mid-turn and waits for the turn to end; the second reaches an
// idle coder at once; the coder leaves the third unanswered, so hopper keeps
// its turn going once and it answers then. Each answer is the markdown the
// coder wrote, and every step is a question event in hopper events.
func TestBenAsksTheCoder(t *testing.T) {
	parallel(t)
	dir := t.TempDir()
	release := filepath.Join(dir, "release")
	brief := fakeagent.Step{Hopper: []string{"brief", "set", "--goal", "Answer Ben", "--status", "Answering"}}
	answer := func(body string) []fakeagent.Step {
		return []fakeagent.Step{
			{Write: &fakeagent.Write{Path: "answer.md", Text: body}},
			{Hopper: []string{"answer", "{{question1}}", "--body-file", "answer.md"}},
		}
	}
	const (
		region    = "The bucket is in **us-west-2**.\n\n- See [the console](https://example.com/s3)."
		retention = "30 days, set in `bucket.tf`."
		owner     = "The data platform team owns it."
	)
	d := startDaemon(t,
		fakeagent.Rule{When: "work slowly", Steps: []fakeagent.Step{
			{Run: []string{"sh", "-c", "until [ -e " + release + " ]; do sleep 0.1; done"}},
			brief,
		}},
		fakeagent.Rule{When: "Ben asks", Times: 1, Steps: append(answer(region), brief)},
		fakeagent.Rule{When: "Ben asks", Times: 1, Steps: append(answer(retention), brief)},
		fakeagent.Rule{When: "Ben asks", Steps: []fakeagent.Step{brief}},
		fakeagent.Rule{When: "Before you end your turn, answer Ben's question", Steps: answer(owner)},
		fakeagent.Rule{When: "Do not end your turn yet: rewrite the task brief", Steps: []fakeagent.Step{brief}},
	)
	created := d.hopper("task", "new", "--title", "e2e: questions", "--dir", dir)
	taskID := regexp.MustCompile(`Created (t-\S+):`).FindStringSubmatch(created)
	sessionID := regexp.MustCompile(`Session (s-\S+) `).FindStringSubmatch(created)
	if taskID == nil || sessionID == nil {
		t.Fatalf("hopper task new printed:\n%s", created)
	}
	task, session := taskID[1], sessionID[1]
	d.waitForEvent("the fake agent reports SessionStart", func(e event) bool {
		return e.Type == "session.started" && e.field("session") == session
	})

	questions := func() []question {
		t.Helper()
		var detail struct {
			Questions []question `json:"questions"`
		}
		d.http("GET", "/v1/tasks/"+task, nil, &detail)
		return detail.Questions
	}
	ask := func(text string) question {
		t.Helper()
		d.http("POST", "/v1/tasks/"+task+"/actions/ask", map[string]string{"text": text}, nil)
		qs := questions()
		if len(qs) == 0 || qs[len(qs)-1].Text != text {
			t.Fatalf("questions after asking %q: %+v", text, qs)
		}
		return qs[len(qs)-1]
	}
	answered := func(q question) {
		t.Helper()
		d.waitForEvent(q.ID+" is answered", func(e event) bool {
			return e.Type == "question.answered" && e.field("question") == q.ID
		})
	}

	d.hopper("send", session, "work slowly")
	first := ask("Which region is the bucket in?")
	if first.State != "queued" {
		t.Errorf("a question asked mid-turn is %q, want queued", first.State)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	answered(first)

	second := ask("And its retention?")
	answered(second)

	third := ask("Who owns it?")
	answered(third)

	got := questions()
	want := []question{
		{first.ID, "Which region is the bucket in?", region, "answered"},
		{second.ID, "And its retention?", retention, "answered"},
		{third.ID, "Who owns it?", owner, "answered"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("questions:\n%+v\nwant:\n%+v", got, want)
	}

	var events []string
	for _, e := range d.events() {
		if e.Task == task && strings.HasPrefix(e.Type, "question.") {
			events = append(events, e.Type+" "+e.field("question"))
		}
	}
	wantEvents := []string{
		"question.asked " + first.ID,
		"question.answered " + first.ID,
		"question.asked " + second.ID,
		"question.answered " + second.ID,
		"question.asked " + third.ID,
		"question.reminded " + third.ID,
		"question.answered " + third.ID,
	}
	if !slices.Equal(events, wantEvents) {
		t.Errorf("question events:\n%s\nwant:\n%s", strings.Join(events, "\n"), strings.Join(wantEvents, "\n"))
	}

	entries, err := fakeagent.ReadLog(d.agentLog)
	if err != nil {
		t.Fatal(err)
	}
	var reminders int
	for _, e := range entries {
		if e.Event == "blocked" && strings.Contains(e.Text, "answer Ben's question") {
			reminders++
			if !strings.Contains(e.Text, third.ID+": Who owns it?") {
				t.Errorf("reminder does not name the question:\n%s", e.Text)
			}
		}
	}
	if reminders != 1 {
		t.Errorf("the coder was reminded %d times, want once", reminders)
	}
}
