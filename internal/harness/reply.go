package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// transcriptTail is how much of the end of a transcript is read for the
// turn's last reply, which Claude Code writes just before its Stop hook runs.
const transcriptTail = 2 << 20

var errOutsideProjects = errors.New("transcript is outside Claude Code's projects directory")

// ClaudeProjectsDir is where Claude Code keeps its transcripts:
// $CLAUDE_CONFIG_DIR/projects, or ~/.claude/projects.
func ClaudeProjectsDir() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "projects"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, ".claude", "projects"), nil
}

// ClaudeReply is the text of the last assistant message of the turn that
// ended in a Claude Code transcript (JSONL, one entry a line), or "" when the
// turn said nothing. Only a .jsonl file under projectsDir is read.
func ClaudeReply(projectsDir, path string) (string, error) {
	path = filepath.Clean(path)
	rel, err := filepath.Rel(filepath.Clean(projectsDir), path)
	if err != nil || !filepath.IsAbs(path) || rel == "." || strings.HasPrefix(rel, "..") || filepath.Ext(path) != ".jsonl" {
		return "", fmt.Errorf("%w: %s", errOutsideProjects, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open transcript: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("stat transcript: %w", err)
	}
	start := max(info.Size()-transcriptTail, 0)
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return "", fmt.Errorf("seek transcript: %w", err)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", fmt.Errorf("read transcript: %w", err)
	}
	lines := bytes.Split(data, []byte("\n"))
	if start > 0 {
		lines = lines[1:]
	}
	for i := len(lines) - 1; i >= 0; i-- {
		text, prompt := transcriptEntry(lines[i])
		if text != "" {
			return text, nil
		}
		if prompt {
			return "", nil
		}
	}
	return "", nil
}

// transcriptEntry reads one transcript line: the text of an assistant
// message, or whether it is a prompt that started a turn.
func transcriptEntry(line []byte) (text string, prompt bool) {
	var e struct {
		Type        string `json:"type"`
		IsSidechain bool   `json:"isSidechain"`
		IsMeta      bool   `json:"isMeta"`
		Message     struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if len(bytes.TrimSpace(line)) == 0 || json.Unmarshal(line, &e) != nil || e.IsSidechain {
		return "", false
	}
	var asString string
	if json.Unmarshal(e.Message.Content, &asString) == nil {
		return "", e.Type == "user" && !e.IsMeta
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(e.Message.Content, &blocks) != nil {
		return "", false
	}
	var texts []string
	userText := false
	for _, b := range blocks {
		switch {
		case b.Type == "text" && e.Type == "assistant" && strings.TrimSpace(b.Text) != "":
			texts = append(texts, b.Text)
		case b.Type == "text" && e.Type == "user":
			userText = true
		case b.Type == "tool_result":
			return "", false
		}
	}
	return strings.TrimSpace(strings.Join(texts, "\n\n")), userText && !e.IsMeta
}
