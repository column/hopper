package session

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/column/hopper/internal/harness"
	"github.com/column/hopper/internal/tmux"
)

const (
	defaultConfirmTimeout = 5 * time.Second
	defaultPasteSettle    = 200 * time.Millisecond
	defaultPollInterval   = 2 * time.Second
	defaultReadyPoll      = 500 * time.Millisecond
	maxSendAttempts       = 4
	maxRememberedPrompts  = 16
)

type TmuxRunner struct {
	tmux      *tmux.Tmux
	home      string
	hopperBin string
	// commands replaces a harness's command, by harness name.
	commands map[string][]string

	// repos are the main checkouts of the configured repos.
	repos          []string
	lookup         func(name string) (harness.Kind, error)
	trust          func(ctx context.Context, kind harness.Kind, dir string) error
	confirmTimeout time.Duration
	pasteSettle    time.Duration
	pollInterval   time.Duration
	readyPoll      time.Duration

	prepareMu sync.Mutex
	events    chan Event
	mu        sync.Mutex
	live      map[string]*liveSession
}

type liveSession struct {
	tmuxName string
	// launched is false until tmux has created the session, so a poll during
	// the launch does not take the missing session for a dead one.
	launched bool
	started  bool
	running  bool
	ended    bool
	// ready is the harness's ReadyOnScreen, for a harness that reports its
	// start only with its first turn.
	ready   func(screen string) bool
	prompts []string
	changed chan struct{}
	sending chan struct{}
}

func NewTmuxRunner(
	tm *tmux.Tmux,
	home, hopperBin string,
) *TmuxRunner {
	return &TmuxRunner{
		tmux:           tm,
		home:           home,
		hopperBin:      hopperBin,
		commands:       map[string][]string{},
		lookup:         harness.Lookup,
		trust:          func(ctx context.Context, kind harness.Kind, dir string) error { return kind.Trust(ctx, dir) },
		confirmTimeout: defaultConfirmTimeout,
		pasteSettle:    defaultPasteSettle,
		pollInterval:   defaultPollInterval,
		readyPoll:      defaultReadyPoll,
		events:         make(chan Event, 64),
		live:           map[string]*liveSession{},
	}
}

// WithCommands replaces the command of each named harness, for a scratch
// daemon that runs a fake agent.
func (r *TmuxRunner) WithCommands(commands map[string][]string) *TmuxRunner {
	for name, argv := range commands {
		r.commands[name] = slices.Clone(argv)
	}
	return r
}

// WithRepos sets the main checkouts of the configured repos, the only
// repositories whose folders hopper marks trusted.
func (r *TmuxRunner) WithRepos(paths []string) *TmuxRunner {
	r.repos = slices.Clone(paths)
	return r
}

// trustFolders marks the session's folders trusted before its harness
// starts. Claude Code asks before it loads an --add-dir it has not seen, as
// it does for the working folder, so the skills root is trusted too.
func (r *TmuxRunner) trustFolders(ctx context.Context, kind harness.Kind, dir, skillsRoot string) error {
	for _, d := range append(r.trustedDirs(ctx, kind, dir), skillsRoot) {
		if d == "" {
			continue
		}
		if err := r.trust(ctx, kind, d); err != nil {
			return fmt.Errorf("trust %s: %w", d, err)
		}
	}
	return nil
}

// trustedDirs are the folders a session in dir is trusted in. Codex keeps
// trust per folder, so dir is. Claude Code, for a worktree, asks about the
// folder and its repository and keeps the answer on the main checkout's
// entry, so for it dir and that main checkout are trusted, found from dir's
// git common dir, and only when the main checkout is a configured repo. A
// folder outside them is left for Claude Code to ask about.
func (r *TmuxRunner) trustedDirs(ctx context.Context, kind harness.Kind, dir string) []string {
	if dir == "" {
		return nil
	}
	if kind.Name != harness.Claude {
		return []string{dir}
	}
	root := harness.MainCheckout(ctx, dir)
	if root == "" || !slices.ContainsFunc(r.repos, func(repo string) bool { return samePath(repo, root) }) {
		slog.Info("left a folder outside the configured repos untrusted", "dir", dir, "repository", root)
		return nil
	}
	if samePath(dir, root) {
		return []string{dir}
	}
	return []string{dir, root}
}

