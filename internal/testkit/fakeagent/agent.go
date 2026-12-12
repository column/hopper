package fakeagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	commandTimeout = 30 * time.Second
	// maxBlocks is how many times in a row a Stop hook may block before the
	// agent ends the turn anyway.
	maxBlocks      = 3
	bracketedPaste = "\x1b[?2004h"
)

// Args is what the fake agent takes from its command line: its own --script,
// and the flags a harness command carries that change what it does.
type Args struct {
	Script   string
	Settings string
	Model    string
	Resume   string
	Argv     []string
}

// ParseArgs reads the agent's own --script and the flags hopper gives Claude
// Code or Codex. Any other flag is accepted and ignored, as a harness flag
// the fake has no use for.
func ParseArgs(argv []string) (Args, error) {
	a := Args{Argv: argv}
	withValue := map[string]*string{
		"--script":   &a.Script,
		"--settings": &a.Settings,
		"--model":    &a.Model,
		"--resume":   &a.Resume,
		"--add-dir":  nil,
		"--enable":   nil,
		"--config":   nil,
		"-c":         nil,
	}
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if name, value, ok := strings.Cut(arg, "="); ok && strings.HasPrefix(name, "--") {
			if dest := withValue[name]; dest != nil {
				*dest = value
			}
			continue
		}
		dest, takesValue := withValue[arg]
		switch {
		case takesValue:
			if i+1 >= len(argv) {
				return Args{}, fmt.Errorf("%s needs a value", arg)
			}
			i++
			if dest != nil {
				*dest = argv[i]
			}
		case arg == "resume" && i+1 < len(argv):
			// Codex resumes with a subcommand: codex resume <id>.
			i++
			a.Resume = argv[i]
		}
	}
	if a.Script == "" {
		return Args{}, errors.New("--script is required")
	}
	return a, nil
}

type agent struct {
	script    *Script
	args      Args
	hopper    string
	hooks     map[string][]string
	hooksFrom string
	native    string
	cwd       string
	out       io.Writer
	errOut    io.Writer
	matched   []int
	log       *os.File
	turn      int
	// source is the SessionStart source Codex has yet to report: Codex runs
	// that hook with its first turn, not when it opens.
	source string
	// reply is what the running turn says last.
	reply string
}

// CodexCatalog is what `codex debug models` prints, cut to what hopper reads.
const CodexCatalog = `{"models":[` +
	`{"slug":"gpt-6.3-astra","visibility":"list","priority":2},` +
	`{"slug":"gpt-6.2-sol","visibility":"list","priority":1},` +
	`{"slug":"gpt-6.2-astra","visibility":"list","priority":3},` +
	`{"slug":"codex-auto-review","visibility":"hide","priority":13}]}`

// Main runs the fake agent until its input ends or a rule exits it, and
// returns the exit code.
func Main(
	argv []string,
	stdin io.Reader,
	stdout, stderr io.Writer,
) int {
	if len(argv) >= 2 && argv[0] == "debug" && argv[1] == "models" {
		// Codex's model catalog, which hopper's settings page lists.
		fmt.Fprintln(stdout, CodexCatalog)
		return 0
	}
	if err := run(argv, stdin, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, "fakeagent:", err)
		return 1
	}
	return 0
}

func run(
	argv []string,
	stdin io.Reader,
	stdout, stderr io.Writer,
) error {
	args, err := ParseArgs(argv)
	if err != nil {
		return err
	}
	script, err := Load(args.Script)
	if err != nil {
		return err
	}
	a := &agent{
		script:  script,
		args:    args,
		hopper:  script.Hopper,
		out:     stdout,
		errOut:  stderr,
		matched: make([]int, len(script.Rules)),
	}
	if a.hopper == "" {
		a.hopper = "hopper"
	}
	if script.Dialect == "" {
		script.Dialect = Claude
	}
	if a.cwd, err = os.Getwd(); err != nil {
		return fmt.Errorf("find working directory: %w", err)
	}
	if script.Log != "" {
		if a.log, err = os.OpenFile(script.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
			return fmt.Errorf("open log: %w", err)
		}
		defer a.log.Close()
	}
	if a.hooks, a.hooksFrom, err = hookCommands(script.Dialect, args); err != nil {
		return err
	}
	a.native = args.Resume
	if a.native == "" {
		a.native = "fake-" + os.Getenv("HOPPER_SESSION")
	}
	if f, ok := stdin.(*os.File); ok {
		if err := rawTerminal(f); err != nil {
			fmt.Fprintln(stderr, "fakeagent: line editing stays on:", err)
		}
	}
	return a.loop(newInput(stdin))
}

