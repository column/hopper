// Package crit runs Crit (crit.md) on the box for Ben to review a task's
// diff. Crit binds only loopback; hopper up reaches it through the daemon's
// box port tunnel. When Ben finishes the review, the task's unresolved
// comments go back to the daemon.
package crit

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	startTimeout = 30 * time.Second
	// readyTimeout is how long crit may take to load a large diff.
	readyTimeout = 2 * time.Minute
	// clientPoll covers crit's client polling for readiness (every 500ms)
	// before it waits for Finish Review, which it would otherwise miss.
	clientPoll      = 750 * time.Millisecond
	commandTimeout  = 30 * time.Second
	maxCommentsJSON = 8 << 20
)

// ErrNotInstalled is Open's answer on a box without crit.
var ErrNotInstalled = errors.New("crit is not installed on the box")

// Session is a review crit serves on the box.
type Session struct {
	ID   string `json:"session"`
	Port int    `json:"port"`
}

// Comment is one of Ben's comments in crit. A file comment has no lines; a
// review comment has no path either.
type Comment struct {
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Side      string `json:"side"`
	Quote     string `json:"quote"`
	Body      string `json:"body"`
	Round     int    `json:"review_round"`
}

// FinishFunc hears that Ben finished the task's review for the card key
// named. With no comments he approved it; otherwise they are what he wants
// changed. Once it returns nil, crit marks the comments resolved, so the next
// round starts clean.
type FinishFunc func(ctx context.Context, taskID, key string, comments []Comment) error

// CommandFunc makes the crit command to run in dir.
type CommandFunc func(ctx context.Context, dir string, args ...string) *exec.Cmd

type review struct {
	key    string
	dir    string
	sess   Session
	cancel context.CancelFunc
}

// Manager keeps one crit review per task. A review runs crit's blocking
// client, which returns when Ben finishes in the page.
type Manager struct {
	command  CommandFunc
	finished FinishFunc

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu      sync.Mutex
	reviews map[string]*review
}

func New(finished FinishFunc) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{
		command:  defaultCommand,
		finished: finished,
		ctx:      ctx,
		cancel:   cancel,
		reviews:  map[string]*review{},
	}
}

// crit binds 127.0.0.1 by default; the environment must not move it onto the
// network, where crit has no auth.
var scrubbed = []string{"CRIT_HOST=", "CRIT_PUBLIC_URL=", "CRIT_ALLOW_UNAUTHENTICATED_NETWORK=", "CRIT_PORT=", "CRIT_SHARE_URL="}

func defaultCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "crit", args...)
	cmd.Dir = dir
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "CRIT_")
	})
	cmd.Env = append(append(env, scrubbed...), "CRIT_NO_UPDATE_CHECK=1", "CRIT_NO_INTEGRATION_CHECK=1")
	return cmd
}

// Open has crit serve the task's diff against base, the branch the task's
// work left, from its worktree dir. key names the review card it is for: the
// same key reuses the running review, and a new one starts the next round,
// where crit shows the last round's comments as resolved or drifted.
func (m *Manager) Open(
	ctx context.Context,
	taskID, key, dir, base string,
) (Session, error) {
	sess, fresh, err := m.open(ctx, taskID, key, dir, base)
	if err != nil || !fresh {
		return sess, err
	}
	if err := m.waitReady(ctx, sess.Port); err != nil {
		m.Stop(taskID)
		return Session{}, err
	}
	return sess, nil
}

// waitReady waits for crit to load the review and its client to be waiting
// for Ben to finish.
func (m *Manager) waitReady(ctx context.Context, port int) error {
	ctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	url := fmt.Sprintf("http://127.0.0.1:%d/api/session", port)
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			switch {
			case resp.StatusCode == http.StatusServiceUnavailable:
			case resp.StatusCode >= 500:
				return fmt.Errorf("crit could not load the review: %s", strings.TrimSpace(string(body)))
			default:
				return sleep(ctx, clientPoll)
			}
		}
		if err := sleep(ctx, 200*time.Millisecond); err != nil {
			return fmt.Errorf("crit did not load the review within %s", readyTimeout)
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// open starts crit for the review, or finds it running; fresh says it started.
func (m *Manager) open(
	ctx context.Context,
	taskID, key, dir, base string,
) (Session, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ctx.Err(); err != nil {
		return Session{}, false, errors.New("the daemon is stopping")
	}
	if r, ok := m.reviews[taskID]; ok {
		if r.key == key && r.dir == dir {
			return r.sess, false, nil
		}
		m.stop(taskID)
	}
	rctx, cancel := context.WithCancel(m.ctx)
	cmd := m.command(rctx, dir, "--base-branch", base, "--host", "127.0.0.1", "--no-open")
	cmd.Stdout = io.Discard
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return Session{}, false, fmt.Errorf("crit stderr: %w", err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		if errors.Is(err, exec.ErrNotFound) {
			return Session{}, false, ErrNotInstalled
		}
		return Session{}, false, fmt.Errorf("start crit: %w", err)
	}
	sess, verdict, err := readSession(ctx, stderr)
	if err != nil {
		cancel()
		_ = cmd.Wait()
		return Session{}, false, err
	}
	r := &review{key: key, dir: dir, sess: sess, cancel: cancel}
	m.reviews[taskID] = r
	m.wg.Go(func() { m.wait(rctx, taskID, r, cmd, verdict) })
	slog.Info("crit review open", "task", taskID, "session", sess.ID, "port", sess.Port, "dir", dir, "base", base)
	return sess, true, nil
}

var (
	started  = regexp.MustCompile(`crit daemon at http://(?:localhost|127\.0\.0\.1):(\d+) \(session ([0-9A-Za-z_-]+)`)
	approved = regexp.MustCompile(`^approved: (true|false)$`)
)

// verdict is how crit's client said the review ended: approved, not, or
// nothing at all.
type verdict int

const (
	noVerdict verdict = iota
	approvedVerdict
	changesVerdict
)

// readSession reads crit's stderr until it says where it serves the review.
// The rest is drained, and the channel has crit's verdict once stderr ends.
func readSession(ctx context.Context, stderr io.Reader) (Session, <-chan verdict, error) {
	type result struct {
		sess Session
		err  error
	}
	res := make(chan result, 1)
	ended := make(chan verdict, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		var said []string
		sent := false
		v := noVerdict
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if sent {
				if m := approved.FindStringSubmatch(line); m != nil {
					v = changesVerdict
					if m[1] == "true" {
						v = approvedVerdict
					}
				}
				continue
			}
			said = append(said, line)
			if m := started.FindStringSubmatch(line); m != nil {
				port, _ := strconv.Atoi(m[1])
				res <- result{sess: Session{ID: m[2], Port: port}}
				sent = true
			}
		}
		if !sent {
			res <- result{err: fmt.Errorf("crit stopped without serving the review: %s", strings.Join(said, "; "))}
		}
		ended <- v
	}()
	timeout := time.NewTimer(startTimeout)
	defer timeout.Stop()
	select {
	case r := <-res:
		return r.sess, ended, r.err
	case <-timeout.C:
		return Session{}, nil, fmt.Errorf("crit did not serve the review within %s", startTimeout)
	case <-ctx.Done():
		return Session{}, nil, ctx.Err()
	}
}