func samePath(a, b string) bool {
	resolve := func(p string) string {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return real
		}
		return filepath.Clean(p)
	}
	return resolve(a) == resolve(b)
}

func (r *TmuxRunner) CreateWorkspace(_ context.Context, spec WorkspaceSpec) (Workspace, error) {
	info, err := os.Stat(spec.Dir)
	if err != nil {
		return Workspace{}, fmt.Errorf("workspace %s: %w", spec.Dir, err)
	}
	if !info.IsDir() {
		return Workspace{}, fmt.Errorf("workspace %s is not a directory", spec.Dir)
	}
	return Workspace(spec), nil
}

func (r *TmuxRunner) StartSession(ctx context.Context, spec Spec) (Ref, error) {
	ref := Ref{ID: spec.ID, TmuxName: spec.ID}
	kind, err := r.lookup(spec.Harness)
	if err != nil {
		return Ref{}, err
	}
	launch, err := r.prepare(kind)
	if err != nil {
		return Ref{}, err
	}
	if err := r.trustFolders(ctx, kind, spec.Dir, launch.SkillsRoot); err != nil {
		return Ref{}, err
	}
	launch.Command = r.commands[kind.Name]
	launch.Model = spec.Model
	launch.ResumeID = spec.ResumeID
	argv, err := kind.Command(launch)
	if err != nil {
		return Ref{}, err
	}

	env := maps.Clone(launch.Env)
	if env == nil {
		env = map[string]string{}
	}
	env["HOPPER_SESSION"], env["HOPPER_HOME"] = spec.ID, r.home

	// Track before launching: the harness can report SessionStart before
	// new-session returns.
	r.track(ref, false, false, false).ready = kind.ReadyOnScreen
	err = r.tmux.NewSession(ctx, tmux.Session{
		Name:    ref.TmuxName,
		Dir:     spec.Dir,
		Env:     env,
		Command: argv,
	})
	if err != nil {
		r.forget(ref.ID)
		return Ref{}, err
	}
	r.markLaunched(ref.ID)
	r.configure(ctx, ref.TmuxName)
	slog.Info("session launched", "session", ref.ID, "harness", kind.Name, "bin", argv[0], "dir", spec.Dir, "tmux_socket", r.tmux.Socket())
	return ref, nil
}

// prepare rewrites the harness's files on every start, so a new hopper's
// hooks and skills reach the next session. Starts share the files.
func (r *TmuxRunner) prepare(kind harness.Kind) (harness.Launch, error) {
	r.prepareMu.Lock()
	defer r.prepareMu.Unlock()
	launch, err := kind.Prepare(r.home, r.hopperBin)
	if err != nil {
		return harness.Launch{}, fmt.Errorf("prepare %s: %w", kind.Name, err)
	}
	return launch, nil
}

func (r *TmuxRunner) markLaunched(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l, ok := r.live[id]; ok {
		l.launched = true
	}
}

func (r *TmuxRunner) configure(ctx context.Context, name string) {
	if err := r.tmux.SetSessionOption(ctx, name, "mouse", "on"); err != nil {
		slog.Warn("configure tmux session", "session", name, "err", err)
	}
	commands := [][]string{
		{"set-option", "-s", "extended-keys", "always"},
		{"set-option", "-s", "terminal-features[99]", "xterm*:extkeys"},
		{"set-option", "-s", "set-clipboard", "on"},
		// Claude Code reads Escape+Enter as a newline; Shift+Enter does not reliably reach it through tmux.
		{"bind-key", "-n", "S-Enter", "send-keys", "Escape", "Enter"},
	}
	for _, args := range commands {
		if _, err := r.tmux.Run(ctx, nil, args...); err != nil {
			slog.Warn("configure tmux session", "session", name, "err", err)
		}
	}
}

