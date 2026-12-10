package fakeagent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// said is what the Stop payload carries of the turn's reply: Codex's
// last_assistant_message, or the transcript Claude Code wrote it to.
func (a *agent) said() map[string]any {
	if a.script.Dialect == Codex {
		return map[string]any{"last_assistant_message": a.reply}
	}
	if a.reply == "" {
		return map[string]any{}
	}
	path, err := a.transcribe(a.reply)
	a.record(Entry{Event: "transcript", Text: path, Err: errString(err)})
	if err != nil {
		return map[string]any{}
	}
	return map[string]any{"transcript_path": path}
}

// transcribe appends the turn's reply to the session's transcript, where
// Claude Code keeps it: $CLAUDE_CONFIG_DIR/projects/<cwd>/<session>.jsonl.
func (a *agent) transcribe(reply string) (string, error) {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find home directory: %w", err)
		}
		dir = filepath.Join(home, ".claude")
	}
	path := filepath.Join(dir, "projects", strings.ReplaceAll(a.cwd, string(filepath.Separator), "-"), a.native+".jsonl")
	entry := map[string]any{
		"type":      "assistant",
		"sessionId": a.native,
		"message": map[string]any{
			"role":    "assistant",
			"content": []map[string]any{{"type": "text", "text": reply}},
		},
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return "", fmt.Errorf("encode transcript entry: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("create transcript directory: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return "", fmt.Errorf("open transcript: %w", err)
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return "", fmt.Errorf("write transcript: %w", err)
	}
	return path, nil
}
