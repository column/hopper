package harness

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/skills"
)

func TestParseClaudeHook(t *testing.T) {
	tests := []struct {
		event   string
		payload string
		want    Signal
	}{
		{"SessionStart", `{"session_id":"n-1","source":"startup"}`, Signal{Kind: SignalSessionStarted, NativeID: "n-1"}},
		{"UserPromptSubmit", `{"session_id":"n-1","prompt":"say hi"}`, Signal{Kind: SignalTurnStarted, NativeID: "n-1", Prompt: "say hi"}},
		{"Stop", `{"session_id":"n-1","stop_hook_active":false}`, Signal{Kind: SignalTurnEnded, NativeID: "n-1", CanBlock: true}},
		{"StopFailure", `{"session_id":"n-1"}`, Signal{Kind: SignalTurnEnded, NativeID: "n-1"}},
		{"PermissionRequest", `{"session_id":"n-1","tool_name":"Bash"}`, Signal{Kind: SignalPermissionRequested, NativeID: "n-1"}},
		{"SessionEnd", `{"session_id":"n-1","reason":"other"}`, Signal{Kind: SignalSessionEnded, NativeID: "n-1", Reason: "other"}},
		{"SessionEnd", `{"session_id":"n-1","reason":"clear"}`, Signal{Kind: SignalIgnored, NativeID: "n-1", Reason: "clear"}},
		{"Stop", ``, Signal{Kind: SignalTurnEnded, CanBlock: true}},
	}
	for _, tt := range tests {
		t.Run(tt.event+" "+tt.payload, func(t *testing.T) {
			got, err := ParseClaudeHook(tt.event, []byte(tt.payload))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}

	if _, err := ParseClaudeHook("PreToolUse", nil); !errors.Is(err, ErrUnknownHook) {
		t.Errorf("unknown event: got %v, want ErrUnknownHook", err)
	}
	if _, err := ParseClaudeHook("Stop", []byte("not json")); err == nil {
		t.Error("bad payload: got nil error")
	}
}

func TestClaudeSettingsHooksRunHopperWithTheEvent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "it's a dir")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, "calls")
	hopper := filepath.Join(dir, "hopper")
	script := "#!/bin/sh\necho \"$*\" >> \"$(dirname \"$0\")/calls\"\n"
	if err := os.WriteFile(hopper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	settingsPath := filepath.Join(dir, "claude-settings.json")
	if err := WriteClaudeSettings(settingsPath, hopper); err != nil {
		t.Fatalf("write settings: %v", err)
	}
	var settings struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
				Timeout int    `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if len(settings.Hooks) != len(claudeHooks) {
		t.Errorf("settings register %d hooks, want %d", len(settings.Hooks), len(claudeHooks))
	}
	for event := range claudeHooks {
		groups := settings.Hooks[event]
		if len(groups) != 1 || len(groups[0].Hooks) != 1 {
			t.Fatalf("%s: got %+v, want one command", event, groups)
		}
		h := groups[0].Hooks[0]
		if h.Type != "command" || h.Timeout != hookTimeoutSeconds {
			t.Errorf("%s: got %+v", event, h)
		}
		if out, err := exec.Command("sh", "-c", h.Command).CombinedOutput(); err != nil {
			t.Fatalf("%s: run %q: %s: %v", event, h.Command, out, err)
		}
	}
	calls, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	for event := range claudeHooks {
		if !strings.Contains(string(calls), "hook "+event+"\n") {
			t.Errorf("hook %s never ran hopper; calls:\n%s", event, calls)
		}
	}
}

func TestTrustClaudeFolderKeepsEverythingElse(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".claude.json")
	original := `{
  "numStartups": 7,
  "projects": {
    "/other": {"hasTrustDialogAccepted": true},
    "/repo": {"allowedTools": ["Bash"], "hasTrustDialogAccepted": false}
  }
}`
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"/repo", "/new", "/repo"} {
		if err := TrustClaudeFolder(path, dir); err != nil {
			t.Fatalf("trust %s: %v", dir, err)
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		NumStartups int                       `json:"numStartups"`
		Projects    map[string]map[string]any `json:"projects"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.NumStartups != 7 {
		t.Errorf("numStartups = %d, want 7", got.NumStartups)
	}
	for _, dir := range []string{"/repo", "/new", "/other"} {
		if got.Projects[dir]["hasTrustDialogAccepted"] != true {
			t.Errorf("%s not trusted: %v", dir, got.Projects[dir])
		}
	}
	if tools, _ := got.Projects["/repo"]["allowedTools"].([]any); len(tools) != 1 {
		t.Errorf("/repo lost its allowedTools: %v", got.Projects["/repo"])
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v, %v; want 0644 kept", info.Mode().Perm(), err)
	}
}

func TestTrustClaudeFolderCreatesAMissingConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".claude.json")
	if err := TrustClaudeFolder(path, "/repo"); err != nil {
		t.Fatalf("trust: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), `"hasTrustDialogAccepted": true`) {
		t.Errorf("config = %s, %v", data, err)
	}
}

func TestDialogOnScreenKnowsClaudesTrustDialog(t *testing.T) {
	screen := "/home/bdoyle/worktrees/column/ENG-39256\n\n> 1. Yes, I trust this folder and its repository\n"
	if got := DialogOnScreen(screen); got != "Claude Code's folder trust dialog" {
		t.Errorf("trust dialog screen = %q", got)
	}
	if got := DialogOnScreen("> \n  ? for shortcuts"); got != "" {
		t.Errorf("prompt screen = %q, want none", got)
	}
}

func TestClaudeStopBlockIsClaudesBlockDecision(t *testing.T) {
	out, err := ClaudeStopBlock("run `hopper brief set` first")
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	var got struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode %s: %v", out, err)
	}
	if got.Decision != "block" || got.Reason != "run `hopper brief set` first" {
		t.Errorf("got %+v", got)
	}
}

func TestInstallClaudeSkillsWritesEachSkill(t *testing.T) {
	root := t.TempDir()
	stale := filepath.Join(root, ".claude", "skills", "hopper", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(stale), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := InstallClaudeSkills(root, skills.FS); err != nil {
		t.Fatalf("install: %v", err)
	}
	data, err := os.ReadFile(stale)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "---\nname: hopper\n") {
		t.Errorf("hopper skill not replaced; starts %q", data[:min(len(data), 40)])
	}
	if _, err := os.Stat(filepath.Join(root, ".claude", "skills", "hopper", "references", "events.md")); err != nil {
		t.Errorf("hopper skill's references not installed: %v", err)
	}
}

func TestClaudeCommandAddsModelAndResumeWhenSet(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	base := Launch{Command: []string{bin, "--script", "s.json"}, SettingsPath: "/h/claude-settings.json", SkillsRoot: "/h/claude"}
	fixed := []string{bin, "--script", "s.json", "--dangerously-skip-permissions", "--settings", "/h/claude-settings.json", "--add-dir", "/h/claude"}
	tests := []struct {
		name   string
		launch func(Launch) Launch
		want   []string
	}{
		{"neither", func(l Launch) Launch { return l }, fixed},
		{"model", func(l Launch) Launch { l.Model = "opus"; return l }, append(slices.Clone(fixed), "--model", "opus")},
		{"resume", func(l Launch) Launch { l.ResumeID = "n-1"; return l }, append(slices.Clone(fixed), "--resume", "n-1")},
		{"both", func(l Launch) Launch { l.Model, l.ResumeID = "opus", "n-1"; return l }, append(slices.Clone(fixed), "--model", "opus", "--resume", "n-1")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ClaudeCommand(tt.launch(base))
			if err != nil {
				t.Fatalf("command: %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q\nwant %q", got, tt.want)
			}
		})
	}

	if _, err := ClaudeCommand(Launch{Command: []string{filepath.Join(dir, "missing")}}); err == nil {
		t.Error("a command that does not exist: got nil error")
	}
}

func TestPrepareClaudeWritesUnderHome(t *testing.T) {
	home := t.TempDir()
	l, err := PrepareClaude(home, "/usr/local/bin/hopper")
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if l.SettingsPath != filepath.Join(home, "claude-settings.json") || l.SkillsRoot != filepath.Join(home, "claude") {
		t.Errorf("launch = %+v", l)
	}
	for _, path := range []string{l.SettingsPath, filepath.Join(l.SkillsRoot, ".claude", "skills", "hopper", "SKILL.md")} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("not written: %v", err)
		}
	}
}

func TestLookupKnowsClaudeAndCodex(t *testing.T) {
	for _, name := range []string{Claude, Codex} {
		kind, err := Lookup(name)
		if err != nil {
			t.Fatalf("lookup %s: %v", name, err)
		}
		if kind.Name != name || kind.Prepare == nil || kind.Trust == nil || kind.Command == nil || kind.ParseHook == nil || kind.StopBlock == nil {
			t.Errorf("%s kind is incomplete: %+v", name, kind)
		}
	}
	if _, err := Lookup("gemini"); !errors.Is(err, ErrUnknownHarness) {
		t.Errorf("gemini: got %v, want ErrUnknownHarness", err)
	}
	if got := Names(); !slices.Equal(got, []string{Claude, Codex}) {
		t.Errorf("names = %q", got)
	}
}
