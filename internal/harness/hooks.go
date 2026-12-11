package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

type SignalKind string

const (
	SignalIgnored             SignalKind = "ignored"
	SignalSessionStarted      SignalKind = "session_started"
	SignalTurnStarted         SignalKind = "turn_started"
	SignalTurnEnded           SignalKind = "turn_ended"
	SignalPermissionRequested SignalKind = "permission_requested"
	SignalSessionEnded        SignalKind = "session_ended"
)

type Signal struct {
	Kind     SignalKind
	NativeID string
	Prompt   string
	Reason   string
	// CanBlock is set when the harness waits for the hook and lets it stop the turn from ending.
	CanBlock bool
	// Continuation marks a turn end in the turn a block already continued,
	// which is never blocked again.
	Continuation bool
	// Reply is the turn's last assistant message, for a turn end that carries it.
	Reply string
	// Transcript is the conversation file a turn end names, where the
	// harness does not carry the reply itself.
	Transcript string
}

var ErrUnknownHook = errors.New("unknown hook event")

const hookTimeoutSeconds = 10

var claudeHooks = map[string]SignalKind{
	"SessionStart":      SignalSessionStarted,
	"UserPromptSubmit":  SignalTurnStarted,
	"Stop":              SignalTurnEnded,
	"StopFailure":       SignalTurnEnded,
	"PermissionRequest": SignalPermissionRequested,
	"SessionEnd":        SignalSessionEnded,
}

func ParseClaudeHook(event string, payload []byte) (Signal, error) {
	kind, ok := claudeHooks[event]
	if !ok {
		return Signal{}, fmt.Errorf("%w: %q", ErrUnknownHook, event)
	}
	var p struct {
		SessionID      string `json:"session_id"`
		Prompt         string `json:"prompt"`
		Reason         string `json:"reason"`
		TranscriptPath string `json:"transcript_path"`
		// LastMessage is the turn's final reply. The transcript is read only
		// when it is missing: Claude Code writes the final entry after Stop.
		LastMessage string `json:"last_assistant_message"`
	}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &p); err != nil {
			return Signal{}, fmt.Errorf("decode %s payload: %w", event, err)
		}
	}
	// /clear ends the conversation and starts another in the same process; the
	// SessionStart that follows records the new native ID.
	if kind == SignalSessionEnded && p.Reason == "clear" {
		kind = SignalIgnored
	}
	sig := Signal{
		Kind:     kind,
		NativeID: p.SessionID,
		Prompt:   p.Prompt,
		Reason:   p.Reason,
		CanBlock: event == "Stop",
	}
	if kind == SignalTurnEnded {
		sig.Reply = strings.TrimSpace(p.LastMessage)
		sig.Transcript = p.TranscriptPath
	}
	return sig, nil
}

// ClaudeStopBlock is what a Stop hook prints to keep Claude Code's turn going,
// with reason shown to the model as what to do next.
func ClaudeStopBlock(reason string) ([]byte, error) {
	out, err := json.Marshal(map[string]string{"decision": "block", "reason": reason})
	if err != nil {
		return nil, fmt.Errorf("encode stop block: %w", err)
	}
	return out, nil
}

// SessionStartContext is what a SessionStart hook prints to add text to the
// conversation's context. Claude Code and Codex read the same shape.
func SessionStartContext(text string) ([]byte, error) {
	out, err := json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName":     "SessionStart",
		"additionalContext": text,
	}})
	if err != nil {
		return nil, fmt.Errorf("encode session start context: %w", err)
	}
	return out, nil
}

// WriteClaudeSettings writes the settings file every hopper Claude Code session
// is launched with. Each hook runs `hopper hook <event>`, which finds its
// session through HOPPER_SESSION.
func WriteClaudeSettings(path, hopperBin string) error {
	type hookCommand struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	type hookGroup struct {
		Hooks []hookCommand `json:"hooks"`
	}
	hooks := make(map[string][]hookGroup, len(claudeHooks))
	for event := range claudeHooks {
		hooks[event] = []hookGroup{{Hooks: []hookCommand{{
			Type:    "command",
			Command: shellQuote(hopperBin) + " hook " + event,
			Timeout: hookTimeoutSeconds,
		}}}}
	}
	data, err := json.MarshalIndent(map[string]any{"hooks": hooks}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode claude settings: %w", err)
	}
	return writeFileAtomic(path, append(data, '\n'), 0o600)
}

func writeFileAtomic(
	path string,
	data []byte,
	perm os.FileMode,
) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("rename %s: %w", tmp, err)
	}
	return nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