func (a *agent) loop(in *input) error {
	fmt.Fprint(a.out, bracketedPaste)
	fmt.Fprintf(a.out, "fakeagent %s: session %s model %q resume %q\n", a.script.Dialect, a.native, a.args.Model, a.args.Resume)
	a.record(Entry{Event: "start", Argv: a.args.Argv, Model: a.args.Model, Resume: a.args.Resume, Session: a.native, HooksFrom: a.hooksFrom})
	if a.script.Dialect == Codex && !codexTrusts(a.cwd) {
		// Codex asks before its session starts in a folder with no trust
		// entry, and whatever is typed first answers the question.
		fmt.Fprintln(a.out, "Do you trust the contents of this directory? 1. Yes 2. No")
		a.record(Entry{Event: "trust_prompt", Text: a.cwd})
		text, err := in.next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read input: %w", err)
		}
		a.record(Entry{Event: "trust_answered", Text: text})
	}
	source := "startup"
	if a.args.Resume != "" {
		source = "resume"
	}
	if a.script.Dialect == Codex {
		a.source = source
		fmt.Fprintln(a.out, "› Ask Codex to do anything")
	} else {
		a.fire("SessionStart", map[string]any{"source": source})
	}
	for {
		text, err := in.next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read input: %w", err)
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		if exit := a.prompt(text); exit {
			return nil
		}
	}
}

// prompt runs one turn for text and reports whether the agent should exit.
func (a *agent) prompt(text string) bool {
	text = strings.TrimSpace(text)
	fmt.Fprintf(a.out, "got: %s\n", text)
	rule, rest := a.match(text)
	if rule != nil && rule.Drop {
		a.record(Entry{Event: "dropped", Text: text})
		return false
	}
	a.turn++
	a.reply = ""
	if rule != nil {
		a.reply = expand(rule.Reply, text, rest)
	}
	a.record(Entry{Event: "prompt", Text: text})
	if a.source != "" {
		a.fire("SessionStart", map[string]any{"source": a.source})
		a.source = ""
	}
	a.fire("UserPromptSubmit", map[string]any{"prompt": text})
	if rule == nil {
		a.stop()
		return false
	}
	a.steps(rule, text, rest)
	switch {
	case rule.Exit:
		a.exit()
		return true
	case rule.Hang:
		a.record(Entry{Event: "hang"})
		return false
	}
	a.stop()
	return false
}

// stop fires the Stop hook. A block hands its reason to the script as text
// that arrived, as the harness hands it to the model, then fires Stop again
// marked as the continuation.
func (a *agent) stop() {
	extra := a.said()
	for blocks := 0; ; blocks++ {
		extra["stop_hook_active"] = blocks > 0
		out := a.fire("Stop", extra)
		reason := blockReason(out)
		if reason == "" {
			return
		}
		fmt.Fprintf(a.out, "blocked: %s\n", truncate(out, 120))
		a.record(Entry{Event: "blocked", Text: reason})
		if blocks+1 >= maxBlocks {
			return
		}
		if rule, rest := a.match(reason); rule != nil && !rule.Drop {
			a.steps(rule, reason, rest)
		}
	}
}

func (a *agent) exit() {
	a.record(Entry{Event: "exit"})
	if a.script.Dialect == Claude {
		a.fire("SessionEnd", map[string]any{"reason": "other"})
	}
}

func (a *agent) match(text string) (*Rule, string) {
	for i := range a.script.Rules {
		r := &a.script.Rules[i]
		if r.Times > 0 && a.matched[i] >= r.Times {
			continue
		}
		after, found := strings.CutPrefix(text, r.When)
		if !found || !strings.Contains(text, r.Has) {
			continue
		}
		a.matched[i]++
		return r, strings.TrimSpace(after)
	}
	return nil, ""
}

func (a *agent) steps(
	rule *Rule,
	text, rest string,
) {
	for _, step := range rule.Steps {
		if step.Hook != "" {
			a.fire(step.Hook, step.Payload)
			continue
		}
		if step.Write != nil {
			a.write(*step.Write, text, rest)
			continue
		}
		if len(step.Run) > 0 {
			argv := expandAll(step.Run, text, rest)
			out, err := a.command(nil, argv[0], argv[1:]...)
			fmt.Fprint(a.out, string(out))
			a.record(Entry{Event: "run", Argv: argv, Output: string(out), Err: errString(err)})
			continue
		}
		args := expandAll(step.Hopper, text, rest)
		out, err := a.command(nil, a.hopper, args...)
		fmt.Fprint(a.out, string(out))
		a.record(Entry{Event: "hopper", Argv: args, Output: string(out), Err: errString(err)})
	}
}

func (a *agent) write(w Write, text, rest string) {
	path := w.Path
	if !filepath.IsAbs(path) {
		path = filepath.Join(a.cwd, path)
	}
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err == nil {
		err = os.WriteFile(path, []byte(expand(w.Text, text, rest)), 0o644)
	}
	a.record(Entry{Event: "write", Text: path, Err: errString(err)})
}