// Watch adopts a session. One whose harness reports its start only with the
// first turn, and has not taken one, is started once its screen is ready.
func (r *TmuxRunner) Watch(ref Ref, a Adopted) {
	var ready func(string) bool
	if kind, err := r.lookup(a.Harness); err == nil {
		ready = kind.ReadyOnScreen
	}
	started := a.Started || a.Running || ready == nil
	r.track(ref, true, started, a.Running).ready = ready
}

func (r *TmuxRunner) Observe(ev Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.live[ev.SessionID]
	if l == nil {
		return
	}
	switch ev.Signal.Kind {
	case harness.SignalSessionStarted:
		l.started = true
	case harness.SignalTurnStarted:
		l.started = true
		l.running = true
		l.prompts = append(l.prompts, ev.Signal.Prompt)
		if n := len(l.prompts); n > maxRememberedPrompts {
			l.prompts = l.prompts[n-maxRememberedPrompts:]
		}
	case harness.SignalTurnEnded:
		l.running = false
	case harness.SignalSessionEnded:
		l.ended = true
		delete(r.live, ev.SessionID)
	}
	close(l.changed)
	l.changed = make(chan struct{})
}

// Send pastes msg and waits for the session's prompt-submit signal carrying
// it. The first retry only presses Enter: when the paste landed but Enter
// arrived before the TUI took it in, pasting again would submit the text
// twice. An empty Enter is ignored by the harness.
func (r *TmuxRunner) Send(
	ctx context.Context,
	ref Ref,
	msg string,
) (int, error) {
	l := r.track(ref, true, true, false)
	select {
	case l.sending <- struct{}{}:
	case <-ctx.Done():
		return 0, fmt.Errorf("wait for another send to %s: %w", ref.ID, ctx.Err())
	}
	defer func() { <-l.sending }()

	if err := r.waitIdle(ctx, ref, l); err != nil {
		return 0, fmt.Errorf("wait for %s to be idle: %w", ref.ID, err)
	}
	r.mu.Lock()
	l.prompts = nil
	r.mu.Unlock()

	want := normalizePrompt(msg)
	confirmed := func(l *liveSession) bool {
		for _, p := range l.prompts {
			if strings.Contains(normalizePrompt(p), want) {
				return true
			}
		}
		return false
	}
	for attempt := 1; attempt <= maxSendAttempts; attempt++ {
		var err error
		if attempt == 2 {
			err = r.tmux.SendKeys(ctx, ref.TmuxName, "Enter")
		} else {
			err = r.paste(ctx, ref, msg)
		}
		if err != nil {
			return attempt, fmt.Errorf("deliver to %s: %w", ref.ID, err)
		}
		ok, err := r.waitFor(ctx, l, r.confirmTimeout, confirmed)
		if err != nil {
			return attempt, fmt.Errorf("wait for %s to confirm: %w", ref.ID, err)
		}
		if ok {
			slog.Info("message confirmed", "session", ref.ID, "attempts", attempt)
			return attempt, nil
		}
		slog.Warn("message not confirmed", "session", ref.ID, "attempt", attempt, "timeout", r.confirmTimeout)
	}
	return maxSendAttempts, fmt.Errorf("send to %s: %w after %d attempts", ref.ID, ErrNotConfirmed, maxSendAttempts)
}

// waitIdle waits until the session has started and runs no turn. A session
// whose harness reports its start only with the first turn has started once
// its screen shows it waiting for input; its screen is read every readyPoll.
func (r *TmuxRunner) waitIdle(ctx context.Context, ref Ref, l *liveSession) error {
	idle := func(l *liveSession) bool { return l.started && !l.running }
	for {
		r.mu.Lock()
		ready, started := l.ready, l.started
		r.mu.Unlock()
		var poll time.Duration
		if ready != nil && !started {
			poll = r.readyPoll
		}
		ok, err := r.waitFor(ctx, l, poll, idle)
		if err != nil || ok {
			return err
		}
		screen, err := r.Screen(ctx, ref)
		if err != nil {
			return fmt.Errorf("read the screen of %s: %w", ref.ID, err)
		}
		if ready(screen) {
			r.markStarted(ref.ID)
			slog.Info("session is waiting for input; counted as started", "session", ref.ID)
		}
	}
}

