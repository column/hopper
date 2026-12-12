package e2e

import (
	"regexp"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
)

// TestAskAnswerBrief: a task's agent asks a question, is held to the brief
// before its turn may end, and writes it; Ben answers over HTTP; the next
// turn ends without a brief, is blocked once and marked stale, and with
// nothing left open the daemon raises a review.
func TestAskAnswerBrief(t *testing.T) {
	parallel(t)
	const (
		goal   = "- Settle on tabs or spaces for indentation\n- So every file in the repo is indented the same way"
		status = "- Asked Ben whether to use tabs or spaces\n- Next: apply his answer to every file"
	)
	d := startDaemon(t,
		fakeagent.Rule{When: "ask ", Steps: []fakeagent.Step{{Hopper: []string{"ask", "{{rest}}", "-o", "Tabs", "-o", "Spaces"}}}},
		fakeagent.Rule{When: "Do not end your turn yet: rewrite the task brief", Times: 1, Steps: []fakeagent.Step{{Hopper: []string{
			"brief", "set", "--goal", goal, "--next", "Ship it", "--status", status,
		}}}},
	)

	created := d.hopper("task", "new", "--title", "e2e: ask, answer, brief", "--dir", t.TempDir())
	taskID := regexp.MustCompile(`Created (task_\S+):`).FindStringSubmatch(created)
	sessionID := regexp.MustCompile(`Session (sess_\S+) `).FindStringSubmatch(created)
	if taskID == nil || sessionID == nil {
		t.Fatalf("hopper task new printed:\n%s", created)
	}
	task, session := taskID[1], sessionID[1]
	started := d.waitForEvent("the fake agent reports SessionStart", func(e event) bool {
		return e.Type == "session.started" && e.field("session") == session
	})
	if started.field("native_id") != "fake-"+session {
		t.Errorf("session.started = %v, want the fake agent's native ID", started)
	}

	d.hopper("send", session, "ask Tabs or spaces?")
	asked := d.waitForEvent("the agent asks", func(e event) bool {
		return e.Type == "request.raised" && strings.Contains(e.Detail, "type=question by=agent")
	})
	d.waitForEvent("turn 1 ends", func(e event) bool {
		return e.Type == "session.turn_ended" && e.field("turn") == "1"
	})
	// The agent can report SessionStart before tmux's new-session returns and
	// the launch is recorded, so session.started and session.launched come in
	// either order. The launch is recorded before `task new` returns, so it
	// comes before the turn the test sends.
	turnOne := d.events()
	wantInOrder(t, turnOne, task,
		"task.created", "session.created", "session.started",
		"session.turn_started", "request.raised", "brief.stop_blocked", "brief.updated", "session.turn_ended",
	)
	wantInOrder(t, turnOne, task, "session.created", "session.launched", "session.turn_started")

	var answer struct {
		Request struct {
			State string `json:"state"`
		} `json:"request"`
		Attempts int `json:"attempts"`
	}
	d.http("POST", "/v1/requests/"+asked.field("request")+"/answer", map[string]any{"option": 2}, &answer)
	if answer.Request.State != "answered" || answer.Attempts < 1 {
		t.Errorf("answer over HTTP = %+v", answer)
	}
	review := d.waitForEvent("the daemon raises a review", func(e event) bool {
		return e.Type == "request.raised" && strings.Contains(e.Detail, "type=review by=daemon")
	})

	events := d.events()
	wantInOrder(t, events, task,
		"request.raised", "brief.stop_blocked", "brief.updated", "session.turn_ended",
		"session.turn_started", "brief.stop_blocked", "brief.stale", "session.turn_ended", "request.raised",
	)
	if n := count(events, "request.answered"); n != 1 {
		t.Errorf("%d request.answered events, want 1", n)
	}
	if last := lastOf(events, task); last.Seq != review.Seq {
		t.Errorf("last event is %v, want the review %v", last, review)
	}

	var detail struct {
		Brief struct {
			Goal   string `json:"goal"`
			Status string `json:"status"`
		} `json:"brief"`
	}
	d.http("GET", "/v1/tasks/"+task, nil, &detail)
	if detail.Brief.Goal != goal || detail.Brief.Status != status {
		t.Errorf("brief = %+v, want the multi-line goal and status as written", detail.Brief)
	}
	if shown := d.hopper("brief", "show", task); !strings.Contains(shown, "Goal:\n"+goal+"\n\nNext: Ship it\n\nStatus:\n"+status+"\n") {
		t.Errorf("hopper brief show printed:\n%s", shown)
	}

	var view struct {
		Rows []struct {
			ID         string `json:"id"`
			State      string `json:"state"`
			BriefStale bool   `json:"brief_stale"`
		} `json:"rows"`
	}
	d.http("GET", "/v1/view", nil, &view)
	if len(view.Rows) != 1 || view.Rows[0].ID != task || view.Rows[0].State != "needs you" || !view.Rows[0].BriefStale {
		t.Errorf("view = %+v, want the task needing Ben with a stale brief", view)
	}

	entries, err := fakeagent.ReadLog(d.agentLog)
	if err != nil {
		t.Fatal(err)
	}
	var prompts, blocks []string
	for _, e := range entries {
		switch e.Event {
		case "prompt":
			prompts = append(prompts, e.Text)
		case "blocked":
			blocks = append(blocks, e.Text)
		}
	}
	if len(prompts) != 2 || !strings.Contains(prompts[1], "Ben answered your question "+asked.field("request")) || !strings.HasSuffix(prompts[1], ": 2. Spaces") {
		t.Errorf("prompts the agent received = %q", prompts)
	}
	if len(blocks) != 2 || !strings.HasPrefix(blocks[0], "Do not end your turn yet: rewrite the task brief") {
		t.Errorf("block reasons the agent received = %q", blocks)
	}
	if t.Failed() {
		t.Logf("pane:\n%s", d.pane(session))
	}
}

// wantInOrder checks that the task's events include want as a subsequence.
func wantInOrder(
	t *testing.T,
	events []event,
	task string,
	want ...string,
) {
	t.Helper()
	var got []string
	i := 0
	for _, e := range events {
		if e.Task != task {
			continue
		}
		got = append(got, e.Type)
		if i < len(want) && e.Type == want[i] {
			i++
		}
	}
	if i < len(want) {
		t.Errorf("events for %s are missing %q in order (matched %d of %d):\n%s", task, want[i], i, len(want), strings.Join(got, "\n"))
	}
}

func count(events []event, typ string) int {
	n := 0
	for _, e := range events {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func lastOf(events []event, task string) event {
	var last event
	for _, e := range events {
		if e.Task == task {
			last = e
		}
	}
	return last
}
