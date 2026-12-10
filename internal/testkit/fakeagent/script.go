// Package fakeagent is a scripted stand-in for an agent harness (Claude Code
// or Codex) that a daemon launches in tmux in place of the real one. It reads
// what is typed or pasted into it, and for each script rule that matches, runs
// hopper commands and fires hooks the way the real harness would, so tests
// drive a real daemon with no model behind it.
package fakeagent

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type Dialect string

const (
	Claude Dialect = "claude"
	Codex  Dialect = "codex"
)

// Script is what the fake agent does. It is a JSON file passed with --script.
type Script struct {
	// Dialect is the hook format the agent speaks; empty is Claude's.
	Dialect Dialect `json:"dialect,omitempty"`
	// Hopper is the binary that steps run, and that hooks run when no settings
	// file names their commands. Empty is "hopper" on PATH.
	Hopper string `json:"hopper,omitempty"`
	// Log, when set, is a file the agent appends a JSON line to for each thing it does.
	Log   string `json:"log,omitempty"`
	Rules []Rule `json:"rules"`
}

// Rule is "when this text arrives, do this". Text arrives as a prompt typed
// or pasted in, or as the reason a Stop hook gave for blocking the turn's
// end, which the real harness hands to the model. The first rule that matches
// is used.
type Rule struct {
	// When matches text that starts with it; empty matches everything.
	When string `json:"when"`
	// Has, when set, must also appear in the text.
	Has string `json:"has,omitempty"`
	// Times is how often the rule may match; 0 is without limit.
	Times int `json:"times,omitempty"`
	// Drop loses the prompt: it is echoed, but no hook fires, as when the
	// harness never took it in.
	Drop  bool   `json:"drop,omitempty"`
	Steps []Step `json:"steps,omitempty"`
	// Hang leaves the turn running: no Stop hook fires.
	Hang bool `json:"hang,omitempty"`
	// Exit ends the agent after the steps, as when the harness quits.
	Exit bool `json:"exit,omitempty"`
	// Reply is the turn's last assistant message, expanded as Hopper's
	// arguments are: Claude writes it to its transcript, Codex puts it in
	// the Stop payload.
	Reply string `json:"reply,omitempty"`
}

// Step is one thing the agent does during a turn: run hopper, run another
// command, fire a hook, or write a file.
type Step struct {
	// Hopper is the arguments to the hopper binary. In each, {{text}} is
	// replaced with the text that arrived, {{rest}} with what follows When,
	// {{commentN}} with the Nth comment ID in the text, and {{questionN}} with
	// the Nth question ID.
	Hopper []string `json:"hopper,omitempty"`
	// Run is a command and its arguments, run where the agent runs and
	// expanded as Hopper's are, as an agent's shell tool would.
	Run []string `json:"run,omitempty"`
	// Hook is a hook event to fire, with Payload's fields added to those the
	// dialect sends.
	Hook    string         `json:"hook,omitempty"`
	Payload map[string]any `json:"payload,omitempty"`
	// Write puts a file where the agent runs, as an agent's edit would.
	Write *Write `json:"write,omitempty"`
}

// Write is a file to write. Path is relative to the agent's working
// directory; Text has {{text}} and {{rest}} replaced as Hopper's arguments do.
type Write struct {
	Path string `json:"path"`
	Text string `json:"text"`
}

func Load(path string) (*Script, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read script: %w", err)
	}
	var s Script
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parse script %s: %w", path, err)
	}
	if err := s.validate(); err != nil {
		return nil, fmt.Errorf("script %s: %w", path, err)
	}
	return &s, nil
}

func (s Script) Write(path string) error {
	if err := s.validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encode script: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("rename %s: %w", tmp, err)
	}
	return nil
}

func (s Script) validate() error {
	if s.Dialect != "" && s.Dialect != Claude && s.Dialect != Codex {
		return fmt.Errorf("unknown dialect %q", s.Dialect)
	}
	for i, r := range s.Rules {
		for j, step := range r.Steps {
			kinds := 0
			for _, set := range []bool{len(step.Hopper) > 0, len(step.Run) > 0, step.Hook != "", step.Write != nil} {
				if set {
					kinds++
				}
			}
			if kinds != 1 {
				return fmt.Errorf("rule %d step %d: give exactly one of hopper, run, hook or write", i+1, j+1)
			}
			if step.Write != nil && step.Write.Path == "" {
				return fmt.Errorf("rule %d step %d: write needs a path", i+1, j+1)
			}
		}
		if r.Drop && (len(r.Steps) > 0 || r.Hang || r.Exit) {
			return fmt.Errorf("rule %d: a dropped prompt runs nothing", i+1)
		}
	}
	return nil
}

var (
	commentID   = regexp.MustCompile(`\bc-[0-9a-z]{8}\b`)
	commentRef  = regexp.MustCompile(`\{\{comment([1-9])\}\}`)
	questionID  = regexp.MustCompile(`\bq-[0-9a-z]{8}\b`)
	questionRef = regexp.MustCompile(`\{\{question([1-9])\}\}`)
)

func expand(arg, text, rest string) string {
	arg = strings.NewReplacer("{{text}}", text, "{{rest}}", rest).Replace(arg)
	return nthID(nthID(arg, text, commentRef, commentID), text, questionRef, questionID)
}

// nthID replaces each ref in arg, which names N in its first group, with the
// Nth distinct ID in text. A ref past the last ID stays as it is.
func nthID(arg, text string, ref, id *regexp.Regexp) string {
	return ref.ReplaceAllStringFunc(arg, func(r string) string {
		n, _ := strconv.Atoi(ref.FindStringSubmatch(r)[1])
		var ids []string
		for _, found := range id.FindAllString(text, -1) {
			if !slices.Contains(ids, found) {
				ids = append(ids, found)
			}
		}
		if n > len(ids) {
			return r
		}
		return ids[n-1]
	})
}

func expandAll(args []string, text, rest string) []string {
	out := make([]string, len(args))
	for i, arg := range args {
		out[i] = expand(arg, text, rest)
	}
	return out
}
