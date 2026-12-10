package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/column/hopper/skills"
)

const Codex = "codex"

var codexHooks = map[string]SignalKind{
	"SessionStart":      SignalSessionStarted,
	"UserPromptSubmit":  SignalTurnStarted,
	"Stop":              SignalTurnEnded,
	"PermissionRequest": SignalPermissionRequested,
}

// CodexHome is $CODEX_HOME, or ~/.codex when it is unset, as Codex resolves it.
// A relative $CODEX_HOME is made absolute against the daemon's directory, so
// the hooks and trust hopper writes are the ones Codex reads from the worktree.
func CodexHome() (string, error) {
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return "", fmt.Errorf("resolve CODEX_HOME %q: %w", dir, err)
		}
		return abs, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, ".codex"), nil
}

// PrepareCodex writes hopper's hooks into $CODEX_HOME/hooks.json and its
// skills into ~/.agents/skills. Codex has no per-session hooks flag, so every
// Codex session on the machine loads the hooks; `hopper hook` does nothing in
// one without HOPPER_SESSION. The launch pins CODEX_HOME so a session reads
// the file written here even if the tmux server's environment differs.
func PrepareCodex(_, hopperBin string) (Launch, error) {
	codexHome, err := CodexHome()
	if err != nil {
		return Launch{}, err
	}
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		return Launch{}, fmt.Errorf("create %s: %w", codexHome, err)
	}
	l := Launch{
		SettingsPath: filepath.Join(codexHome, "hooks.json"),
		Env:          map[string]string{"CODEX_HOME": codexHome},
	}
	if err := WriteCodexHooks(l.SettingsPath, hopperBin); err != nil {
		return Launch{}, err
	}
	dir, err := CodexSkillsDir()
	if err != nil {
		return Launch{}, err
	}
	if err := InstallSkills(dir, skills.FS); err != nil {
		return Launch{}, err
	}
	return l, nil
}

// CodexCommand runs Codex interactively with hooks on and without approvals
// or a sandbox (the box holds no infrastructure write credentials).
// --dangerously-bypass-hook-trust runs hopper's hooks without Codex's
// per-hook trust record. Resuming is a subcommand that must follow the binary.
func CodexCommand(l Launch) ([]string, error) {
	command := l.Command
	if len(command) == 0 {
		command = []string{Codex}
	}
	bin, err := exec.LookPath(command[0])
	if err != nil {
		return nil, fmt.Errorf("find %s: %w", command[0], err)
	}
	argv := []string{bin}
	if l.ResumeID != "" {
		argv = append(argv, "resume", l.ResumeID)
	}
	argv = append(argv, command[1:]...)
	argv = append(argv, "--enable", "hooks", "--dangerously-bypass-hook-trust", "--dangerously-bypass-approvals-and-sandbox")
	if l.Model != "" {
		argv = append(argv, "--model", l.Model)
	}
	return argv, nil
}

// ParseCodexHook reads a Codex hook payload. A Stop with stop_hook_active set
// is the turn a block continued, and Codex is never asked to continue it
// again. A subagent's prompt is not a turn of the session.
func ParseCodexHook(event string, payload []byte) (Signal, error) {
	kind, ok := codexHooks[event]
	if !ok {
		return Signal{}, fmt.Errorf("%w: %q", ErrUnknownHook, event)
	}
	var p struct {
		SessionID      string  `json:"session_id"`
		Prompt         string  `json:"prompt"`
		StopHookActive bool    `json:"stop_hook_active"`
		AgentID        string  `json:"agent_id"`
		LastMessage    *string `json:"last_assistant_message"`
	}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &p); err != nil {
			return Signal{}, fmt.Errorf("decode %s payload: %w", event, err)
		}
	}
	if kind == SignalTurnStarted && p.AgentID != "" {
		kind = SignalIgnored
	}
	sig := Signal{
		Kind:         kind,
		NativeID:     p.SessionID,
		Prompt:       p.Prompt,
		CanBlock:     event == "Stop",
		Continuation: event == "Stop" && p.StopHookActive,
	}
	if kind == SignalTurnEnded && p.LastMessage != nil {
		sig.Reply = *p.LastMessage
	}
	return sig, nil
}

// codexComposer is the placeholder in Codex's empty input box.
const codexComposer = "› Ask Codex to do anything"

