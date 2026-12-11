package httpapi

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/tmux"
)

const termWait = 5 * time.Second

type termClient struct {
	t    *testing.T
	conn *websocket.Conn
	done chan error

	mu  sync.Mutex
	out bytes.Buffer
}

func (h *harness) termTask(t *testing.T) (*store.Task, *store.Session) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	ctx := context.Background()
	task, err := h.store.CreateTask(ctx, store.Task{Title: "term", Stage: store.StageCoding, Worktree: t.TempDir()})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	sess, err := h.store.CreateSession(ctx, store.Session{TaskID: task.ID, Harness: "fake", TmuxName: "agent-" + task.ID})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := h.tmux.NewSession(ctx, tmux.Session{Name: sess.TmuxName, Dir: task.Worktree, Command: []string{"sh"}}); err != nil {
		t.Fatalf("start tmux session: %v", err)
	}
	// A task's shell is tmux's default-shell, $SHELL unless set: a user's zsh
	// and its rc files can take longer than termWait to start on a busy machine.
	if _, err := h.tmux.Run(ctx, nil, "set-option", "-g", "default-shell", "/bin/sh"); err != nil {
		t.Fatalf("set the default shell: %v", err)
	}
	return task, sess
}

func (h *harness) dialTerm(t *testing.T, path string) *termClient {
	t.Helper()
	conn, resp, err := websocket.Dial(context.Background(), h.url+path, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + h.token}},
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial %s: status %d: %v", path, status, err)
	}
	c := &termClient{t: t, conn: conn, done: make(chan error, 1)}
	go func() {
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				c.done <- err
				return
			}
			c.mu.Lock()
			c.out.Write(data)
			c.mu.Unlock()
		}
	}()
	t.Cleanup(func() { _ = c.conn.CloseNow() })
	return c
}

func (c *termClient) send(keys string) {
	c.t.Helper()
	if err := c.conn.Write(context.Background(), websocket.MessageBinary, []byte(keys)); err != nil {
		c.t.Fatalf("send %q: %v", keys, err)
	}
}

