package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// TestCodexBriefEnforced: with the coder set to Codex, a queued task starts
// the fake agent speaking Codex's hook format with the hooks hopper wrote to
// $CODEX_HOME/hooks.json. The daemon records the thread ID from SessionStart
// and delivers the coder's first message. A turn that ends without a brief is
// blocked once with the brief command; Codex's continuation
// (stop_hook_active) is not blocked again, and the brief is marked stale.
func TestCodexBriefEnforced(t *testing.T) {
	parallel(t)
	origin := gitorigin.New(t)
	worktrees := filepath.Join(t.TempDir(), "worktrees")
	d := startDaemonWith(t, setup{config: fmt.Sprintf(`worktrees_dir: %s
default_repo: hopper
repos:
  hopper: {path: %s}
agents:
  coder: {harness: codex, model: gpt-5}
`, worktrees, origin.Clone)})

	queued := d.hopper("task", "new", "--title", "e2e: codex brief", "--repo", "hopper")
	if !strings.HasPrefix(queued, "Queued t-") {
		t.Fatalf("hopper task new printed:\n%s", queued)
	}
	task := strings.TrimSuffix(strings.Fields(queued)[1], ":")
	started := d.waitForEvent("the fake Codex reports SessionStart", func(e event) bool {
		return e.Type == "session.started" && e.Task == task
	})
	session := started.field("session")
	if started.field("harness") != "codex" || started.field("native_id") != "fake-"+session {
		t.Errorf("session.started = %v, want a Codex session with the fake's thread ID", started)
	}

	d.waitForEvent("turn 1, the first message's, ends", func(e event) bool {
		return e.Type == "session.turn_ended" && e.field("session") == session && e.field("turn") == "1"
	})

	// SessionStart can land before tmux's new-session returns, so
	// session.launched is not ordered against session.started.
	events := d.events()
	wantInOrder(t, events, task,
		"task.created", "agent.set", "agent.set", "message.queued", "session.created", "session.started",
		"session.turn_started", "brief.stop_blocked", "brief.stale", "session.turn_ended",
	)
	// The delivery is recorded once the send is confirmed, by which time the
	// turn it started may have begun.
	wantInOrder(t, events, task, "message.queued", "session.started", "message.delivered")
	var agents []string
	for _, e := range events {
		if e.Task == task && e.Type == "agent.set" {
			agents = append(agents, e.Detail)
		}
	}
	if want := []string{"role=main harness=codex model=gpt-5", "role=review harness=claude model="}; !slices.Equal(agents, want) {
		t.Errorf("agent rows = %q, want %q", agents, want)
	}
	if n := count(events, "brief.stop_blocked"); n != 1 {
		t.Errorf("%d brief.stop_blocked events, want 1", n)
	}

	// The agent logs a hook once it returns, after the daemon recorded what
	// it reported.
	var entries []fakeagent.Entry
	d.waitFor("the fake agent logs both Stop hooks", func() bool {
		var err error
		if entries, err = fakeagent.ReadLog(d.agentLog); err != nil {
			t.Fatal(err)
		}
		stops := 0
		for _, e := range entries {
			if e.Event == "hook" && e.Hook == "Stop" {
				stops++
			}
		}
		return stops >= 2
	})
	start := entries[0]
	if start.Event != "start" || start.Model != "gpt-5" || start.HooksFrom != filepath.Join(d.codexHome, "hooks.json") {
		t.Errorf("start = %+v, want model gpt-5 and hooks from $CODEX_HOME", start)
	}
	argv := strings.Join(start.Argv, " ")
	for _, flag := range []string{"--enable hooks", "--dangerously-bypass-hook-trust", "--dangerously-bypass-approvals-and-sandbox", "--model gpt-5"} {
		if !strings.Contains(argv, flag) {
			t.Errorf("launched with %q, missing %s", argv, flag)
		}
	}
	var blocks, prompts []string
	var stops []fakeagent.Entry
	for _, e := range entries {
		switch {
		case e.Event == "prompt":
			prompts = append(prompts, e.Text)
		case e.Event == "blocked":
			blocks = append(blocks, e.Text)
		case e.Event == "hook" && e.Hook == "Stop":
			stops = append(stops, e)
		}
	}
	if len(blocks) != 1 || !strings.HasPrefix(blocks[0], "Do not end your turn yet: rewrite the task brief") || !strings.Contains(blocks[0], "hopper brief set --goal") {
		t.Errorf("block reasons the agent received = %q, want one with the brief command", blocks)
	}
	if len(prompts) != 1 || !strings.HasPrefix(prompts[0], "Implement e2e: codex brief\n") || !strings.Contains(prompts[0], "Use the `code` skill.") {
		t.Errorf("prompts = %q, want only the first message, which names the task and the code skill", prompts)
	}
	if len(stops) != 2 {
		t.Fatalf("%d Stop hooks, want 2: %+v", len(stops), stops)
	}
	for i, wantActive := range []bool{false, true} {
		var p struct {
			StopHookActive bool   `json:"stop_hook_active"`
			TurnID         string `json:"turn_id"`
		}
		if err := json.Unmarshal([]byte(stops[i].Text), &p); err != nil {
			t.Fatalf("Stop payload %q: %v", stops[i].Text, err)
		}
		if p.StopHookActive != wantActive || p.TurnID != "turn-1" {
			t.Errorf("Stop %d payload = %s", i+1, stops[i].Text)
		}
	}
	if !strings.Contains(stops[0].Output, `"decision":"block"`) || stops[1].Output != "" {
		t.Errorf("Stop outputs = %q, %q; want a block, then nothing", stops[0].Output, stops[1].Output)
	}

	if slices.ContainsFunc(entries, func(e fakeagent.Entry) bool { return e.Event == "trust_prompt" }) {
		t.Error("the fake Codex stopped at its trust prompt: hopper did not trust the worktree")
	}
	config, err := os.ReadFile(filepath.Join(d.codexHome, "config.toml"))
	if err != nil || !strings.Contains(string(config), `trust_level = "trusted"`) {
		t.Errorf("$CODEX_HOME/config.toml = %q, %v; want the worktree trusted", config, err)
	}
	if _, err := os.Stat(filepath.Join(d.userHome, ".agents", "skills", "hopper", "SKILL.md")); err != nil {
		t.Errorf("hopper's skill is not in ~/.agents/skills: %v", err)
	}
	if t.Failed() {
		t.Logf("pane:\n%s", d.pane(session))
	}
}
