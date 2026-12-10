package harness

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseCodexHook(t *testing.T) {
	tests := []struct {
		event   string
		payload string
		want    Signal
	}{
		{
			"SessionStart",
			`{"session_id":"019a-thread","source":"startup","model":"gpt-5","cwd":"/w","hook_event_name":"SessionStart","permission_mode":"bypassPermissions","transcript_path":null}`,
			Signal{Kind: SignalSessionStarted, NativeID: "019a-thread"},
		},
		{
			"UserPromptSubmit",
			`{"session_id":"019a-thread","prompt":"say hi","turn_id":"t-1"}`,
			Signal{Kind: SignalTurnStarted, NativeID: "019a-thread", Prompt: "say hi"},
		},
		{
			"UserPromptSubmit",
			`{"session_id":"019a-thread","prompt":"look around","agent_id":"a-1","agent_type":"explorer"}`,
			Signal{Kind: SignalIgnored, NativeID: "019a-thread", Prompt: "look around"},
		},
		{
			"Stop",
			`{"session_id":"019a-thread","stop_hook_active":false,"turn_id":"t-1","last_assistant_message":null}`,
			Signal{Kind: SignalTurnEnded, NativeID: "019a-thread", CanBlock: true},
		},
		{
			"Stop",
			`{"session_id":"019a-thread","stop_hook_active":true,"turn_id":"t-1"}`,
			Signal{Kind: SignalTurnEnded, NativeID: "019a-thread", CanBlock: true, Continuation: true},
		},
		{
			"PermissionRequest",
			`{"session_id":"019a-thread","tool_name":"shell","tool_input":{"command":["ls"]}}`,
			Signal{Kind: SignalPermissionRequested, NativeID: "019a-thread"},
		},
	}
	for _, tt := range tests {
		got, err := ParseCodexHook(tt.event, []byte(tt.payload))
		if err != nil {
			t.Fatalf("%s: %v", tt.event, err)
		}
		if got != tt.want {
			t.Errorf("%s %s: got %+v, want %+v", tt.event, tt.payload, got, tt.want)
		}
	}
	for _, event := range []string{"SessionEnd", "PreToolUse", "SubagentStop", "StopFailure"} {
		if _, err := ParseCodexHook(event, []byte(`{}`)); !errors.Is(err, ErrUnknownHook) {
			t.Errorf("%s: got %v, want ErrUnknownHook", event, err)
		}
	}
	if _, err := ParseCodexHook("Stop", []byte(`{`)); err == nil {
		t.Error("a payload that is not JSON: got nil error")
	}
}

func TestCodexStopBlockIsTheBlockDecision(t *testing.T) {
	out, err := CodexStopBlock(`write the brief: hopper brief set --goal "x"`)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	if len(got) != 2 || got["decision"] != "block" || got["reason"] != `write the brief: hopper brief set --goal "x"` {
		t.Errorf("block = %s", out)
	}
}

func TestCodexCommandPutsResumeAfterTheBinary(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	flags := []string{"--enable", "hooks", "--dangerously-bypass-hook-trust", "--dangerously-bypass-approvals-and-sandbox"}
	base := Launch{Command: []string{bin, "--script", "s.json"}, SettingsPath: "/c/hooks.json"}
	fixed := append([]string{bin, "--script", "s.json"}, flags...)
	tests := []struct {
		name   string
		launch func(Launch) Launch
		want   []string
	}{
		{"neither", func(l Launch) Launch { return l }, fixed},
		{"model", func(l Launch) Launch { l.Model = "gpt-5"; return l }, append(slices.Clone(fixed), "--model", "gpt-5")},
		{
			"resume",
			func(l Launch) Launch { l.ResumeID = "019a-thread"; return l },
			append([]string{bin, "resume", "019a-thread", "--script", "s.json"}, flags...),
		},
		{
			"both",
			func(l Launch) Launch { l.Model, l.ResumeID = "gpt-5", "019a-thread"; return l },
			append(append([]string{bin, "resume", "019a-thread", "--script", "s.json"}, flags...), "--model", "gpt-5"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := CodexCommand(tt.launch(base))
			if err != nil {
				t.Fatalf("command: %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q\nwant %q", got, tt.want)
			}
		})
	}
	if _, err := CodexCommand(Launch{Command: []string{filepath.Join(dir, "missing")}}); err == nil {
		t.Error("a command that does not exist: got nil error")
	}
}

