package httpapi

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/column/hopper/internal/store"
)

// boxServer is a dev server on this machine that binds only loopback and
// answers every request with its path.
func boxServer(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "box says %s", r.URL.Path)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().(*net.TCPAddr).Port
}

func (h *harness) dialBoxPort(t *testing.T, taskID string, port int) net.Conn {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	conn, resp, err := websocket.Dial(ctx, fmt.Sprintf("%s/v1/tasks/%s/ports/%d", h.url, taskID, port), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + h.token}},
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial box port %d: status %d: %v", port, status, err)
	}
	nc := websocket.NetConn(ctx, conn, websocket.MessageBinary)
	t.Cleanup(func() { _ = nc.Close() })
	return nc
}

func getThrough(t *testing.T, conn net.Conn, path string) string {
	t.Helper()
	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: localhost\r\n\r\n", path); err != nil {
		t.Fatalf("write request: %v", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(termWait)); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return string(body)
}

func TestABoxPortCarriesALinkedLoopbackServer(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	task, sess := h.task("dev server")
	port := boxServer(t)
	path := fmt.Sprintf("/v1/tasks/%s/ports/%d", task.ID, port)

	resp := h.do(http.MethodGet, path, h.token, "")
	if body, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "has no link") {
		t.Fatalf("an unlinked port: %d %s", resp.StatusCode, body)
	}
	if _, err := h.flow.SetLink(context.Background(), sess.ID, fmt.Sprintf("http://127.0.0.1:%d/app", port), "Dev server"); err != nil {
		t.Fatal(err)
	}
	if resp := h.do(http.MethodGet, path, "", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("without the token: %d", resp.StatusCode)
	}

	conn := h.dialBoxPort(t, task.ID, port)
	if got := getThrough(t, conn, "/app"); got != "box says /app" {
		t.Errorf("through the tunnel: %q", got)
	}
	if got := getThrough(t, conn, "/again"); got != "box says /again" {
		t.Errorf("a second request on the same connection: %q", got)
	}
}

func TestABoxPortWithNothingListeningSaysSo(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	task, sess := h.task("dev server")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	if _, err := h.flow.SetLink(context.Background(), sess.ID, fmt.Sprintf("http://localhost:%d/", port), ""); err != nil {
		t.Fatal(err)
	}
	resp := h.do(http.MethodGet, fmt.Sprintf("/v1/tasks/%s/ports/%d", task.ID, port), h.token, "")
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), fmt.Sprintf("nothing answers on box:%d", port)) {
		t.Errorf("nothing listening: %d %s", resp.StatusCode, body)
	}
}

func TestABoxPortClosesWhenTheLinkGoesOrTheTaskCloses(t *testing.T) {
	for _, tt := range []struct {
		name string
		end  func(h *harness, task *store.Task, sess *store.Session, link string) error
	}{
		{"link removed", func(h *harness, _ *store.Task, sess *store.Session, link string) error {
			return h.flow.RemoveLink(context.Background(), sess.ID, link)
		}},
		{"task closed", func(h *harness, task *store.Task, _ *store.Session, _ string) error {
			_, err := h.store.UpdateTask(context.Background(), task.ID, func(t *store.Task) error {
				t.Stage = store.StageClosed
				return nil
			})
			return err
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, Config{Dev: true})
			h.srv.termKeepAlive = 20 * time.Millisecond
			task, sess := h.task("dev server")
			port := boxServer(t)
			link := fmt.Sprintf("http://localhost:%d/", port)
			if _, err := h.flow.SetLink(context.Background(), sess.ID, link, ""); err != nil {
				t.Fatal(err)
			}
			conn := h.dialBoxPort(t, task.ID, port)
			if got := getThrough(t, conn, "/"); got != "box says /" {
				t.Fatalf("before: %q", got)
			}
			if err := tt.end(h, task, sess, link); err != nil {
				t.Fatal(err)
			}
			if err := conn.SetReadDeadline(time.Now().Add(termWait)); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.Read(make([]byte, 1)); err == nil || strings.Contains(err.Error(), "timeout") {
				t.Errorf("the connection stayed open: %v", err)
			}
		})
	}
}
