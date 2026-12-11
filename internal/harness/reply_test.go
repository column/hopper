package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeReplyIsTheTurnsLastAssistantText(t *testing.T) {
	projects := t.TempDir()
	path := filepath.Join(projects, "-w", "n-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(lines ...string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(
		`{"type":"user","message":{"role":"user","content":"why is CI slow?"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Looking."}]}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"x"}]}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"ok"}]}}`,
		`{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"subagent"}]}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"thinking","thinking":"hm"},{"type":"text","text":"Each test waits **10s** for tmux."}]}}`,
		`{"type":"system","subtype":"stop_hook_summary"}`,
	)
	got, err := ClaudeReply(projects, path)
	if err != nil || got != "Each test waits **10s** for tmux." {
		t.Errorf("reply = %q, %v", got, err)
	}

	write(
		`{"type":"assistant","message":{"content":[{"type":"text","text":"the last turn's reply"}]}}`,
		`{"type":"user","message":{"role":"user","content":"thanks"}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"y"}]}}`,
	)
	if got, err := ClaudeReply(projects, path); err != nil || got != "" {
		t.Errorf("a turn that said nothing: %q, %v; want no reply", got, err)
	}

	for _, outside := range []string{filepath.Join(t.TempDir(), "x.jsonl"), filepath.Join(projects, "..", "x.jsonl"), filepath.Join(projects, "-w", "notes.txt"), "relative.jsonl"} {
		if _, err := ClaudeReply(projects, outside); err == nil {
			t.Errorf("read %s, outside the projects directory", outside)
		}
	}
}

func TestTurnEndsCarryTheReplyOrTheTranscript(t *testing.T) {
	sig, err := ParseCodexHook("Stop", []byte(`{"session_id":"t","last_assistant_message":"Done: the job waits on tmux."}`))
	if err != nil || sig.Reply != "Done: the job waits on tmux." {
		t.Errorf("Codex Stop = %+v, %v", sig, err)
	}
	if sig, err := ParseCodexHook("Stop", []byte(`{"session_id":"t","last_assistant_message":null}`)); err != nil || sig.Reply != "" {
		t.Errorf("Codex Stop with no message = %+v, %v", sig, err)
	}
	sig, err = ParseClaudeHook("Stop", []byte(`{"session_id":"n","transcript_path":"/h/.claude/projects/-w/n.jsonl"}`))
	if err != nil || sig.Transcript != "/h/.claude/projects/-w/n.jsonl" || sig.Reply != "" {
		t.Errorf("Claude Stop = %+v, %v", sig, err)
	}
	// Claude Code writes the turn's final entry after Stop, so the hook's own
	// last message is the reply, not the transcript's last text.
	sig, err = ParseClaudeHook("Stop", []byte(`{"session_id":"n","transcript_path":"/h/.claude/projects/-w/n.jsonl","last_assistant_message":"FINAL ANSWER"}`))
	if err != nil || sig.Reply != "FINAL ANSWER" {
		t.Errorf("Claude Stop with a message = %+v, %v", sig, err)
	}
	if sig, err := ParseClaudeHook("UserPromptSubmit", []byte(`{"transcript_path":"/x.jsonl","prompt":"hi"}`)); err != nil || sig.Transcript != "" {
		t.Errorf("Claude prompt = %+v, %v; want no transcript", sig, err)
	}
}
