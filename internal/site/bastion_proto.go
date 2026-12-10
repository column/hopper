package site

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The line protocol of `columnctl bastion attach`, from bastion/README.md in
// the column monorepo: one JSON request per line in, one JSON event per line
// out.
const attachVersion = 1

const (
	opStart = "start"
	opFetch = "fetch"
	opKill  = "kill"
	opInfo  = "info"

	eventReady = "ready"
	eventOut   = "out"
	eventErr   = "err"
	eventExit  = "exit"
	eventInfo  = "info"
	eventError = "error"
)

// sshConnectionLost is attach's exit status when the connection drops.
const sshConnectionLost = 255

const (
	stderrLinesKept = 8
	eventLogLimit   = 200
)

type attachRequest struct {
	Op   string   `json:"op"`
	ID   string   `json:"id,omitempty"`
	Argv []string `json:"argv,omitempty"`
	// Files are written to a new directory that the command runs in; each
	// is base64 on the wire.
	Files  map[string][]byte `json:"files,omitempty"`
	Offset *streamOffsets    `json:"offset,omitempty"`
}

// streamOffsets are byte offsets into a command's stdout and stderr.
type streamOffsets struct {
	Out int64 `json:"out"`
	Err int64 `json:"err"`
}

type attachEvent struct {
	Event   string       `json:"event"`
	Version int          `json:"version,omitempty"`
	ID      string       `json:"id,omitempty"`
	Offset  int64        `json:"offset,omitempty"`
	Data    []byte       `json:"data,omitempty"`
	Code    *int         `json:"code,omitempty"`
	Info    *BastionInfo `json:"info,omitempty"`
	Error   string       `json:"error,omitempty"`
}

// BastionInfo is the bastion's own view of where its commands land.
type BastionInfo struct {
	MinutesLeft  *int             `json:"minutes_left,omitempty"`
	Commit       string           `json:"commit,omitempty"`
	Profiles     []BastionProfile `json:"profiles"`
	KubeContexts []string         `json:"kube_contexts"`
}

type BastionProfile struct {
	Name    string `json:"name"`
	Account string `json:"account"`
	Role    string `json:"role"`
}

// newCommandID is unique for the life of a bastion, which refuses a start
// with an ID it has seen.
func newCommandID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make a command ID: %w", err)
	}
	return "hopper-" + hex.EncodeToString(b), nil
}

type subscription struct {
	events chan attachEvent
	gone   chan struct{}
}

// attachConn is one attach process. This process is the only writer to its
// stdin; one reader routes its events to the commands waiting on them.
type attachConn struct {
	cmd *exec.Cmd

	writeMu sync.Mutex
	stdin   io.WriteCloser
	enc     *json.Encoder

	mu      sync.Mutex
	streams map[string]*subscription
	stderr  []string
	refused string

	infos     chan *BastionInfo
	ready     chan struct{}
	readyOnce sync.Once
	done      chan struct{}
	exitCode  int
	waitErr   error
}

// dialAttach starts attach in a session of its own, with no terminal, so ssh
// asks for the PIN through SSH_ASKPASS and a Ctrl-C meant for hopper up does
// not reach it. onLine sees each line it prints on stderr.
func dialAttach(
	argv, env []string,
	dir string,
	onLine func(string),
) (*attachConn, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env, cmd.Dir = env, dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("attach stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("attach stdout: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("attach stderr: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", strings.Join(argv, " "), err)
	}
	c := &attachConn{
		cmd:     cmd,
		stdin:   stdin,
		enc:     json.NewEncoder(stdin),
		streams: map[string]*subscription{},
		infos:   make(chan *BastionInfo, 1),
		ready:   make(chan struct{}),
		done:    make(chan struct{}),
	}
	var readers sync.WaitGroup
	readers.Go(func() { c.readEvents(stdout) })
	readers.Go(func() { c.readStderr(stderr, onLine) })
	go func() {
		readers.Wait()
		err := cmd.Wait()
		c.exitCode = cmd.ProcessState.ExitCode()
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			c.waitErr = err
		}
		close(c.done)
	}()
	return c, nil
}

func (c *attachConn) readEvents(stdout io.Reader) {
	r := bufio.NewReader(stdout)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			c.route(line)
		}
		if err != nil {
			return
		}
	}
}

func (c *attachConn) route(line []byte) {
	var e attachEvent
	if err := json.Unmarshal(line, &e); err != nil {
		slog.Warn("attach sent a line hopper cannot read", "line", clip(string(line)), "err", err)
		return
	}
	switch e.Event {
	case eventReady:
		if e.Version != attachVersion {
			c.refuse(fmt.Sprintf("attach speaks protocol version %d and this hopper speaks %d; update whichever is older", e.Version, attachVersion))
			return
		}
		c.readyOnce.Do(func() { close(c.ready) })
	case eventInfo:
		select {
		case c.infos <- e.Info:
		default:
		}
	case eventOut, eventErr, eventExit:
		c.deliver(e)
	case eventError:
		if e.ID != "" {
			c.deliver(e)
			return
		}
		slog.Warn("the bastion refused a request", "err", e.Error)
	}
}

