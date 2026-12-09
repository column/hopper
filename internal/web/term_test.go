package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/column/hopper/internal/client"
)

func (h *harness) openTerm(t *testing.T, path string) *websocket.Conn {
	t.Helper()
	conn, resp, err := websocket.Dial(context.Background(), h.url+path, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {h.origin()}, "Cookie": {h.cookie.String()}},
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("open %s: status %d: %v", path, status, err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func readClose(t *testing.T, conn *websocket.Conn) websocket.CloseError {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		_, _, err := conn.Read(ctx)
		if err == nil {
			continue
		}
		var closed websocket.CloseError
		if !errors.As(err, &closed) {
			t.Fatalf("read ended with %v, want a close frame", err)
		}
		return closed
	}
}

func TestTermRelaysFramesBothWaysAndForwardsOnlyTheTerminalQuery(t *testing.T) {
	h := newHarness(t)
	h.daemon = func(ctx context.Context, conn *websocket.Conn) {
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if err := conn.Write(ctx, typ, append([]byte("echo:"), data...)); err != nil {
				return
			}
		}
	}
	page := h.openTerm(t, "/api/term/s-1?shell=1&cols=90&rows=30&other=x")
	ctx := context.Background()
	for _, msg := range []struct {
		typ  websocket.MessageType
		data string
	}{
		{websocket.MessageBinary, "\x1b[A\x03"},
		{websocket.MessageText, `{"type":"resize","cols":91,"rows":31}`},
	} {
		if err := page.Write(ctx, msg.typ, []byte(msg.data)); err != nil {
			t.Fatalf("write: %v", err)
		}
		typ, data, err := page.Read(ctx)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if typ != msg.typ || string(data) != "echo:"+msg.data {
			t.Errorf("got %v %q, want %v %q", typ, data, msg.typ, "echo:"+msg.data)
		}
	}
	h.mu.Lock()
	dialed := slices.Clone(h.dialed)
	h.mu.Unlock()
	if want := []string{"/v1/term/s-1?cols=90&rows=30&shell=1"}; !slices.Equal(dialed, want) {
		t.Errorf("dialed %v, want %v", dialed, want)
	}
}

func TestTermPassesTheDaemonsCloseToThePage(t *testing.T) {
	h := newHarness(t)
	h.daemon = func(_ context.Context, conn *websocket.Conn) {
		if err := conn.Close(websocket.StatusNormalClosure, "the tmux client exited"); err != nil {
			t.Errorf("close the fake daemon: %v", err)
		}
	}
	closed := readClose(t, h.openTerm(t, "/api/term/s-1"))
	if closed.Code != websocket.StatusNormalClosure || closed.Reason != "the tmux client exited" {
		t.Errorf("page saw %d %q", closed.Code, closed.Reason)
	}
}

func TestTermClosingThePageDetachesFromTheDaemon(t *testing.T) {
	h := newHarness(t)
	daemonEnd := make(chan error, 1)
	h.daemon = func(ctx context.Context, conn *websocket.Conn) {
		_, _, err := conn.Read(ctx)
		daemonEnd <- err
	}
	page := h.openTerm(t, "/api/term/s-1")
	if err := page.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case err := <-daemonEnd:
		if websocket.CloseStatus(err) != websocket.StatusNormalClosure {
			t.Errorf("daemon side ended with %v, want a normal close", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the daemon side stayed open after the page closed")
	}
}

func TestTermReportsARefusalSoThePageDoesNotRetry(t *testing.T) {
	h := newHarness(t)
	h.dialErr = &client.RefusedError{Status: http.StatusNotFound, Err: errors.New("open terminal: session s-9 not found")}
	closed := readClose(t, h.openTerm(t, "/api/term/s-9"))
	if closed.Code != closeRefusedBase+http.StatusNotFound || !strings.Contains(closed.Reason, "s-9 not found") {
		t.Errorf("page saw %d %q", closed.Code, closed.Reason)
	}

	h.dialErr = fmt.Errorf("reach the daemon at http://127.0.0.1:7467: connection refused")
	closed = readClose(t, h.openTerm(t, "/api/term/s-9"))
	if closed.Code != websocket.StatusBadGateway {
		t.Errorf("unreachable daemon: page saw %d %q, want %d", closed.Code, closed.Reason, websocket.StatusBadGateway)
	}
}

func TestTermNoticesADaemonThatStopsAnswering(t *testing.T) {
	h := newHarness(t)
	h.srv.termKeepAlive = 20 * time.Millisecond
	h.daemon = func(ctx context.Context, _ *websocket.Conn) {
		<-ctx.Done()
	}
	closed := readClose(t, h.openTerm(t, "/api/term/s-1"))
	if closed.Code != websocket.StatusBadGateway || !strings.Contains(closed.Reason, "stopped answering") {
		t.Errorf("page saw %d %q", closed.Code, closed.Reason)
	}
}