func (c *termClient) waitForOutput(want string) {
	c.t.Helper()
	deadline := time.Now().Add(termWait)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		got := c.out.String()
		c.mu.Unlock()
		if strings.Contains(got, want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	c.t.Fatalf("the terminal never showed %q", want)
}

func (c *termClient) waitForClose() error {
	c.t.Helper()
	select {
	case err := <-c.done:
		return err
	case <-time.After(termWait):
		c.t.Fatal("the terminal stayed open")
		return nil
	}
}

func (h *harness) waitForTmux(
	t *testing.T,
	want string,
	args ...string,
) {
	t.Helper()
	deadline := time.Now().Add(termWait)
	var out []byte
	var err error
	for time.Now().Before(deadline) {
		out, err = h.tmux.Run(context.Background(), nil, args...)
		if err == nil && strings.Contains(string(out), want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("tmux %v never showed %q; last %q (%v)", args, want, out, err)
}

func TestTermTypesResizesAndDetachesWithoutEndingTheSession(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	_, sess := h.termTask(t)
	pane := "=" + sess.TmuxName + ":"

	// The window is the terminal's size: hopper's sessions hide tmux's status line.
	term := h.dialTerm(t, "/v1/term/"+sess.ID+"?cols=100&rows=30")
	h.waitForTmux(t, "100x30", "display-message", "-p", "-t", pane, "#{window_width}x#{window_height}")
	term.send("echo typed-''-here\r")
	term.waitForOutput("typed--here")

	term.send("sleep 30\r")
	h.waitForTmux(t, "sleep", "display-message", "-p", "-t", pane, "#{pane_current_command}")
	term.send("\x03")
	term.send("echo after-interrupt\r")
	h.waitForTmux(t, "after-interrupt\n", "capture-pane", "-p", "-t", pane)

	if err := term.conn.Write(context.Background(), websocket.MessageText, []byte(`{"type":"resize","cols":120,"rows":40}`)); err != nil {
		t.Fatalf("resize: %v", err)
	}
	h.waitForTmux(t, "120x40", "display-message", "-p", "-t", pane, "#{window_width}x#{window_height}")

	if err := term.conn.Close(websocket.StatusNormalClosure, "pane closed"); err != nil {
		t.Fatalf("close: %v", err)
	}
	deadline := time.Now().Add(termWait)
	for {
		clients, err := h.tmux.Run(context.Background(), nil, "list-clients", "-t", "="+sess.TmuxName)
		if err == nil && len(bytes.TrimSpace(clients)) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the tmux client is still attached after the terminal closed: %q (%v)", clients, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if ok, err := h.tmux.HasSession(context.Background(), sess.TmuxName); err != nil || !ok {
		t.Fatalf("session after the terminal closed: %v, %v; want it running", ok, err)
	}

	again := h.dialTerm(t, "/v1/term/"+sess.ID)
	again.waitForOutput("after-interrupt")
}

func TestTermShellOpensInTheTasksDirectoryAndOutlivesTheTerminal(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	task, sess := h.termTask(t)
	dir, err := exec.Command("sh", "-c", `cd "$1" && pwd -P`, "sh", task.Worktree).Output()
	if err != nil {
		t.Fatal(err)
	}

	shell := h.dialTerm(t, "/v1/term/"+sess.ID+"?shell=1")
	shell.send("export MARK=kept; pwd -P\r")
	shell.waitForOutput(strings.TrimSpace(string(dir)))
	if err := shell.conn.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Fatalf("close: %v", err)
	}

	again := h.dialTerm(t, "/v1/term/"+sess.ID+"?shell=1")
	again.send("echo mark=$MARK\r")
	again.waitForOutput("mark=kept")
	h.waitForTmux(t, "on", "show-options", "-v", "-t", "="+task.ID+"-shell:", "mouse")
}

func TestTermEndsWhenTheSessionEnds(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	_, sess := h.termTask(t)
	term := h.dialTerm(t, "/v1/term/"+sess.ID)
	term.send("exit\r")
	if status := websocket.CloseStatus(term.waitForClose()); status != websocket.StatusNormalClosure {
		t.Errorf("close status %d, want %d", status, websocket.StatusNormalClosure)
	}
}

func TestTermClosesWhenThePairingIsRevoked(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	h.srv.termKeepAlive = 20 * time.Millisecond
	_, sess := h.termTask(t)
	term := h.dialTerm(t, "/v1/term/"+sess.ID)
	if _, err := h.store.CreatePairing(context.Background()); err != nil {
		t.Fatalf("rotate pairing: %v", err)
	}
	var closed websocket.CloseError
	if err := term.waitForClose(); !errors.As(err, &closed) || closed.Code != websocket.StatusPolicyViolation {
		t.Fatalf("close %v, want status %d", err, websocket.StatusPolicyViolation)
	}
	if ok, err := h.tmux.HasSession(context.Background(), sess.TmuxName); err != nil || !ok {
		t.Errorf("session after revocation: %v, %v; want it running", ok, err)
	}
}

func TestTermRefusesBeforeUpgrading(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	_, sess := h.termTask(t)
	ended, err := h.store.CreateSession(context.Background(), store.Session{TaskID: sess.TaskID, Harness: "fake", TmuxName: "gone"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.UpdateSession(context.Background(), ended.ID, store.EventSessionEnded, func(s *store.Session) error {
		s.EndedAt = time.Now()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	noDir, err := h.store.CreateTask(context.Background(), store.Task{Title: "chat", Kind: store.TaskKindChat})
	if err != nil {
		t.Fatal(err)
	}
	noDirSess, err := h.store.CreateSession(context.Background(), store.Session{TaskID: noDir.ID, Harness: "fake", TmuxName: "x"})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, path, token string
		want              int
	}{
		{"no token", "/v1/term/" + sess.ID, "", http.StatusUnauthorized},
		{"unknown session", "/v1/term/s-nope", h.token, http.StatusNotFound},
		{"ended session", "/v1/term/" + ended.ID, h.token, http.StatusBadRequest},
		{"shell for a task with no directory", "/v1/term/" + noDirSess.ID + "?shell=1", h.token, http.StatusBadRequest},
		{"size out of range", "/v1/term/" + sess.ID + "?cols=0", h.token, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do(http.MethodGet, tt.path, tt.token, "")
			decodeResponse(t, resp, tt.want, nil)
		})
	}
}
