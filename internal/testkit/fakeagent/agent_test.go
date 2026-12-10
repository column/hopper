package fakeagent

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/harness"
)

// fakeHopper writes a hopper stand-in that records its arguments and blocks
// the first Stop hook it sees.
func fakeHopper(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "hopper")
	script := `#!/bin/sh
dir=$(dirname "$0")
echo "$*" >> "$dir/calls"
if [ "$1 $2" = "hook Stop" ] && [ ! -e "$dir/blocked" ]; then
	touch "$dir/blocked"
	echo '{"decision":"block","reason":"Do not end your turn yet: write the brief"}'
fi
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin
}

type agentRun struct {
	dir     string
	log     string
	out     string
	entries []Entry
}

func runAgent(
	t *testing.T,
	s Script,
	input string,
	args ...string,
) agentRun {
	t.Helper()
	return runAgentIn(t, t.TempDir(), true, s, input, args...)
}

// runAgentIn runs the agent with dir as its CODEX_HOME and scratch
// directory. trust writes the Codex trust entry for the working directory.
func runAgentIn(
	t *testing.T,
	dir string,
	trust bool,
	s Script,
	input string,
	args ...string,
) agentRun {
	t.Helper()
	if trust {
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := harness.TrustCodexFolders(filepath.Join(dir, "config.toml"), cwd); err != nil {
			t.Fatal(err)
		}
	}
	if s.Hopper == "" {
		s.Hopper = fakeHopper(t, dir)
	}
	s.Log = filepath.Join(dir, "agent.log")
	scriptPath := filepath.Join(dir, "script.json")
	if err := s.Write(scriptPath); err != nil {
		t.Fatalf("write script: %v", err)
	}
	t.Setenv("HOPPER_SESSION", "s-1")
	t.Setenv("CODEX_HOME", dir)
	var stdout, stderr bytes.Buffer
	argv := append([]string{"--script", scriptPath}, args...)
	if code := Main(argv, strings.NewReader(input), &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	entries, err := ReadLog(s.Log)
	if err != nil {
		t.Fatal(err)
	}
	return agentRun{dir: dir, log: s.Log, out: stdout.String(), entries: entries}
}

func (r agentRun) hooks(t *testing.T) []map[string]any {
	t.Helper()
	var payloads []map[string]any
	for _, e := range r.entries {
		if e.Event != "hook" {
			continue
		}
		var p map[string]any
		if err := json.Unmarshal([]byte(e.Text), &p); err != nil {
			t.Fatalf("hook payload %q: %v", e.Text, err)
		}
		payloads = append(payloads, p)
	}
	return payloads
}

func (r agentRun) events() []string {
	var events []string
	for _, e := range r.entries {
		name := e.Event
		if e.Hook != "" {
			name += " " + e.Hook
		}
		events = append(events, name)
	}
	return events
}

func TestClaudeTurnRunsHopperFiresHooksFromSettingsAndAnswersABlock(t *testing.T) {
	settingsDir := t.TempDir()
	hopper := fakeHopper(t, settingsDir)
	settings := filepath.Join(settingsDir, "claude-settings.json")
	if err := harness.WriteClaudeSettings(settings, hopper); err != nil {
		t.Fatal(err)
	}
	s := Script{
		Hopper: hopper,
		Rules: []Rule{
			{When: "ask ", Steps: []Step{{Hopper: []string{"ask", "{{rest}}", "-o", "yes"}}}},
			{When: "Do not end your turn yet", Steps: []Step{{Hopper: []string{"brief", "set", "--status", "done"}}}},
		},
	}
	pasted := pasteStart + "ask Tabs\ror spaces?" + pasteEnd + "\r"
	r := runAgent(t, s, pasted, "--settings", settings, "--add-dir", "/skills", "--model", "opus")

	want := []string{
		"start", "hook SessionStart", "prompt", "hook UserPromptSubmit", "hopper",
		"hook Stop", "blocked", "hopper", "hook Stop",
	}
	if got := r.events(); !slices.Equal(got, want) {
		t.Errorf("events = %q\nwant %q", got, want)
	}
	calls, err := os.ReadFile(filepath.Join(settingsDir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	wantCalls := "hook SessionStart\nhook UserPromptSubmit\nask Tabs\nor spaces? -o yes\nhook Stop\nbrief set --status done\nhook Stop\n"
	if string(calls) != wantCalls {
		t.Errorf("hopper calls:\n%s\nwant:\n%s", calls, wantCalls)
	}
	hooks := r.hooks(t)
	if hooks[0]["source"] != "startup" || hooks[0]["session_id"] != "fake-s-1" || hooks[0]["hook_event_name"] != "SessionStart" {
		t.Errorf("SessionStart payload = %v", hooks[0])
	}
	if hooks[1]["prompt"] != "ask Tabs\nor spaces?" {
		t.Errorf("a pasted prompt lost its line break: %q", hooks[1]["prompt"])
	}
	if hooks[2]["stop_hook_active"] != false || hooks[3]["stop_hook_active"] != true {
		t.Errorf("Stop payloads = %v, %v; want the second marked as the continuation", hooks[2], hooks[3])
	}
	if _, ok := hooks[2]["turn_id"]; ok {
		t.Errorf("Claude's Stop payload carries Codex's turn_id: %v", hooks[2])
	}
	if r.entries[0].Model != "opus" || r.entries[0].Resume != "" {
		t.Errorf("start = %+v, want model opus and no resume", r.entries[0])
	}
	if !strings.Contains(r.out, bracketedPaste) || !strings.Contains(r.out, "got: ask Tabs") || !strings.Contains(r.out, `blocked: {"decision":"block"`) {
		t.Errorf("output:\n%q", r.out)
	}
}

func TestCodexDialectResumesAndSendsItsPayload(t *testing.T) {
	s := Script{
		Dialect: Codex,
		Rules:   []Rule{{When: "bye", Exit: true}},
	}
	r := runAgent(t, s, "hello\rbye\r", "resume", "thread-9", "--enable", "hooks", "--model", "gpt-5")

	want := []string{
		"start",
		"prompt", "hook SessionStart", "hook UserPromptSubmit", "hook Stop", "blocked", "hook Stop",
		"prompt", "hook UserPromptSubmit", "exit",
	}
	if got := r.events(); !slices.Equal(got, want) {
		t.Errorf("events = %q\nwant %q", got, want)
	}
	hooks := r.hooks(t)
	if hooks[0]["source"] != "resume" || hooks[0]["session_id"] != "thread-9" || hooks[0]["model"] != "gpt-5" {
		t.Errorf("SessionStart payload = %v", hooks[0])
	}
	if hooks[1]["turn_id"] != "turn-1" || hooks[2]["turn_id"] != "turn-1" || hooks[4]["turn_id"] != "turn-2" {
		t.Errorf("turn IDs: %v %v %v", hooks[1], hooks[2], hooks[4])
	}
	if r.entries[0].Resume != "thread-9" {
		t.Errorf("start = %+v, want resume thread-9", r.entries[0])
	}
}

func TestCodexRunsTheHooksInCodexHome(t *testing.T) {
	dir := t.TempDir()
	hopper := fakeHopper(t, dir)
	if err := harness.WriteCodexHooks(filepath.Join(dir, "hooks.json"), hopper); err != nil {
		t.Fatal(err)
	}
	s := Script{Dialect: Codex, Hopper: hopper}
	r := runAgentIn(t, dir, true, s, "hello\r", "--enable", "hooks")

	want := []string{"start", "prompt", "hook SessionStart", "hook UserPromptSubmit", "hook Stop", "blocked", "hook Stop"}
	if got := r.events(); !slices.Equal(got, want) {
		t.Errorf("events = %q\nwant %q", got, want)
	}
	if !strings.Contains(r.out, "› Ask Codex to do anything") {
		t.Errorf("output:\n%s\nwant Codex's empty input box", r.out)
	}
	if from := r.entries[0].HooksFrom; from != filepath.Join(dir, "hooks.json") {
		t.Errorf("hooks read from %q", from)
	}
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "hook SessionStart\nhook UserPromptSubmit\nhook Stop\nhook Stop\n"; string(calls) != want {
		t.Errorf("hopper calls:\n%s\nwant:\n%s", calls, want)
	}
	hooks := r.hooks(t)
	if hooks[2]["stop_hook_active"] != false || hooks[3]["stop_hook_active"] != true || hooks[3]["permission_mode"] != "bypassPermissions" {
		t.Errorf("Stop payloads = %v, %v; want the second marked as the continuation", hooks[2], hooks[3])
	}
}

// TestCodexWithoutAHooksFileRunsHopperHook: with no hooks.json in
// $CODEX_HOME each hook runs `<hopper> hook <event>`; ~/.codex is never read.
func TestCodexWithoutAHooksFileRunsHopperHook(t *testing.T) {
	r := runAgent(t, Script{Dialect: Codex}, "hello\r")
	if from := r.entries[0].HooksFrom; from != "" {
		t.Errorf("hooks read from %q", from)
	}
	calls, err := os.ReadFile(filepath.Join(r.dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "hook SessionStart\nhook UserPromptSubmit\nhook Stop\nhook Stop\n"; string(calls) != want {
		t.Errorf("hopper calls:\n%s\nwant:\n%s", calls, want)
	}
}

// TestCodexStopsAtTheTrustPrompt: with no trust entry for its folder the
// fake Codex asks before SessionStart, and the first text typed answers it.
func TestCodexStopsAtTheTrustPrompt(t *testing.T) {
	r := runAgentIn(t, t.TempDir(), false, Script{Dialect: Codex}, "first message\rsecond\r")
	want := []string{"start", "trust_prompt", "trust_answered", "prompt", "hook SessionStart", "hook UserPromptSubmit", "hook Stop", "blocked", "hook Stop"}
	if got := r.events(); !slices.Equal(got, want) {
		t.Errorf("events = %q\nwant %q", got, want)
	}
	if r.entries[2].Text != "first message" || r.entries[3].Text != "second" {
		t.Errorf("entries = %+v", r.entries)
	}
	if !strings.Contains(r.out, "Do you trust the contents of this directory?") {
		t.Errorf("output:\n%s", r.out)
	}

	claude := runAgentIn(t, t.TempDir(), false, Script{}, "hello\r")
	if slices.Contains(claude.events(), "trust_prompt") {
		t.Errorf("Claude's dialect asked about Codex trust: %q", claude.events())
	}
}

func TestDropLosesAPromptAndTimesLimitsARule(t *testing.T) {
	s := Script{Rules: []Rule{
		{When: "hello", Drop: true, Times: 1},
		{When: "", Steps: []Step{{Hook: "PermissionRequest", Payload: map[string]any{"tool_name": "Bash"}}}, Hang: true},
	}}
	r := runAgent(t, s, "hello\r\rhello\r")

	want := []string{"start", "hook SessionStart", "dropped", "prompt", "hook UserPromptSubmit", "hook PermissionRequest", "hang"}
	if got := r.events(); !slices.Equal(got, want) {
		t.Errorf("events = %q\nwant %q", got, want)
	}
	if n := strings.Count(r.out, "got: hello"); n != 2 {
		t.Errorf("echoed %d times, want 2:\n%s", n, r.out)
	}
	if hooks := r.hooks(t); hooks[2]["tool_name"] != "Bash" {
		t.Errorf("PermissionRequest payload = %v", hooks[2])
	}
}

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name    string
		argv    []string
		want    Args
		wantErr bool
	}{
		{
			name: "claude",
			argv: []string{"--script", "s.json", "--skip-a-dialog", "--settings", "/h/c.json", "--add-dir", "/h/claude", "--model", "opus", "--resume", "n-1"},
			want: Args{Script: "s.json", Settings: "/h/c.json", Model: "opus", Resume: "n-1"},
		},
		{
			name: "codex",
			argv: []string{"--script=s.json", "resume", "thread-1", "--enable", "hooks", "--model=gpt-5"},
			want: Args{Script: "s.json", Model: "gpt-5", Resume: "thread-1"},
		},
		{name: "no script", argv: []string{"--model", "opus"}, wantErr: true},
		{name: "a flag missing its value", argv: []string{"--script", "s.json", "--model"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseArgs(tt.argv)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("got %+v, want an error", got)
				}
				return
			}
			tt.want.Argv = tt.argv
			if err != nil || !slices.Equal(got.Argv, tt.want.Argv) || got.Script != tt.want.Script || got.Settings != tt.want.Settings ||
				got.Model != tt.want.Model || got.Resume != tt.want.Resume {
				t.Errorf("got %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

func TestInputKeepsAPasteTogether(t *testing.T) {
	in := newInput(strings.NewReader("one\r" + pasteStart + "two\rthree" + pasteEnd + "\r\x1bx\n"))
	var got []string
	for {
		text, err := in.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, text)
	}
	if want := []string{"one", "two\nthree", "\x1bx"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestScriptRefusesAmbiguousSteps(t *testing.T) {
	dir := t.TempDir()
	for name, s := range map[string]Script{
		"both":          {Rules: []Rule{{Steps: []Step{{Hopper: []string{"ask"}, Hook: "Stop"}}}}},
		"neither":       {Rules: []Rule{{Steps: []Step{{}}}}},
		"write and run": {Rules: []Rule{{Steps: []Step{{Hopper: []string{"ask"}, Write: &Write{Path: "f"}}}}}},
		"write nowhere": {Rules: []Rule{{Steps: []Step{{Write: &Write{Text: "x"}}}}}},
		"run and hook":  {Rules: []Rule{{Steps: []Step{{Run: []string{"true"}, Hook: "Stop"}}}}},
		"drop and run":  {Rules: []Rule{{Drop: true, Steps: []Step{{Hook: "Stop"}}}}},
		"dialect":       {Dialect: "gemini"},
	} {
		if err := s.Write(filepath.Join(dir, "s.json")); err == nil {
			t.Errorf("%s: got nil error", name)
		}
	}
}

func TestWriteStepPutsTheTextInAFile(t *testing.T) {
	out := filepath.Join(t.TempDir(), "sub", "feedback.md")
	s := Script{Rules: []Rule{{When: "review ", Steps: []Step{{Write: &Write{Path: out, Text: "Rename {{rest}}."}}}}}}
	r := runAgent(t, s, "review x to y\r")

	got, err := os.ReadFile(out)
	if err != nil || string(got) != "Rename x to y." {
		t.Fatalf("file = %q, %v; want the expanded text", got, err)
	}
	var writes []Entry
	for _, e := range r.entries {
		if e.Event == "write" {
			writes = append(writes, e)
		}
	}
	if len(writes) != 1 || writes[0].Text != out || writes[0].Err != "" || writes[0].Session == "" {
		t.Errorf("write entries = %+v, want one for %s with the session", writes, out)
	}
}

func TestRunStepRunsACommandWhereTheAgentRuns(t *testing.T) {
	s := Script{Rules: []Rule{{When: "say ", Steps: []Step{{Run: []string{"sh", "-c", "pwd; echo \"$1\"", "sh", "{{rest}}"}}}}}}
	r := runAgent(t, s, "say hi there\r")

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	var runs []Entry
	for _, e := range r.entries {
		if e.Event == "run" {
			runs = append(runs, e)
		}
	}
	if len(runs) != 1 || runs[0].Output != cwd+"\nhi there\n" || runs[0].Argv[4] != "hi there" || runs[0].Err != "" {
		t.Errorf("run entries = %+v, want one printing %s and the expanded text", runs, cwd)
	}
	if !strings.Contains(r.out, "hi there") {
		t.Errorf("pane = %q, want the command's output", r.out)
	}
}

func TestExpandFindsTheNthCommentID(t *testing.T) {
	text := "Thread c-aaaa1111 on x\nThread c-bbbb2222 on y\nThread c-aaaa1111, Ben replied:"
	for arg, want := range map[string]string{
		"{{comment1}}":      "c-aaaa1111",
		"{{comment2}} done": "c-bbbb2222 done",
		"{{comment3}}":      "{{comment3}}",
	} {
		if got := expand(arg, text, ""); got != want {
			t.Errorf("expand(%q) = %q, want %q", arg, got, want)
		}
	}
}

func TestExpandFindsTheNthQuestionID(t *testing.T) {
	text := "Ben asks (question q-aaaa1111):\nanswer q-aaaa1111, then q-bbbb2222"
	for arg, want := range map[string]string{
		"{{question1}}":      "q-aaaa1111",
		"{{question2}} done": "q-bbbb2222 done",
		"{{question3}}":      "{{question3}}",
	} {
		if got := expand(arg, text, ""); got != want {
			t.Errorf("expand(%q) = %q, want %q", arg, got, want)
		}
	}
}

func TestAReplyGoesToTheTranscriptOrTheStopPayload(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	rules := []Rule{{When: "why ", Reply: "Because {{rest}}."}}

	r := runAgent(t, Script{Rules: rules}, "why it rains\rhello\r")
	var stops []map[string]any
	for _, p := range r.hooks(t) {
		if p["hook_event_name"] == "Stop" {
			stops = append(stops, p)
		}
	}
	path, _ := stops[0]["transcript_path"].(string)
	if !strings.HasPrefix(path, filepath.Join(config, "projects")+string(filepath.Separator)) || !strings.HasSuffix(path, "/fake-s-1.jsonl") {
		t.Fatalf("Claude Stop transcript_path = %q, want a .jsonl under $CLAUDE_CONFIG_DIR/projects", path)
	}
	if stops[1]["transcript_path"] != path || stops[2]["transcript_path"] != "" {
		t.Errorf("Stop payloads = %v, want the continuation to keep the transcript and a turn without a reply to have none", stops)
	}
	reply, err := harness.ClaudeReply(filepath.Join(config, "projects"), path)
	if err != nil || reply != "Because it rains." {
		t.Errorf("transcript reply = %q, %v", reply, err)
	}

	r = runAgent(t, Script{Dialect: Codex, Rules: rules}, "why it snows\r")
	for _, p := range r.hooks(t) {
		if p["hook_event_name"] == "Stop" && p["last_assistant_message"] != "Because it snows." {
			t.Errorf("Codex Stop payload = %v, want the reply in last_assistant_message", p)
		}
	}
}