// codexHooksFile is hooks.json as Codex reads it.
type codexHooksFile struct {
	Hooks map[string][]struct {
		Matcher string `json:"matcher"`
		Hooks   []struct {
			Type       string `json:"type"`
			Command    string `json:"command"`
			TimeoutSec int    `json:"timeoutSec"`
		} `json:"hooks"`
	} `json:"hooks"`
}

func readCodexHooks(t *testing.T, path string) (codexHooksFile, map[string]json.RawMessage) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f codexHooksFile
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatalf("%s: %v", data, err)
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	return f, raw
}

func TestWriteCodexHooksRunsHopperForEachEvent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hooks.json")
	if err := WriteCodexHooks(path, "/opt/hopper's bin/hopper"); err != nil {
		t.Fatal(err)
	}
	f, _ := readCodexHooks(t, path)
	events := make([]string, 0, len(f.Hooks))
	for event, groups := range f.Hooks {
		events = append(events, event)
		if len(groups) != 1 || len(groups[0].Hooks) != 1 {
			t.Fatalf("%s: %+v", event, groups)
		}
		h := groups[0].Hooks[0]
		want := `'/opt/hopper'\''s bin/hopper' hook ` + event
		if h.Type != "command" || h.Command != want || h.TimeoutSec != hookTimeoutSeconds {
			t.Errorf("%s: %+v, want command %s", event, h, want)
		}
	}
	slices.Sort(events)
	if want := []string{"PermissionRequest", "SessionStart", "Stop", "UserPromptSubmit"}; !slices.Equal(events, want) {
		t.Errorf("events = %q, want %q", events, want)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("hooks.json mode: %v %v", info, err)
	}
}

func TestWriteCodexHooksKeepsWhatIsNotHoppers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hooks.json")
	existing := `{
  "version": 2,
  "hooks": {
    "Stop": [
      {"hooks": [
        {"type": "command", "command": "'/old/bin/hopper' hook Stop", "timeoutSec": 10},
        {"type": "command", "command": "notify-send done", "statusMessage": "notifying"}
      ]},
      {"hooks": [{"type": "command", "command": "'/older/hopper-linux-amd64' hook Stop"}]}
    ],
    "PreToolUse": [
      {"matcher": "shell", "hooks": [{"type": "command", "command": "audit.sh"}]}
    ],
    "SessionStart": [
      {"hooks": [{"type": "command", "command": "'/old/bin/hopper' hook SessionStart"}]}
    ]
  }
}`
	if err := os.WriteFile(path, []byte(existing), 0o640); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := WriteCodexHooks(path, "/new/bin/hopper"); err != nil {
			t.Fatal(err)
		}
	}
	f, raw := readCodexHooks(t, path)
	if string(raw["version"]) != "2" {
		t.Errorf("version = %s, want the other key kept", raw["version"])
	}
	commands := func(event string) []string {
		var got []string
		for _, g := range f.Hooks[event] {
			for _, h := range g.Hooks {
				got = append(got, g.Matcher+"|"+h.Command)
			}
		}
		return got
	}
	if got, want := commands("Stop"), []string{"|notify-send done", "|'/new/bin/hopper' hook Stop"}; !slices.Equal(got, want) {
		t.Errorf("Stop = %q, want %q", got, want)
	}
	if got, want := commands("PreToolUse"), []string{"shell|audit.sh"}; !slices.Equal(got, want) {
		t.Errorf("PreToolUse = %q, want %q", got, want)
	}
	if got, want := commands("SessionStart"), []string{"|'/new/bin/hopper' hook SessionStart"}; !slices.Equal(got, want) {
		t.Errorf("SessionStart = %q, want %q", got, want)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"statusMessage": "notifying"`) {
		t.Errorf("a field hopper does not know was dropped:\n%s", data)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("hooks.json mode changed: %v %v", info, err)
	}
	if _, err := os.Stat(path + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("temp file left behind: %v", err)
	}
}

func TestWriteCodexHooksTakesNullAsEmpty(t *testing.T) {
	for _, in := range []string{"null", `{"hooks": null}`, `{"hooks": {"Stop": null}}`, "  \n"} {
		path := filepath.Join(t.TempDir(), "hooks.json")
		if err := os.WriteFile(path, []byte(in), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := WriteCodexHooks(path, "/bin/hopper"); err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		f, _ := readCodexHooks(t, path)
		if len(f.Hooks) != len(codexHooks) || len(f.Hooks["Stop"]) != 1 {
			t.Errorf("%s: hooks = %+v", in, f.Hooks)
		}
	}
}

func TestWriteCodexHooksRefusesAFileItCannotRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hooks.json")
	if err := os.WriteFile(path, []byte(`{"hooks": [1, 2]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteCodexHooks(path, "/bin/hopper"); err == nil {
		t.Fatal("got nil error")
	}
	if data, _ := os.ReadFile(path); string(data) != `{"hooks": [1, 2]}` {
		t.Errorf("the file was changed: %s", data)
	}
}

func TestPrepareCodexWritesHooksAndSkills(t *testing.T) {
	home, codexHome := t.TempDir(), filepath.Join(t.TempDir(), "codex")
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", codexHome)
	l, err := PrepareCodex(t.TempDir(), "/usr/local/bin/hopper")
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if l.SettingsPath != filepath.Join(codexHome, "hooks.json") || l.Env["CODEX_HOME"] != codexHome || len(l.Env) != 1 {
		t.Errorf("launch = %+v", l)
	}
	for _, path := range []string{l.SettingsPath, filepath.Join(home, ".agents", "skills", "hopper", "SKILL.md")} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("not written: %v", err)
		}
	}
}