// wait reports the review once crit's client returns having said how Ben
// finished it. A client stopped any other way, by crit stop or a signal,
// reports nothing.
func (m *Manager) wait(
	ctx context.Context,
	taskID string,
	r *review,
	cmd *exec.Cmd,
	ended <-chan verdict,
) {
	v := <-ended
	err := cmd.Wait()
	m.mu.Lock()
	if m.reviews[taskID] == r {
		delete(m.reviews, taskID)
	}
	m.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if err != nil || v == noVerdict {
		slog.Warn("crit stopped without Ben finishing the review", "task", taskID, "session", r.sess.ID, "err", err)
		return
	}
	cctx, cancel := context.WithTimeout(m.ctx, commandTimeout)
	defer cancel()
	comments, err := m.comments(cctx, r.dir)
	if err != nil {
		slog.Error("read the comments of a finished crit review", "task", taskID, "session", r.sess.ID, "err", err)
		return
	}
	if v != approvedVerdict && len(comments) == 0 {
		slog.Warn("crit ended the review unapproved with no comments; nothing to send", "task", taskID, "session", r.sess.ID)
		return
	}
	slog.Info("crit review finished", "task", taskID, "session", r.sess.ID, "approved", v == approvedVerdict, "comments", len(comments))
	if err := m.finished(m.ctx, taskID, r.key, comments); err != nil {
		slog.Error("send a finished crit review", "task", taskID, "session", r.sess.ID, "err", err)
		return
	}
	for _, c := range comments {
		if _, err := m.output(cctx, r.dir, "comment", "--reply-to", c.ID, "--resolve", resolvedReply); err != nil {
			slog.Warn("resolve a sent crit comment", "task", taskID, "comment", c.ID, "err", err)
		}
	}
	// An approved review is the last; crit's server for it can go.
	if len(comments) == 0 {
		m.stopServer(cctx, taskID, r.dir)
	}
}

// stopServer stops the crit server for dir, which outlives its client.
func (m *Manager) stopServer(ctx context.Context, taskID, dir string) {
	if _, err := m.output(ctx, dir, "stop"); err != nil {
		slog.Debug("stop crit's server", "task", taskID, "dir", dir, "err", err)
	}
}

const resolvedReply = "Sent to the coder; their reply is on the task's thread in hopper."

// comments is what Ben wants changed: every comment not yet resolved, which
// is every one not yet sent. None means he approved.
func (m *Manager) comments(ctx context.Context, dir string) ([]Comment, error) {
	out, err := m.output(ctx, dir, "comments", "--json")
	if err != nil {
		return nil, err
	}
	var open []Comment
	if err := json.Unmarshal(out, &open); err != nil {
		return nil, fmt.Errorf("decode crit comments: %w", err)
	}
	return open, nil
}

func (m *Manager) output(
	ctx context.Context,
	dir string,
	args ...string,
) ([]byte, error) {
	cmd := m.command(ctx, dir, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("crit %s: %s: %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), err)
	}
	if len(out) > maxCommentsJSON {
		return nil, fmt.Errorf("crit %s printed %d bytes", strings.Join(args, " "), len(out))
	}
	return out, nil
}

// Port is the port of the task's open review, or 0.
func (m *Manager) Port(taskID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.reviews[taskID]; ok {
		return r.sess.Port
	}
	return 0
}

// Stop ends the task's review, if it has one, without reporting it.
func (m *Manager) Stop(taskID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stop(taskID)
}

func (m *Manager) stop(taskID string) {
	r, ok := m.reviews[taskID]
	if !ok {
		return
	}
	delete(m.reviews, taskID)
	r.cancel()
}

// Run holds the reviews until ctx is done, then stops them and their crit
// servers, which the daemon's unit would leave running.
func (m *Manager) Run(ctx context.Context) error {
	<-ctx.Done()
	m.mu.Lock()
	m.cancel()
	var dirs []string
	for _, r := range m.reviews {
		dirs = append(dirs, r.dir)
	}
	clear(m.reviews)
	m.mu.Unlock()
	m.wg.Wait()
	sctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	for _, dir := range dirs {
		m.stopServer(sctx, "", dir)
	}
	return nil
}