// CodexReady reports whether Codex's screen shows its empty input box. Codex
// 0.172 runs SessionStart hooks inside the first turn, not when the TUI
// opens, so this is the only sign a new session is waiting for input. Text
// submitted while Codex is still starting is held until the session is ready.
func CodexReady(screen string) bool {
	for line := range strings.Lines(screen) {
		if strings.HasPrefix(strings.TrimSpace(line), codexComposer) {
			return true
		}
	}
	return false
}

// CodexStopBlock is what a Stop hook prints to keep Codex's turn going; Codex
// continues with reason as the next prompt.
func CodexStopBlock(reason string) ([]byte, error) {
	out, err := json.Marshal(map[string]string{"decision": "block", "reason": reason})
	if err != nil {
		return nil, fmt.Errorf("encode stop block: %w", err)
	}
	return out, nil
}

// WriteCodexHooks makes hooks.json at path run `hopper hook <event>` for each
// event hopper reads. Entries that are not hopper's, and every other key in
// the file, are kept; hopper's own entries from an earlier write are replaced.
func WriteCodexHooks(path, hopperBin string) error {
	lock, err := os.OpenFile(path+".hopper-lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open lock for %s: %w", path, err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock %s: %w", path, err)
	}

	file := map[string]json.RawMessage{}
	perm := os.FileMode(0o600)
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return fmt.Errorf("read %s: %w", path, err)
	case len(strings.TrimSpace(string(data))) > 0:
		if err := json.Unmarshal(data, &file); err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		if info, err := os.Stat(path); err == nil {
			perm = info.Mode().Perm()
		}
	}
	// A file or hooks key that is JSON null decodes to a nil map.
	if file == nil {
		file = map[string]json.RawMessage{}
	}
	hooks := map[string][]map[string]json.RawMessage{}
	if raw, ok := file["hooks"]; ok {
		if err := json.Unmarshal(raw, &hooks); err != nil {
			return fmt.Errorf("parse hooks in %s: %w", path, err)
		}
	}
	if hooks == nil {
		hooks = map[string][]map[string]json.RawMessage{}
	}
	for event, groups := range hooks {
		kept, err := withoutHopperHooks(groups)
		if err != nil {
			return fmt.Errorf("parse %s hooks in %s: %w", event, path, err)
		}
		if len(kept) == 0 {
			delete(hooks, event)
			continue
		}
		hooks[event] = kept
	}
	for event := range codexHooks {
		handler, err := json.Marshal(map[string]any{
			"type":       "command",
			"command":    shellQuote(hopperBin) + " hook " + event,
			"timeoutSec": hookTimeoutSeconds,
		})
		if err != nil {
			return fmt.Errorf("encode %s hook: %w", event, err)
		}
		hooks[event] = append(hooks[event], map[string]json.RawMessage{"hooks": json.RawMessage("[" + string(handler) + "]")})
	}
	if file["hooks"], err = json.Marshal(hooks); err != nil {
		return fmt.Errorf("encode hooks: %w", err)
	}
	out, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	return writeFileAtomic(path, append(out, '\n'), perm)
}

// withoutHopperHooks drops hopper's handlers from an event's groups, and a
// group left with no handlers by that.
func withoutHopperHooks(groups []map[string]json.RawMessage) ([]map[string]json.RawMessage, error) {
	var kept []map[string]json.RawMessage
	for _, g := range groups {
		raw, ok := g["hooks"]
		if !ok {
			kept = append(kept, g)
			continue
		}
		var handlers []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &handlers); err != nil {
			return nil, err
		}
		others := slices.DeleteFunc(slices.Clone(handlers), isHopperHook)
		if len(others) == len(handlers) {
			kept = append(kept, g)
			continue
		}
		if len(others) == 0 {
			continue
		}
		data, err := json.Marshal(others)
		if err != nil {
			return nil, err
		}
		g["hooks"] = data
		kept = append(kept, g)
	}
	return kept, nil
}

// isHopperHook reports whether a handler is one WriteCodexHooks wrote: a
// command of the form '<dir>/hopper…' hook <Event>.
func isHopperHook(h map[string]json.RawMessage) bool {
	var command string
	if json.Unmarshal(h["command"], &command) != nil {
		return false
	}
	quoted, event, ok := strings.Cut(command, "' hook ")
	if !ok || event == "" || strings.ContainsAny(event, " '\"\\;&|$`") {
		return false
	}
	bin, ok := strings.CutPrefix(quoted, "'")
	if !ok {
		return false
	}
	bin = strings.ReplaceAll(bin, `'\''`, "'")
	return strings.HasPrefix(filepath.Base(bin), "hopper")
}