func TestARelativeCodexHomeIsTheSamePlaceForPrepTrustAndLaunch(t *testing.T) {
	daemonDir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", filepath.Join("rel", "codex"))
	t.Chdir(daemonDir)
	want, err := filepath.EvalSymlinks(daemonDir)
	if err != nil {
		t.Fatal(err)
	}
	want = filepath.Join(want, "rel", "codex")

	l, err := PrepareCodex(t.TempDir(), "/usr/local/bin/hopper")
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	env := l.Env["CODEX_HOME"]
	if !filepath.IsAbs(env) || l.SettingsPath != filepath.Join(env, "hooks.json") {
		t.Fatalf("launch = %+v, want an absolute CODEX_HOME holding the hooks", l)
	}
	if got, err := filepath.EvalSymlinks(env); err != nil || got != want {
		t.Errorf("CODEX_HOME = %s (%v), want %s", got, err, want)
	}

	if err := TrustCodex(context.Background(), t.TempDir()); err != nil {
		t.Fatalf("trust: %v", err)
	}
	for _, name := range []string{"hooks.json", "config.toml"} {
		if _, err := os.Stat(filepath.Join(want, name)); err != nil {
			t.Errorf("%s is not under %s: %v", name, want, err)
		}
	}
}

func TestIsHopperHook(t *testing.T) {
	tests := map[string]bool{
		`'/usr/local/bin/hopper' hook Stop`:          true,
		`'/opt/hopper'\''s bin/hopper' hook Stop`:    true,
		`'/home/b/bin/hopper-linux-amd64' hook Stop`: true,
		`'/usr/bin/tape' hook Stop`:                  false,
		`/usr/local/bin/hopper hook Stop`:            false,
		`'/usr/local/bin/hopper' hook Stop; rm -rf`:  false,
		`'/usr/local/bin/hopper' hook `:              false,
		`notify-send done`:                           false,
	}
	for command, want := range tests {
		data, err := json.Marshal(command)
		if err != nil {
			t.Fatal(err)
		}
		if got := isHopperHook(map[string]json.RawMessage{"command": data}); got != want {
			t.Errorf("%s: got %t, want %t", command, got, want)
		}
	}
}

func TestCodexReadyFindsTheEmptyInputBox(t *testing.T) {
	ready := `  >_ OpenAI Codex (v0.172.0)
     ~/worktrees/column/ENG-39285
  permissions: YOLO mode

› Ask Codex to do anything

  GPT-6.2-Sol high · ~/worktrees/column/ENG-39285
  ← for agents · ? for shortcuts                       ⚠ 2 warnings · f2 to view
`
	if !CodexReady(ready) {
		t.Errorf("CodexReady missed the input box in:\n%s", ready)
	}
	for _, screen := range []string{
		"",
		"  >_ OpenAI Codex (v0.172.0)\n  Loading...\n",
		"Do you trust the contents of this directory?\n› 1. Yes, continue\n  2. No, quit\n",
		"› review the diff\n\n• Working (3s • esc to interrupt)\n",
	} {
		if CodexReady(screen) {
			t.Errorf("CodexReady took this screen for an empty input box:\n%s", screen)
		}
	}
}
