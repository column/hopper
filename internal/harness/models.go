package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// ClaudeModels are Claude Code's model aliases, each the newest model of its
// tier, so the list holds across releases.
var ClaudeModels = []string{"fable", "opus", "sonnet", "haiku"}

const modelsTimeout = 20 * time.Second

// Models lists the models a harness offers: Claude's aliases, or the
// catalog of the Codex program command names.
func Models(ctx context.Context, name string, command []string) ([]string, error) {
	switch name {
	case Claude:
		return slices.Clone(ClaudeModels), nil
	case Codex:
		if len(command) == 0 {
			command = []string{Codex}
		}
		// The subcommand follows the binary, as resume does, and the
		// configured flags come after it.
		args := append([]string{"debug", "models"}, command[1:]...)
		ctx, cancel := context.WithTimeout(ctx, modelsTimeout)
		defer cancel()
		var stdout, stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, command[0], args...)
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("codex debug models: %s: %w", strings.TrimSpace(stderr.String()), err)
		}
		return ParseCodexModels(stdout.Bytes())
	}
	return nil, fmt.Errorf("list models: unknown harness %q", name)
}

type codexModel struct {
	Slug       string `json:"slug"`
	Visibility string `json:"visibility"`
	Priority   int    `json:"priority"`
}

// ParseCodexModels reads `codex debug models`: the models Codex's picker
// lists, in its order. Hidden ones, such as its auto-review model, are left
// out.
func ParseCodexModels(data []byte) ([]string, error) {
	var catalog struct {
		Models []codexModel `json:"models"`
	}
	if err := json.Unmarshal(data, &catalog); err != nil {
		return nil, fmt.Errorf("read codex model catalog: %w", err)
	}
	listed := slices.DeleteFunc(catalog.Models, func(m codexModel) bool { return m.Slug == "" || m.Visibility != "list" })
	slices.SortStableFunc(listed, func(a, b codexModel) int { return a.Priority - b.Priority })
	out := make([]string, len(listed))
	for i, m := range listed {
		out[i] = m.Slug
	}
	return out, nil
}
