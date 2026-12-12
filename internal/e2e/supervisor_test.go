package e2e

import (
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
)

// newDirTask starts a task in a scratch directory and returns its ID and
// its first session's, once the fake agent has reported SessionStart.
func (d *daemon) newDirTask(title string) (string, string) {
	d.t.Helper()
	created := d.hopper("task", "new", "--title", title, "--dir", d.t.TempDir())
	taskID := regexp.MustCompile(`Created (task_\S+):`).FindStringSubmatch(created)
	sessionID := regexp.MustCompile(`Session (sess_\S+) `).FindStringSubmatch(created)
	if taskID == nil || sessionID == nil {
		d.t.Fatalf("hopper task new printed:\n%s", created)
	}
	d.waitForEvent("the fake agent reports SessionStart", func(e event) bool {
		return e.Type == "session.started" && e.field("session") == sessionID[1]
	})
	return taskID[1], sessionID[1]
}

// kill ends a session's tmux session, as a crash or a reboot would.
func (d *daemon) kill(session string) {
	d.t.Helper()
	if out, err := exec.Command("tmux", "-L", d.tmuxServer, "kill-session", "-t", "="+session).CombinedOutput(); err != nil {
		d.t.Fatalf("kill %s: %s: %v", session, out, err)
	}
}

// replacementOf waits for the session the supervisor starts in place of
// dead, resuming its conversation, and returns its ID.
func (d *daemon) replacementOf(dead string) string {
	d.t.Helper()
	started := d.waitForEvent("a replacement for "+dead+" reports SessionStart", func(e event) bool {
		return e.Type == "session.started" && e.field("resumed_from") == dead
	})
	return started.field("session")
}

// promptsOf are the texts the fake agent took as prompts in session native.
// A prompt's entry does not name its session, so it is taken as the latest
// started one's: these tests run one agent at a time.
func (d *daemon) promptsOf(native string) []string {
	d.t.Helper()
	entries, err := fakeagent.ReadLog(d.agentLog)
	if err != nil {
		d.t.Fatal(err)
	}
	var (
		texts   []string
		current string
	)
	for _, e := range entries {
		switch {
		case e.Event == "start":
			current = e.Session
		case e.Event == "prompt" && current == native:
			texts = append(texts, e.Text)
		}
	}
	return texts
}

func (d *daemon) waitForPrompt(native, prefix string) {
	d.t.Helper()
	d.waitFor("session "+native+" takes a prompt starting "+prefix, func() bool {
		return slices.ContainsFunc(d.promptsOf(native), func(p string) bool { return strings.HasPrefix(p, prefix) })
	})
}

func (d *daemon) starts() []fakeagent.Entry {
	d.t.Helper()
	entries, err := fakeagent.ReadLog(d.agentLog)
	if err != nil {
		d.t.Fatal(err)
	}
	return slices.DeleteFunc(entries, func(e fakeagent.Entry) bool { return e.Event != "start" })
}

// TestSupervisor: a coder killed mid-turn is replaced by a session that
// resumes its conversation and is told it was interrupted. Three deaths
// within a minute of their starts raise an error and nothing more starts;
// Retry starts the coder again.
func TestSupervisor(t *testing.T) {
	parallel(t)
	d := startDaemonWith(t, setup{
		rules: []fakeagent.Rule{
			{When: "work on it", Hang: true},
			{When: "You were interrupted", Hang: true},
		},
		config: "supervisor: {max_failures: 3, start_stagger: 100ms}\n",
	})
	task, first := d.newDirTask("e2e: supervisor")
	d.hopper("send", first, "work on it")
	d.waitForEvent("the coder's turn runs", func(e event) bool {
		return e.Type == "session.turn_started" && e.field("session") == first
	})

	d.kill(first)
	second := d.replacementOf(first)
	native := "fake-" + first
	d.waitForPrompt(native, "You were interrupted")
	resumed := d.starts()
	if last := resumed[len(resumed)-1]; last.Resume != native || last.Session != native {
		t.Errorf("replacement start = %+v, want it to resume %s", last, native)
	}
	for _, s := range resumed {
		if slices.Contains(s.Argv, "--continue") {
			t.Errorf("a session started with --continue: %q", s.Argv)
		}
	}

	d.kill(second)
	third := d.replacementOf(second)
	d.waitFor("the third session takes the interruption", func() bool {
		n := 0
		for _, p := range d.promptsOf(native) {
			if strings.HasPrefix(p, "You were interrupted") {
				n++
			}
		}
		return n == 2
	})
	d.kill(third)
	raised := d.waitForEvent("the daemon raises an error", func(e event) bool {
		return e.Type == "request.raised" && e.Task == task && strings.Contains(e.Detail, "type=error by=daemon")
	})
	if !strings.Contains(raised.Detail, "The coder's session "+third) {
		t.Errorf("error = %s, want it to name the last session", raised.Detail)
	}
	d.waitForEvent("the third failure is counted", func(e event) bool {
		return e.Type == "agent.updated" && e.Task == task && e.field("fail_count") == "3"
	})
	if n := len(d.starts()); n != 3 {
		t.Errorf("%d sessions started, want 3: none after the error", n)
	}

	d.hopper("answer", raised.field("request"), "1")
	fourth := d.replacementOf(third)
	d.waitForPrompt(native, "You were interrupted")
	if n := len(d.starts()); n != 4 {
		t.Errorf("%d sessions started after Retry, want 4", n)
	}
	if t.Failed() {
		t.Logf("pane:\n%s", d.pane(fourth))
	}
}

// launch is how a session's pane was started: on the daemon's tmux server,
// the binary it runs and the HOPPER_HOME it has.
type launch struct {
	bin, home string
}

