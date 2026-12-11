package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	defaultTimeout = 10 * time.Second
	clientTerm     = "xterm-256color"
	clientStopWait = 2 * time.Second
)

type Tmux struct {
	socket  string
	timeout time.Duration
	env     []string
}

type Session struct {
	Name    string
	Dir     string
	Env     map[string]string
	Command []string
}

func New(socket string) *Tmux {
	return &Tmux{socket: socket, timeout: defaultTimeout, env: serverEnv(os.Environ())}
}

func (t *Tmux) Socket() string {
	return t.socket
}

// SocketPath is where the tmux server's socket lives: TMUX_TMPDIR (or /tmp)
// under tmux-<uid>, as tmux itself resolves -L.
func (t *Tmux) SocketPath() string {
	dir := os.Getenv("TMUX_TMPDIR")
	if dir == "" {
		dir = "/tmp"
	}
	return filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), t.socket)
}

// EnsureTmpDir creates TMUX_TMPDIR when it is set and missing. tmux does
// not create it: it puts its socket under /tmp instead, away from the one
// SocketPath names.
func EnsureTmpDir() error {
	dir := os.Getenv("TMUX_TMPDIR")
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create TMUX_TMPDIR %s: %w", dir, err)
	}
	return nil
}

func (t *Tmux) NewSession(ctx context.Context, s Session) error {
	args := []string{"new-session", "-d", "-s", s.Name, "-c", s.Dir, "-x", "200", "-y", "50"}
	for _, k := range slices.Sorted(maps.Keys(s.Env)) {
		args = append(args, "-e", k+"="+s.Env[k])
	}
	args = append(args, "--")
	args = append(args, s.Command...)
	if _, err := t.Run(ctx, nil, args...); err != nil {
		return err
	}
	// The page shows each pane on its own, so tmux's status line is noise.
	// Set globally, it also leaves the sessions already running.
	if _, err := t.Run(ctx, nil, "set-option", "-g", "status", "off"); err != nil {
		return fmt.Errorf("tmux hide status line: %w", err)
	}
	return nil
}

// EnsureSession creates the session unless one by that name already runs.
func (t *Tmux) EnsureSession(ctx context.Context, s Session) error {
	exists, err := t.HasSession(ctx, s.Name)
	if err != nil || exists {
		return err
	}
	err = t.NewSession(ctx, s)
	if err == nil {
		return nil
	}
	// Another caller may have created it between the check and new-session.
	if exists, hasErr := t.HasSession(ctx, s.Name); hasErr == nil && exists {
		return nil
	}
	return err
}

func (t *Tmux) HasSession(ctx context.Context, name string) (bool, error) {
	_, err := t.Run(ctx, nil, "has-session", "-t", sessionTarget(name))
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (t *Tmux) KillSession(ctx context.Context, name string) error {
	_, err := t.Run(ctx, nil, "kill-session", "-t", sessionTarget(name))
	return err
}

func (t *Tmux) KillServer(ctx context.Context) error {
	_, err := t.Run(ctx, nil, "kill-server")
	return err
}

func (t *Tmux) LoadBuffer(
	ctx context.Context,
	buffer, text string,
) error {
	_, err := t.Run(ctx, strings.NewReader(text), "load-buffer", "-b", buffer, "-")
	return err
}

// PasteBuffer pastes with bracketed-paste markers so a multi-line message
// arrives as one message, and deletes the buffer afterwards.
func (t *Tmux) PasteBuffer(
	ctx context.Context,
	buffer, session string,
) error {
	_, err := t.Run(ctx, nil, "paste-buffer", "-p", "-d", "-b", buffer, "-t", paneTarget(session))
	return err
}

func (t *Tmux) SendKeys(
	ctx context.Context,
	session string,
	keys ...string,
) error {
	_, err := t.Run(ctx, nil, append([]string{"send-keys", "-t", paneTarget(session)}, keys...)...)
	return err
}

func (t *Tmux) CapturePane(ctx context.Context, session string) (string, error) {
	out, err := t.Run(ctx, nil, "capture-pane", "-p", "-t", paneTarget(session))
	return string(out), err
}

func (t *Tmux) SetSessionOption(
	ctx context.Context,
	session, option, value string,
) error {
	// set-option takes a pane target; a bare "=name" finds no session.
	_, err := t.Run(ctx, nil, "set-option", "-t", paneTarget(session), option, value)
	return err
}

// AttachCommand is a tmux client for a terminal: it runs until ctx ends, its
// terminal hangs up or the session ends. Stopping it detaches the client and
// leaves the session running. -u keeps the client drawing UTF-8 when the
// daemon runs without a UTF-8 locale.
func (t *Tmux) AttachCommand(ctx context.Context, session string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "tmux", "-u", "-L", t.socket, "attach-session", "-t", sessionTarget(session))
	cmd.Env = append(withoutVar(t.env, "TERM"), "TERM="+clientTerm)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGHUP) }
	cmd.WaitDelay = clientStopWait
	return cmd
}

func (t *Tmux) Run(
	ctx context.Context,
	stdin io.Reader,
	args ...string,
) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "tmux", append([]string{"-L", t.socket}, args...)...)
	cmd.Env = t.env
	cmd.Stdin = stdin
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return out.Bytes(), fmt.Errorf("tmux %s: %s: %w", args[0], strings.TrimSpace(out.String()), err)
	}
	return out.Bytes(), nil
}

// A bare -t name falls back to prefix matching when no session has exactly
// that name, so a message for s-1 could land in s-10. "=" forbids that.
func sessionTarget(name string) string {
	return "=" + name
}

func paneTarget(name string) string {
	return "=" + name + ":"
}

// serverEnv is the environment a tmux server starts with, which every session
// inherits. A daemon started from inside a Claude Code session must not pass
// that session's identity on to the sessions it launches. Dropping
// CLAUDE_CODE_OAUTH_TOKEN also makes sessions use the user's claude.ai login,
// which carries Slack and the other connectors; the token does not.
func serverEnv(environ []string) []string {
	var env []string
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if isInheritedSessionVar(name) {
			continue
		}
		env = append(env, kv)
	}
	return env
}

func withoutVar(env []string, name string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		return strings.HasPrefix(kv, name+"=")
	})
}

func isInheritedSessionVar(name string) bool {
	switch name {
	case "CLAUDECODE", "CLAUDE_PID", "CLAUDE_EFFORT", "TMUX", "TMUX_PANE", "HOPPER_SESSION":
		return true
	}
	return strings.HasPrefix(name, "CLAUDE_CODE_")
}