func (r *TmuxRunner) markStarted(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.live[id]
	if !ok || l.started {
		return
	}
	l.started = true
	close(l.changed)
	l.changed = make(chan struct{})
}

func (r *TmuxRunner) paste(
	ctx context.Context,
	ref Ref,
	msg string,
) error {
	buffer := "hopper-" + ref.ID
	if err := r.tmux.LoadBuffer(ctx, buffer, msg); err != nil {
		return err
	}
	if err := r.tmux.PasteBuffer(ctx, buffer, ref.TmuxName); err != nil {
		return err
	}
	// Enter sent before the TUI has taken in the paste leaves the text sitting unsubmitted.
	select {
	case <-time.After(r.pasteSettle):
	case <-ctx.Done():
		return ctx.Err()
	}
	return r.tmux.SendKeys(ctx, ref.TmuxName, "Enter")
}

func normalizePrompt(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}

// waitFor returns true once cond holds, false when timeout (if non-zero)
// passes first, and ErrEnded if the session ends while waiting.
func (r *TmuxRunner) waitFor(
	ctx context.Context,
	l *liveSession,
	timeout time.Duration,
	cond func(*liveSession) bool,
) (bool, error) {
	var expired <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		expired = timer.C
	}
	for {
		r.mu.Lock()
		ended, ok, changed := l.ended, cond(l), l.changed
		r.mu.Unlock()
		switch {
		case ok:
			return true, nil
		case ended:
			return false, ErrEnded
		}
		select {
		case <-changed:
		case <-expired:
			return false, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
}

func (r *TmuxRunner) Events() <-chan Event {
	return r.events
}

func (r *TmuxRunner) Stop(ctx context.Context, ref Ref) error {
	exists, err := r.tmux.HasSession(ctx, ref.TmuxName)
	if err != nil {
		return err
	}
	if exists {
		if err := r.tmux.KillSession(ctx, ref.TmuxName); err != nil {
			return err
		}
	}
	r.forget(ref.ID)
	return nil
}

func (r *TmuxRunner) Run(ctx context.Context) error {
	ticker := time.NewTicker(r.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := r.Poll(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("poll tmux sessions", "err", err)
			}
		}
	}
}

// Poll reports tracked sessions whose tmux session is gone. The harness may
// not get to fire its own end hook when the session is killed.
func (r *TmuxRunner) Poll(ctx context.Context) error {
	r.mu.Lock()
	tracked := make(map[string]string, len(r.live))
	for id, l := range r.live {
		if l.launched {
			tracked[id] = l.tmuxName
		}
	}
	r.mu.Unlock()

	for id, name := range tracked {
		exists, err := r.tmux.HasSession(ctx, name)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		ev := Event{SessionID: id, Signal: harness.Signal{Kind: harness.SignalSessionEnded, Reason: "tmux session gone"}}
		r.Observe(ev)
		select {
		case r.events <- ev:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (r *TmuxRunner) track(
	ref Ref,
	launched, started, running bool,
) *liveSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l, ok := r.live[ref.ID]; ok {
		return l
	}
	l := &liveSession{
		tmuxName: ref.TmuxName,
		launched: launched,
		started:  started,
		running:  running,
		changed:  make(chan struct{}),
		sending:  make(chan struct{}, 1),
	}
	r.live[ref.ID] = l
	return l
}

func (r *TmuxRunner) forget(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l, ok := r.live[id]; ok {
		l.ended = true
		close(l.changed)
		l.changed = make(chan struct{})
		delete(r.live, id)
	}
}