func (d *daemon) launchOf(session string) launch {
	d.t.Helper()
	target := "=" + session
	cmd, err := exec.Command("tmux", "-L", d.tmuxServer, "display-message", "-p", "-t", target+":", "#{pane_start_command}").Output()
	if err != nil {
		d.t.Fatalf("session %s is not on the daemon's tmux server %s: %v", session, d.tmuxServer, err)
	}
	env, err := exec.Command("tmux", "-L", d.tmuxServer, "show-environment", "-t", target, "HOPPER_HOME").Output()
	if err != nil {
		d.t.Fatalf("show-environment for %s: %v", session, err)
	}
	fields := strings.Fields(strings.Trim(strings.TrimSpace(string(cmd)), `"`))
	if len(fields) == 0 {
		d.t.Fatalf("session %s has no start command", session)
	}
	return launch{bin: fields[0], home: strings.TrimPrefix(strings.TrimSpace(string(env)), "HOPPER_HOME=")}
}

// TestSwitchCoder: switching a coder on Claude's format to Codex mid-task
// stops the Claude session and starts a Codex one that receives the brief,
// not the old conversation. The page's restart action starts it again from
// the brief on the same harness, and its switch puts Claude back.
func TestSwitchCoder(t *testing.T) {
	parallel(t)
	d := startDaemon(t)
	task, first := d.newDirTask("e2e: switch coder")
	fresh := d.launchOf(first)
	if fresh.home != d.home {
		t.Fatalf("a fresh session's HOPPER_HOME = %q, want %q", fresh.home, d.home)
	}
	if _, err := d.runAs([]string{"HOPPER_SESSION=" + first}, "brief", "set",
		"--goal", "Teach hopper to switch harness", "--next", "Finish the switch", "--status", "Half done"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.runAs([]string{"HOPPER_SESSION=" + first}, "todo", "add", "Finish the switch"); err != nil {
		t.Fatal(err)
	}

	out := d.hopper("task", "agent", task, "--role", "main", "--harness", "codex", "--model", "gpt-5")
	started := regexp.MustCompile(`Started (sess_\S+) \(main codex\)`).FindStringSubmatch(out)
	if started == nil || !regexp.MustCompile(`main\s+codex\s+gpt-5`).MatchString(out) {
		t.Fatalf("hopper task agent printed:\n%s", out)
	}
	second := started[1]
	d.waitForEvent("the Claude session ends", func(e event) bool {
		return e.Type == "session.ended" && e.field("session") == first
	})
	reported := d.waitForEvent("the Codex session reports SessionStart", func(e event) bool {
		return e.Type == "session.started" && e.field("session") == second
	})
	if reported.field("harness") != "codex" || reported.field("resumed_from") != "" {
		t.Errorf("session.started = %v, want a fresh Codex session", reported)
	}
	d.waitForPrompt("fake-"+second, "You are taking over as the coder")
	if got := d.launchOf(second); got != fresh {
		t.Errorf("the switched session was launched as %+v, want %+v like a fresh one", got, fresh)
	}
	handoff := d.promptsOf("fake-" + second)[0]
	for _, want := range []string{"Goal: Teach hopper to switch harness", "Status: Half done", "- Finish the switch"} {
		if !strings.Contains(handoff, want) {
			t.Errorf("the Codex session's first prompt %q lacks %q", handoff, want)
		}
	}
	starts := d.starts()
	if last := starts[len(starts)-1]; last.Resume != "" || last.Model != "gpt-5" {
		t.Errorf("Codex start = %+v, want gpt-5 and no resume", last)
	}

	var detail struct {
		Agents []struct {
			Role    string `json:"role"`
			Harness string `json:"harness"`
			Model   string `json:"model"`
			State   string `json:"state"`
			Session *struct {
				ID string `json:"id"`
			} `json:"session"`
		} `json:"agents"`
		Harnesses []string `json:"harnesses"`
	}
	d.http("GET", "/v1/tasks/"+task, nil, &detail)
	coder := detail.Agents[0]
	if coder.Role != "main" || coder.Harness != "codex" || coder.Model != "gpt-5" || coder.Session == nil || coder.Session.ID != second {
		t.Errorf("task page agents = %+v, want the coder on codex in %s", detail.Agents, second)
	}
	if !slices.Equal(detail.Harnesses, []string{"claude", "codex"}) {
		t.Errorf("harnesses = %q", detail.Harnesses)
	}

	var restarted struct {
		Started []struct {
			ID      string `json:"id"`
			Harness string `json:"harness"`
		} `json:"started"`
	}
	d.http("POST", "/v1/tasks/"+task+"/actions/restart", map[string]any{}, &restarted)
	if len(restarted.Started) != 1 || restarted.Started[0].Harness != "codex" {
		t.Fatalf("restart started %+v, want one Codex session", restarted.Started)
	}
	third := restarted.Started[0].ID
	d.waitForPrompt("fake-"+third, "You are taking over as the coder")
	if got := d.launchOf(third); got != fresh {
		t.Errorf("the restarted session was launched as %+v, want %+v like a fresh one", got, fresh)
	}

	var switched struct {
		Started []struct {
			ID      string `json:"id"`
			Harness string `json:"harness"`
		} `json:"started"`
	}
	d.http("POST", "/v1/tasks/"+task+"/actions/agent", map[string]any{"role": "main", "harness": "claude"}, &switched)
	if len(switched.Started) != 1 || switched.Started[0].Harness != "claude" {
		t.Fatalf("the page's switch started %+v, want one Claude session", switched.Started)
	}
	d.waitForPrompt("fake-"+switched.Started[0].ID, "You are taking over as the coder")
	if got := d.launchOf(switched.Started[0].ID); got != fresh {
		t.Errorf("the page's switch launched %+v, want %+v like a fresh one", got, fresh)
	}
}