func (c *attachConn) deliver(e attachEvent) {
	c.mu.Lock()
	s := c.streams[e.ID]
	c.mu.Unlock()
	if s == nil {
		return
	}
	select {
	case s.events <- e:
	case <-s.gone:
	}
}

func (c *attachConn) subscribe(id string) *subscription {
	s := &subscription{events: make(chan attachEvent, 64), gone: make(chan struct{})}
	c.mu.Lock()
	c.streams[id] = s
	c.mu.Unlock()
	return s
}

func (c *attachConn) unsubscribe(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.streams[id]; s != nil {
		close(s.gone)
		delete(c.streams, id)
	}
}

func (c *attachConn) send(req attachRequest) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.enc.Encode(req); err != nil {
		return fmt.Errorf("send %s to attach: %w", req.Op, err)
	}
	return nil
}

// info asks the bastion where its commands land.
func (c *attachConn) info(ctx context.Context, timeout time.Duration) (*BastionInfo, error) {
	select {
	case <-c.infos:
	default:
	}
	if err := c.send(attachRequest{Op: opInfo}); err != nil {
		return nil, err
	}
	select {
	case info := <-c.infos:
		if info == nil {
			return nil, errors.New("the bastion sent an info event with nothing in it")
		}
		return info, nil
	case <-c.done:
		return nil, errors.New(c.endReason())
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(timeout):
		return nil, fmt.Errorf("the bastion did not say where its commands land within %s", timeout)
	}
}

func (c *attachConn) refuse(reason string) {
	c.mu.Lock()
	c.refused = reason
	c.mu.Unlock()
	c.closeStdin()
}

// closeStdin ends the requests, which closes the connection once the
// bastion has read them. Commands keep running there.
func (c *attachConn) closeStdin() {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.stdin.Close(); err != nil && !errors.Is(err, io.ErrClosedPipe) && !errors.Is(err, syscall.EBADF) {
		slog.Debug("close attach stdin", "err", err)
	}
}

// close ends the requests and, if attach has not exited within grace, kills
// it and the ssh it started.
func (c *attachConn) close(grace time.Duration) {
	c.closeStdin()
	select {
	case <-c.done:
		return
	case <-time.After(grace):
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if err := syscall.Kill(-c.cmd.Process.Pid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
			slog.Warn("stop attach", "pid", c.cmd.Process.Pid, "signal", sig, "err", err)
		}
		select {
		case <-c.done:
			return
		case <-time.After(grace):
		}
	}
	<-c.done
}

// endReason says why attach exited, in the words Ben needs to act on it.
// Only valid once done is closed.
func (c *attachConn) endReason() string {
	c.mu.Lock()
	refused, said := c.refused, strings.Join(c.stderr, "\n")
	c.mu.Unlock()
	readyBefore := false
	select {
	case <-c.ready:
		readyBefore = true
	default:
	}
	var reason string
	switch {
	case refused != "":
		reason = refused
	case c.waitErr != nil:
		reason = "attach failed: " + c.waitErr.Error()
	case !readyBefore:
		reason = fmt.Sprintf("the bastion did not start (attach exited with status %d)", c.exitCode)
	case c.exitCode == sshConnectionLost:
		reason = "the connection to the bastion dropped"
	case c.exitCode == 0:
		reason = "the bastion closed the connection: 15 minutes without a command, or the YubiKey was unplugged"
	default:
		reason = fmt.Sprintf("attach exited with status %d", c.exitCode)
	}
	if said != "" {
		reason += "\n" + said
	}
	return reason
}

// readStderr keeps attach's last few lines for endReason and passes each on.
// columnctl redraws a spinner with \r, so that ends a line too.
func (c *attachConn) readStderr(stderr io.Reader, onLine func(string)) {
	scanner := bufio.NewScanner(stderr)
	scanner.Split(scanTerminalLines)
	for scanner.Scan() {
		line := cleanTerminalLine(scanner.Text())
		if line == "" {
			continue
		}
		c.mu.Lock()
		c.stderr = append(c.stderr, line)
		if len(c.stderr) > stderrLinesKept {
			c.stderr = c.stderr[len(c.stderr)-stderrLinesKept:]
		}
		c.mu.Unlock()
		slog.Info("bastion attach", "line", line)
		onLine(line)
	}
}

func scanTerminalLines(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

var terminalEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func cleanTerminalLine(line string) string {
	line = terminalEscape.ReplaceAllString(line, "")
	line = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, line)
	return strings.TrimSpace(line)
}

func clip(s string) string {
	if len(s) <= eventLogLimit {
		return s
	}
	return s[:eventLogLimit] + "…"
}
