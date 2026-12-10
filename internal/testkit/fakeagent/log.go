package fakeagent

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Entry is one line of the agent's log.
type Entry struct {
	At time.Time `json:"at"`
	// Event is start, trust_prompt, trust_answered, prompt, dropped, hook,
	// hopper, run, blocked, hang or exit.
	Event   string   `json:"event"`
	Session string   `json:"session,omitempty"`
	Text    string   `json:"text,omitempty"`
	Argv    []string `json:"argv,omitempty"`
	Model   string   `json:"model,omitempty"`
	Resume  string   `json:"resume,omitempty"`
	Hook    string   `json:"hook,omitempty"`
	// HooksFrom, on start, is the settings or hooks file the hook commands
	// were read from; empty means each hook runs `<hopper> hook <event>`.
	HooksFrom string `json:"hooks_from,omitempty"`
	Output    string `json:"output,omitempty"`
	Err       string `json:"err,omitempty"`
}

// ReadLog returns the entries in the log at path; a log not yet written is empty.
func ReadLog(path string) ([]Entry, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open log: %w", err)
	}
	defer f.Close()
	var entries []Entry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	for scanner.Scan() {
		var e Entry
		if err := json.Unmarshal(scanner.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("parse log line %q: %w", scanner.Text(), err)
		}
		entries = append(entries, e)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read log: %w", err)
	}
	return entries, nil
}

// Build compiles the fake agent into dir and returns the binary's path.
func Build(dir string) (string, error) {
	bin := filepath.Join(dir, "fakeagent")
	out, err := exec.Command("go", "build", "-o", bin, "github.com/column/hopper/internal/testkit/fakeagent/cmd/fakeagent").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("go build fakeagent: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return bin, nil
}
