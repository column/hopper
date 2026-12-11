package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/column/hopper/internal/config"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/tailscale"
	"github.com/column/hopper/internal/testkit/tmuxtest"
	"github.com/column/hopper/internal/tmux"
	"github.com/column/hopper/internal/workflow"
)

func TestMain(m *testing.M) {
	cleanupTmux, err := tmuxtest.Isolate()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	cleanupTmux()
	os.Exit(code)
}

const owner = "ben@example.com"

type harness struct {
	t     *testing.T
	store *store.Store
	flow  *workflow.Service
	cfg   config.Config
	tmux  *tmux.Tmux
	srv   *Server
	url   string
	token string
	docs  string

	mu         sync.Mutex
	sends      []string
	stopped    []string
	whoisAddrs []string
	identity   tailscale.Identity
	whoisErr   error
	now        time.Time
}

func newHarness(t *testing.T, cfg Config) *harness {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "hopper.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	h := &harness{
		t:        t,
		store:    st,
		identity: tailscale.Identity{LoginName: owner},
		now:      time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
	}
	h.docs = filepath.Join(t.TempDir(), "docs")
	h.cfg = harnessConfig(t)
	h.flow = workflow.New(workflow.Deps{Store: st, Config: h.cfg, Send: h.send, DocsDir: h.docs, StopSessions: func(_ context.Context, taskID string) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.stopped = append(h.stopped, taskID)
		return nil
	}})
	h.tmux = tmux.New(fmt.Sprintf("hopper-test-%d-%d", os.Getpid(), time.Now().UnixNano()))
	t.Cleanup(func() { _ = h.tmux.KillServer(context.Background()) })
	h.srv, err = New(st, h.flow, h.tmux, cfg)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	h.srv.auth.whois = h.whois
	h.srv.auth.now = h.clock
	pairing, err := st.CreatePairing(ctx)
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	h.token = pairing.Token

	ts := httptest.NewServer(h.srv.Handler())
	t.Cleanup(ts.Close)
	h.url = ts.URL
	return h
}

func (h *harness) send(_ context.Context, sessionID, msg string) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sends = append(h.sends, sessionID+": "+msg)
	return 1, nil
}

func (h *harness) whois(_ context.Context, addr string) (tailscale.Identity, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.whoisAddrs = append(h.whoisAddrs, addr)
	return h.identity, h.whoisErr
}

func (h *harness) whoisCalls() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.whoisAddrs)
}

func (h *harness) sent() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.sends)
}

func (h *harness) clock() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.now
}

func (h *harness) advance(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.now = h.now.Add(d)
}

func (h *harness) do(
	method, path, token, body string,
) *http.Response {
	h.t.Helper()
	req, err := http.NewRequest(method, h.url+path, strings.NewReader(body))
	if err != nil {
		h.t.Fatalf("new request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	h.t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func (h *harness) getJSON(path string, out any) {
	h.t.Helper()
	resp := h.do(http.MethodGet, path, h.token, "")
	decodeResponse(h.t, resp, http.StatusOK, out)
}

func decodeResponse(
	t *testing.T,
	resp *http.Response,
	wantStatus int,
	out any,
) {
	t.Helper()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s: status %d (%s), want %d", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, body, wantStatus)
	}
	if out == nil {
		return
	}
	if err := json.Unmarshal(body, out); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
}

func (h *harness) task(title string) (*store.Task, *store.Session) {
	h.t.Helper()
	ctx := context.Background()
	task, err := h.store.CreateTask(ctx, store.Task{Title: title, Stage: store.StageCoding})
	if err != nil {
		h.t.Fatalf("create task: %v", err)
	}
	sess, err := h.store.CreateSession(ctx, store.Session{TaskID: task.ID, Harness: "fake"})
	if err != nil {
		h.t.Fatalf("create session: %v", err)
	}
	return task, sess
}

func (h *harness) ask(sessionID, text string, options ...string) *store.Request {
	h.t.Helper()
	req, err := h.flow.Ask(context.Background(), sessionID, request.Question{Text: text, Options: options})
	if err != nil {
		h.t.Fatalf("ask: %v", err)
	}
	return req
}

type frame struct {
	id      string
	data    string
	comment string
}

type stream struct {
	t      *testing.T
	frames chan frame
	cancel context.CancelFunc
}

// openStream reads server-sent event frames in the background; close it to
// hang up.
func (h *harness) openStream(query string, header http.Header) *stream {
	h.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.url+"/v1/events"+query, nil)
	if err != nil {
		h.t.Fatalf("new request: %v", err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		h.t.Fatalf("open stream: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		cancel()
		h.t.Fatalf("open stream: status %d", resp.StatusCode)
	}
	s := &stream{t: h.t, frames: make(chan frame, 100), cancel: cancel}
	go func() {
		defer resp.Body.Close()
		defer close(s.frames)
		r := bufio.NewReader(resp.Body)
		var f frame
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSuffix(line, "\n")
			switch {
			case line == "":
				if f != (frame{}) {
					s.frames <- f
				}
				f = frame{}
			case strings.HasPrefix(line, ":"):
				f.comment = strings.TrimSpace(line[1:])
			case strings.HasPrefix(line, "id: "):
				f.id = line[len("id: "):]
			case strings.HasPrefix(line, "data: "):
				f.data = line[len("data: "):]
			}
		}
	}()
	h.t.Cleanup(s.close)
	return s
}

func (s *stream) close() {
	s.cancel()
}

// nextEvent skips frames that carry no event, such as the retry hint and heartbeats.
func (s *stream) nextEvent(within time.Duration) store.Event {
	s.t.Helper()
	deadline := time.After(within)
	for {
		select {
		case f, ok := <-s.frames:
			if !ok {
				s.t.Fatal("stream closed while waiting for an event")
			}
			if f.data == "" {
				continue
			}
			var e store.Event
			if err := json.Unmarshal([]byte(f.data), &e); err != nil {
				s.t.Fatalf("decode event %q: %v", f.data, err)
			}
			if f.id != strconv.FormatInt(e.Seq, 10) {
				s.t.Fatalf("frame id %q for event seq %d", f.id, e.Seq)
			}
			return e
		case <-deadline:
			s.t.Fatalf("no event within %s", within)
		}
	}
}

func (s *stream) expectQuiet(within time.Duration) {
	s.t.Helper()
	deadline := time.After(within)
	for {
		select {
		case f, ok := <-s.frames:
			if ok && f.data != "" {
				s.t.Fatalf("unexpected event %s", f.data)
			}
			if !ok {
				return
			}
		case <-deadline:
			return
		}
	}
}

// harnessConfig is a daemon config with one repo, hopper, for the chats and
// tasks a test starts.
func harnessConfig(t *testing.T) config.Config {
	t.Helper()
	cfg, err := config.Parse([]byte(fmt.Sprintf("default_repo: hopper\nrepos:\n  hopper: {path: %q}\n", t.TempDir())))
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	return cfg
}