// fire runs the commands the harness would for event, with the dialect's
// payload on stdin, and returns what they printed.
func (a *agent) fire(event string, extra map[string]any) string {
	payload := a.payload(event, extra)
	data, err := json.Marshal(payload)
	if err != nil {
		a.record(Entry{Event: "hook", Hook: event, Err: err.Error()})
		return ""
	}
	commands, ok := a.hooks[event]
	if a.hooks == nil {
		commands, ok = []string{shellQuote(a.hopper) + " hook " + event}, true
	}
	if !ok {
		return ""
	}
	var stdout strings.Builder
	for _, c := range commands {
		out, err := a.command(data, "sh", "-c", c)
		stdout.Write(out)
		a.record(Entry{Event: "hook", Hook: event, Text: string(data), Output: string(out), Err: errString(err)})
	}
	return strings.TrimSpace(stdout.String())
}

func (a *agent) payload(event string, extra map[string]any) map[string]any {
	p := map[string]any{
		"session_id":      a.native,
		"hook_event_name": event,
		"cwd":             a.cwd,
		"transcript_path": "",
	}
	if a.script.Dialect == Codex {
		p["model"] = a.args.Model
		p["permission_mode"] = "bypassPermissions"
		if event == "UserPromptSubmit" || event == "Stop" {
			p["turn_id"] = fmt.Sprintf("turn-%d", a.turn)
		}
	}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

// command returns stdout; stderr goes to the agent's own, so it shows in the pane.
func (a *agent) command(
	stdin []byte,
	name string,
	args ...string,
) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = a.errOut
	err := cmd.Run()
	return out.Bytes(), err
}

func (a *agent) record(e Entry) {
	if a.log == nil {
		return
	}
	e.At = time.Now().UTC()
	if e.Session == "" {
		e.Session = a.native
	}
	data, err := json.Marshal(e)
	if err != nil {
		fmt.Fprintln(a.errOut, "fakeagent: encode log entry:", err)
		return
	}
	if _, err := a.log.Write(append(data, '\n')); err != nil {
		fmt.Fprintln(a.errOut, "fakeagent: write log:", err)
	}
}

// hookCommands reads the hook commands the harness would: Claude Code's from
// its --settings file, Codex's from $CODEX_HOME/hooks.json. Without either,
// nil means each hook runs `<hopper> hook <event>`. The fake never reads
// ~/.codex, so a test cannot run the user's own hooks.
func hookCommands(dialect Dialect, args Args) (map[string][]string, string, error) {
	path := args.Settings
	if dialect == Codex {
		path = ""
		if dir := os.Getenv("CODEX_HOME"); dir != "" {
			path = filepath.Join(dir, "hooks.json")
		}
	}
	if path == "" {
		return nil, "", nil
	}
	hooks, err := readHookCommands(path)
	if dialect == Codex && errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	return hooks, path, nil
}

// readHookCommands reads the hook commands from a Claude Code settings file
// or a Codex hooks.json, which share their shape.
func readHookCommands(path string) (map[string][]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read hooks: %w", err)
	}
	var settings struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, fmt.Errorf("parse hooks %s: %w", path, err)
	}
	hooks := map[string][]string{}
	for event, groups := range settings.Hooks {
		for _, g := range groups {
			for _, h := range g.Hooks {
				if h.Type == "command" {
					hooks[event] = append(hooks[event], h.Command)
				}
			}
		}
	}
	return hooks, nil
}

// blockReason is the reason in a hook's {"decision":"block"} output, which
// Claude Code and Codex share.
func blockReason(out string) string {
	var decision struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if json.Unmarshal([]byte(out), &decision) != nil || decision.Decision != "block" {
		return ""
	}
	return decision.Reason
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// codexTrusts reports whether $CODEX_HOME/config.toml has a
// [projects."<dir>"] table with trust_level = "trusted", for dir or the path
// it resolves to. It is a line scan, separate from hopper's writer, and with
// no CODEX_HOME it reports true: the fake never reads ~/.codex.
func codexTrusts(dir string) bool {
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		return true
	}
	data, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil {
		return false
	}
	dirs := []string{dir}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dirs = append(dirs, resolved)
	}
	headers := map[string]bool{}
	for _, d := range dirs {
		quoted, _ := json.Marshal(d)
		headers["[projects."+string(quoted)+"]"] = true
		headers["[projects.'"+d+"']"] = true
	}
	inTable := false
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inTable = headers[line]
			continue
		}
		if !inTable {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		value = strings.TrimSpace(value)
		if ok && strings.TrimSpace(key) == "trust_level" && (value == `"trusted"` || value == "'trusted'") {
			return true
		}
	}
	return false
}
