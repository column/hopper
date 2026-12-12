package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"

	"github.com/column/hopper/internal/approve"
	"github.com/column/hopper/internal/client"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/tailnet"
)

type relayCall struct {
	method, path, body string
}

type harness struct {
	t      *testing.T
	srv    *Server
	hub    *Hub
	url    string
	cookie *http.Cookie

	mu       sync.Mutex
	calls    []relayCall
	reply    client.Reply
	relayErr error
	hold     func(ctx context.Context) error
	runs     *fakeRuns
	dialed   []string
	daemon   func(ctx context.Context, conn *websocket.Conn)
	dialErr  error
	bastion  *fakeBastion
	boxes    *fakeBoxes
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, hub: NewHub(), reply: client.Reply{Status: http.StatusOK, Body: []byte(`{"seq":3,"rows":[]}`)}, runs: &fakeRuns{}, bastion: &fakeBastion{}, boxes: &fakeBoxes{}}
	ts := httptest.NewUnstartedServer(nil)
	assets := fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html><title>hopper</title>")},
		"assets/app.js": {Data: []byte("console.log('hopper')")},
	}
	for name := range appFiles {
		assets[name] = &fstest.MapFile{Data: []byte("app file " + name)}
	}
	key, err := NewKey()
	if err != nil {
		t.Fatalf("new key: %v", err)
	}
	srv, err := New(ts.Listener.Addr().String(), key, h.relay, h.runs, h.dial, h.bastion, h.boxes, h.hub, assets)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	srv.heartbeat = 10 * time.Millisecond
	ts.Config.Handler = srv.Handler()
	ts.Start()
	t.Cleanup(ts.Close)
	h.srv, h.url = srv, ts.URL
	h.cookie = &http.Cookie{Name: cookieName, Value: srv.guard.secret}
	return h
}

func (h *harness) relay(
	ctx context.Context,
	method, path string,
	body []byte,
) (client.Reply, error) {
	h.mu.Lock()
	h.calls = append(h.calls, relayCall{method, path, string(body)})
	reply, relayErr, hold := h.reply, h.relayErr, h.hold
	h.mu.Unlock()
	if hold != nil {
		if err := hold(ctx); err != nil {
			return client.Reply{}, err
		}
	}
	return reply, relayErr
}

// dial connects to a fake daemon terminal that runs h.daemon.
func (h *harness) dial(ctx context.Context, path string) (*websocket.Conn, error) {
	h.mu.Lock()
	h.dialed = append(h.dialed, path)
	handler, dialErr := h.daemon, h.dialErr
	h.mu.Unlock()
	if dialErr != nil {
		return nil, dialErr
	}
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		handler(r.Context(), conn)
	}))
	h.t.Cleanup(daemon.Close)
	conn, _, err := websocket.Dial(ctx, daemon.URL, nil)
	return conn, err
}

func (h *harness) relayed() []relayCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]relayCall(nil), h.calls...)
}

type call struct {
	method, path, body string
	cookie             *http.Cookie
	header             map[string]string
}

func (h *harness) do(c call) (*http.Response, string) {
	h.t.Helper()
	req, err := http.NewRequest(c.method, h.url+c.path, strings.NewReader(c.body))
	if err != nil {
		h.t.Fatalf("new request: %v", err)
	}
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	for k, v := range c.header {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noRedirect.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", c.method, c.path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatalf("read body: %v", err)
	}
	return resp, string(body)
}

func (h *harness) origin() string { return h.url }

func TestGuardRefusesCallsWithoutTheSecretOrFromAnotherOrigin(t *testing.T) {
	h := newHarness(t)
	answer := `{"option":1}`
	wrongCookie := &http.Cookie{Name: cookieName, Value: "not-the-secret"}
	tests := []struct {
		name string
		call call
		want int
	}{
		{"read without the cookie", call{method: "GET", path: "/api/view"}, http.StatusUnauthorized},
		{"read with another run's cookie", call{method: "GET", path: "/api/view", cookie: wrongCookie}, http.StatusUnauthorized},
		{"event stream without the cookie", call{method: "GET", path: "/api/events"}, http.StatusUnauthorized},
		{"terminal without the cookie", call{method: "GET", path: "/api/term/s-1", header: map[string]string{"Origin": h.origin()}}, http.StatusUnauthorized},
		{"terminal from a foreign origin", call{method: "GET", path: "/api/term/s-1", cookie: h.cookie, header: map[string]string{"Origin": "https://evil.example"}}, http.StatusForbidden},
		{"terminal with no origin", call{method: "GET", path: "/api/term/s-1", cookie: h.cookie}, http.StatusForbidden},
		{"answer without the cookie", call{method: "POST", path: "/api/requests/r1/answer", body: answer, header: map[string]string{"Origin": h.origin()}}, http.StatusUnauthorized},
		{"answer from a foreign origin", call{method: "POST", path: "/api/requests/r1/answer", body: answer, cookie: h.cookie, header: map[string]string{"Origin": "https://evil.example"}}, http.StatusForbidden},
		{"answer from localhost on another port", call{method: "POST", path: "/api/requests/r1/answer", body: answer, cookie: h.cookie, header: map[string]string{"Origin": "http://127.0.0.1:1"}}, http.StatusForbidden},
		{"answer with no origin", call{method: "POST", path: "/api/requests/r1/answer", body: answer, cookie: h.cookie}, http.StatusForbidden},
		{"rebound host name", call{method: "GET", path: "/api/view", cookie: h.cookie, header: map[string]string{"Host": "evil.example"}}, http.StatusMisdirectedRequest},
		{"launch with a wrong key", call{method: "GET", path: "/?key=guess"}, http.StatusForbidden},
		{"approve without the cookie", call{method: "POST", path: "/api/runs/r1/approve", body: `{"digest":"d"}`, header: map[string]string{"Origin": h.origin()}}, http.StatusUnauthorized},
		{"approve from a foreign origin", call{method: "POST", path: "/api/runs/r1/approve", body: `{"digest":"d"}`, cookie: h.cookie, header: map[string]string{"Origin": "https://evil.example"}}, http.StatusForbidden},
		{"deny with no origin", call{method: "POST", path: "/api/runs/r1/deny", body: `{"reason":"no"}`, cookie: h.cookie}, http.StatusForbidden},
		{"list runs without the cookie", call{method: "GET", path: "/api/runs"}, http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, body := h.do(tt.call)
			if resp.StatusCode != tt.want {
				t.Errorf("status %d (%s), want %d", resp.StatusCode, body, tt.want)
			}
		})
	}
	if calls := h.relayed(); len(calls) != 0 {
		t.Errorf("refused calls reached the daemon: %+v", calls)
	}
	if len(h.runs.calls) != 0 {
		t.Errorf("refused calls reached the runs: %v", h.runs.calls)
	}
}

func TestLaunchTradesTheKeyForAStrictHttpOnlyCookie(t *testing.T) {
	h := newHarness(t)
	launch, err := url.Parse(h.srv.LaunchURL())
	if err != nil {
		t.Fatalf("parse launch url: %v", err)
	}
	resp, _ := h.do(call{method: "GET", path: "/?" + launch.RawQuery})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("launch: status %d to %q, want 303 to /", resp.StatusCode, resp.Header.Get("Location"))
	}
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("got %d cookies, want 1", len(cookies))
	}
	c := cookies[0]
	if c.Name != cookieName || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" {
		t.Errorf("cookie = %+v, want HttpOnly, SameSite=Strict, Path=/", c)
	}
	if c.MaxAge != int(cookieMaxAge.Seconds()) {
		t.Errorf("cookie Max-Age = %d, want %v so the installed app outlives a Chrome restart", c.MaxAge, cookieMaxAge)
	}

	resp, body := h.do(call{method: "GET", path: "/api/view", cookie: c})
	if resp.StatusCode != http.StatusOK || body != `{"seq":3,"rows":[]}` {
		t.Errorf("view with the launch cookie: %d %s", resp.StatusCode, body)
	}
}

func TestPageAndAssetsAreServedWithoutTheCookie(t *testing.T) {
	h := newHarness(t)
	for path, want := range map[string]string{
		"/":                   "<title>hopper</title>",
		"/tasks/t-1":          "<title>hopper</title>",
		"/tasks/t-1/docs/d-1": "<title>hopper</title>",
		"/plans/t-1":          "<title>hopper</title>",
		"/plans/t-1/docs/d-1": "<title>hopper</title>",
		"/assets/app.js":      "console.log",
	} {
		resp, body := h.do(call{method: "GET", path: path})
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("GET %s: %d %q", path, resp.StatusCode, body)
		}
		if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") {
			t.Errorf("GET %s: Content-Security-Policy %q", path, csp)
		}
	}
}

// An asset's name carries a hash of its content, so the browser keeps it; the
// page that names the assets is read fresh every time.
func TestAssetsAreCachedAndThePageIsNot(t *testing.T) {
	h := newHarness(t)
	for path, want := range map[string]string{
		"/assets/app.js": "public, max-age=31536000, immutable",
		"/":              "no-store",
		"/tasks/t-1":     "no-store",
	} {
		resp, _ := h.do(call{method: "GET", path: path})
		if got := resp.Header.Get("Cache-Control"); got != want {
			t.Errorf("GET %s: Cache-Control %q, want %q", path, got, want)
		}
	}
}

// Chrome fetches the manifest and its icons without the page's cookie, so
// what installs the hopper app is public; the API behind it is not.
func TestAppFilesAreServedWithoutTheCookieAndTheAPIIsNot(t *testing.T) {
	h := newHarness(t)
	for path, want := range map[string]string{
		"/manifest.webmanifest":  "application/manifest+json",
		"/sw.js":                 "text/javascript; charset=utf-8",
		"/icon-192.png":          "image/png",
		"/icon-512.png":          "image/png",
		"/icon-maskable-512.png": "image/png",
		"/favicon-32.png":        "image/png",
	} {
		resp, body := h.do(call{method: "GET", path: path})
		if resp.StatusCode != http.StatusOK || body != "app file "+strings.TrimPrefix(path, "/") {
			t.Errorf("GET %s without the cookie: %d %q", path, resp.StatusCode, body)
		}
		if got := resp.Header.Get("Content-Type"); got != want {
			t.Errorf("GET %s: Content-Type %q, want %q", path, got, want)
		}
		if got := resp.Header.Get("Cache-Control"); got != "no-cache" {
			t.Errorf("GET %s: Cache-Control %q, want no-cache", path, got)
		}
		if len(resp.Cookies()) != 0 {
			t.Errorf("GET %s set a cookie", path)
		}
	}
	resp, _ := h.do(call{method: "GET", path: "/"})
	for _, want := range []string{"manifest-src 'self'", "worker-src 'self'"} {
		if !strings.Contains(resp.Header.Get("Content-Security-Policy"), want) {
			t.Errorf("Content-Security-Policy %q lacks %q", resp.Header.Get("Content-Security-Policy"), want)
		}
	}
	for _, path := range []string{"/api/view", "/api/events", "/api/runs", "/icon-1024.png", "/index.html.bak"} {
		resp, body := h.do(call{method: "GET", path: path})
		if resp.StatusCode == http.StatusOK {
			t.Errorf("GET %s without the cookie: %d %q", path, resp.StatusCode, body)
		}
	}
	if calls := h.relayed(); len(calls) != 0 {
		t.Errorf("calls without the cookie reached the daemon: %+v", calls)
	}
}

// The installed app opens "/" without the launch key, so each load with the
// cookie renews it, and a load without it gets none.
func TestThePageRenewsTheCookieItWasOpenedWith(t *testing.T) {
	h := newHarness(t)
	resp, _ := h.do(call{method: "GET", path: "/", cookie: h.cookie})
	cookies := resp.Cookies()
	if len(cookies) != 1 || cookies[0].Value != h.cookie.Value || cookies[0].MaxAge != int(cookieMaxAge.Seconds()) || !cookies[0].HttpOnly {
		t.Errorf("page with the cookie set %+v; want the same cookie renewed", cookies)
	}
	for _, c := range []*http.Cookie{nil, {Name: cookieName, Value: "not-the-secret"}} {
		resp, body := h.do(call{method: "GET", path: "/", cookie: c})
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, "<title>hopper</title>") {
			t.Errorf("page with cookie %v: %d %q", c, resp.StatusCode, body)
		}
		if len(resp.Cookies()) != 0 {
			t.Errorf("page with cookie %v set %+v", c, resp.Cookies())
		}
	}
}

func TestRelayPassesTheDaemonReplyThrough(t *testing.T) {
	h := newHarness(t)
	h.reply = client.Reply{Status: http.StatusBadRequest, Body: []byte(`{"code":"invalid_params","message":"option 9 does not exist"}`)}
	resp, body := h.do(call{
		method: "POST", path: "/api/requests/r%2F1/answer", body: `{"option":9}`, cookie: h.cookie,
		header: map[string]string{"Origin": h.origin()},
	})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "option 9 does not exist") {
		t.Errorf("answer: %d %s", resp.StatusCode, body)
	}
	h.do(call{method: "GET", path: "/api/tasks/t1", cookie: h.cookie})
	h.do(call{method: "GET", path: "/api/tasks/t1/unpushed", cookie: h.cookie})
	want := []relayCall{
		{"POST", "/v1/requests/r%2F1/answer", `{"option":9}`},
		{"GET", "/v1/tasks/t1", ""},
		{"GET", "/v1/tasks/t1/unpushed", ""},
	}
	got := h.relayed()
	if len(got) != len(want) {
		t.Fatalf("relayed %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("call %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestParentsAreRelayed(t *testing.T) {
	h := newHarness(t)
	h.reply = client.Reply{Status: http.StatusOK, Body: []byte(`[]`)}
	write := map[string]string{"Origin": h.origin()}
	h.do(call{method: "GET", path: "/api/parents", cookie: h.cookie})
	h.do(call{method: "POST", path: "/api/parents", body: `{"ref":"ENG-1"}`, cookie: h.cookie, header: write})
	h.do(call{method: "POST", path: "/api/parents/create", body: `{"title":"x","project":"Infra"}`, cookie: h.cookie, header: write})
	h.do(call{method: "DELETE", path: "/api/parents/p%2F1", cookie: h.cookie, header: write})
	h.do(call{method: "POST", path: "/api/parents/p-1/repo", body: `{"repo":"hopper"}`, cookie: h.cookie, header: write})
	resp, _ := h.do(call{method: "DELETE", path: "/api/parents/p-1", cookie: h.cookie})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("an untrack without the page's Origin: %d", resp.StatusCode)
	}
	want := []relayCall{
		{"GET", "/v1/parents", ""},
		{"POST", "/v1/parents", `{"ref":"ENG-1"}`},
		{"POST", "/v1/parents/create", `{"title":"x","project":"Infra"}`},
		{"DELETE", "/v1/parents/p%2F1", ""},
		{"POST", "/v1/parents/p-1/repo", `{"repo":"hopper"}`},
	}
	if got := h.relayed(); !slices.Equal(got, want) {
		t.Errorf("relayed %+v, want %+v", got, want)
	}
}

func TestAnUploadIsRelayedAsItsBytes(t *testing.T) {
	h := newHarness(t)
	h.reply = client.Reply{Status: http.StatusOK, Body: []byte(`{"path":"/x.png"}`)}
	big := strings.Repeat("\x00", 200<<10)
	h.do(call{method: "POST", path: "/api/sessions/s%2F1/uploads", body: big, cookie: h.cookie, header: map[string]string{"Origin": h.origin()}})
	resp, _ := h.do(call{method: "POST", path: "/api/sessions/s-1/uploads", body: "x", cookie: h.cookie})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("an upload without the page's Origin: %d", resp.StatusCode)
	}
	want := []relayCall{{"POST", "/v1/sessions/s%2F1/uploads", big}}
	if got := h.relayed(); !slices.Equal(got, want) {
		t.Errorf("relayed %d calls, want the one upload of %d bytes", len(got), len(big))
	}
}

func TestTaskWritesAreRelayed(t *testing.T) {
	h := newHarness(t)
	h.reply = client.Reply{Status: http.StatusOK, Body: []byte(`{}`)}
	write := map[string]string{"Origin": h.origin()}
	h.do(call{method: "POST", path: "/api/tasks", body: `{"kind":"chat"}`, cookie: h.cookie, header: write})
	h.do(call{method: "POST", path: "/api/tasks/t%2F1/actions/say", body: `{"text":"hi"}`, cookie: h.cookie, header: write})
	h.do(call{method: "POST", path: "/api/tasks/t-1/actions/promote", body: `{"title":"x","parent":"ENG-1"}`, cookie: h.cookie, header: write})
	h.do(call{method: "POST", path: "/api/tasks/t-1/settings", body: `{"setting":"before_pr","on":false}`, cookie: h.cookie, header: write})
	resp, _ := h.do(call{method: "POST", path: "/api/tasks", body: `{"kind":"chat"}`, cookie: h.cookie})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("a new chat without the page's Origin: %d", resp.StatusCode)
	}
	want := []relayCall{
		{"POST", "/v1/tasks", `{"kind":"chat"}`},
		{"POST", "/v1/tasks/t%2F1/actions/say", `{"text":"hi"}`},
		{"POST", "/v1/tasks/t-1/actions/promote", `{"title":"x","parent":"ENG-1"}`},
		{"POST", "/v1/tasks/t-1/settings", `{"setting":"before_pr","on":false}`},
	}
	if got := h.relayed(); !slices.Equal(got, want) {
		t.Errorf("relayed %+v, want %+v", got, want)
	}
}

func TestTaskActionsAreRelayed(t *testing.T) {
	h := newHarness(t)
	h.reply = client.Reply{Status: http.StatusOK, Body: []byte(`{}`)}
	write := map[string]string{"Origin": h.origin()}
	h.do(call{method: "POST", path: "/api/tasks/t-1/actions/skip-review", cookie: h.cookie, header: write})
	h.do(call{method: "POST", path: "/api/tasks/t-1/actions/agent", body: `{"role":"main","harness":"codex"}`, cookie: h.cookie, header: write})
	h.do(call{method: "POST", path: "/api/tasks/t%2F1/actions/restart", cookie: h.cookie, header: write})
	resp, _ := h.do(call{method: "POST", path: "/api/tasks/t-1/actions/restart", cookie: h.cookie})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("a restart without the page's Origin: %d", resp.StatusCode)
	}
	want := []relayCall{
		{"POST", "/v1/tasks/t-1/actions/skip-review", ""},
		{"POST", "/v1/tasks/t-1/actions/agent", `{"role":"main","harness":"codex"}`},
		{"POST", "/v1/tasks/t%2F1/actions/restart", ""},
	}
	if got := h.relayed(); !slices.Equal(got, want) {
		t.Errorf("relayed %+v, want %+v", got, want)
	}
}

func TestRelayReportsAnUnreachableDaemon(t *testing.T) {
	h := newHarness(t)
	h.relayErr = errors.New("reach the daemon at http://127.0.0.1:7467: connection refused")
	resp, body := h.do(call{method: "GET", path: "/api/view", cookie: h.cookie})
	var apiErr struct{ Code, Message string }
	if err := json.Unmarshal([]byte(body), &apiErr); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	if resp.StatusCode != http.StatusBadGateway || apiErr.Code != string(codeUnavailable) || !strings.Contains(apiErr.Message, "connection refused") {
		t.Errorf("view: %d %s", resp.StatusCode, body)
	}
}

// captureLogs sends slog's output to the returned buffer for the rest of the test.
func captureLogs(t *testing.T) *syncBuffer {
	t.Helper()
	buf := &syncBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestARelayedReadGivesUpOnAnUnreachableDaemon(t *testing.T) {
	logs := captureLogs(t)
	h := newHarness(t)
	h.srv.readTimeout = 50 * time.Millisecond
	h.hold = func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}
	start := time.Now()
	resp, body := h.do(call{method: "GET", path: "/api/tasks/t1", cookie: h.cookie})
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("the read took %s; it should give up after the read timeout", elapsed)
	}
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, string(codeUnavailable)) {
		t.Errorf("read: %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(logs.String(), "relay to daemon failed") || !strings.Contains(logs.String(), "path=/v1/tasks/t1") {
		t.Errorf("logs = %q, want the failed relay", logs.String())
	}
}

func TestALateRelayIsLogged(t *testing.T) {
	logs := captureLogs(t)
	h := newHarness(t)
	h.srv.lateRelay = 10 * time.Millisecond
	h.hold = func(context.Context) error {
		time.Sleep(30 * time.Millisecond)
		return nil
	}
	if resp, body := h.do(call{method: "GET", path: "/api/view", cookie: h.cookie}); resp.StatusCode != http.StatusOK {
		t.Fatalf("view: %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(logs.String(), "daemon answered a relayed call late") || !strings.Contains(logs.String(), "path=/v1/view") {
		t.Errorf("logs = %q, want the late relay", logs.String())
	}

	h.hold = nil
	h.srv.lateRelay = time.Hour
	before := logs.String()
	h.do(call{method: "GET", path: "/api/view", cookie: h.cookie})
	if logs.String() != before {
		t.Errorf("a prompt relay was logged: %q", strings.TrimPrefix(logs.String(), before))
	}
}

func TestPageEventsSendTheLinkAndTailnetThenEachChange(t *testing.T) {
	h := newHarness(t)
	h.hub.SetLink(client.Link{Connected: true})
	h.hub.SetTailnet(approve.TailnetView{Current: tailnet.PCI, Home: tailnet.Main, Mode: tailnet.ModeAsk})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.url+"/api/events", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.AddCookie(h.cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("open events: %v", err)
	}
	defer resp.Body.Close()
	frames := make(chan string, 10)
	go func() {
		r := bufio.NewReader(resp.Body)
		var frame strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if line == "\n" {
				if !strings.HasPrefix(frame.String(), ":") {
					frames <- frame.String()
				}
				frame.Reset()
				continue
			}
			frame.WriteString(line)
		}
	}()
	next := func() string {
		t.Helper()
		select {
		case f := <-frames:
			return f
		case <-time.After(time.Second):
			t.Fatal("no page event within a second")
			return ""
		}
	}

	if f := next(); f != "event: link\ndata: {\"connected\":true}\n" {
		t.Errorf("first frame = %q", f)
	}
	if f := next(); f != "event: tailnet\ndata: {\"current\":\"_column_pci\",\"home\":\"column.com\",\"mode\":\"ask\"}\n" {
		t.Errorf("second frame = %q", f)
	}
	if err := h.hub.Apply(ctx, store.Event{Seq: 7, TaskID: "t1", Type: store.EventRequestRaised}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if f := next(); f != "event: change\ndata: {\"seq\":7,\"task_id\":\"t1\",\"type\":\"request.raised\"}\n" {
		t.Errorf("change frame = %q", f)
	}
}

func TestHubDropsASubscriberThatFallsBehind(t *testing.T) {
	hub := NewHub()
	ch, _, unsubscribe := hub.Subscribe()
	defer unsubscribe()
	for i := range subscriberBuffer + 1 {
		if err := hub.Apply(context.Background(), store.Event{Seq: int64(i + 1)}); err != nil {
			t.Fatalf("apply: %v", err)
		}
	}
	n := 0
	for range ch {
		n++
	}
	if n != subscriberBuffer {
		t.Errorf("read %d events before the channel closed, want %d", n, subscriberBuffer)
	}
}

func TestAKeptKeyLetsTheOpenPageBackIn(t *testing.T) {
	g, err := newGuard("127.0.0.1:57888", "short")
	if err == nil {
		t.Errorf("a short key was taken: %+v", g)
	}
	first := newHarness(t)
	restarted, err := newGuard("127.0.0.1:57888", first.srv.guard.secret)
	if err != nil {
		t.Fatalf("guard with the kept key: %v", err)
	}
	r, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:57888/api/view", nil)
	r.AddCookie(first.cookie)
	if !restarted.hasSession(r) {
		t.Error("the cookie from before the restart was refused")
	}
	other, err := NewKey()
	if err != nil {
		t.Fatalf("new key: %v", err)
	}
	if other == first.srv.guard.secret {
		t.Error("two keys are the same")
	}
}

// TestDocRawRelaysTextAndErrors: a doc's file comes back as plain text with
// nosniff, so the page never runs it; a daemon error stays JSON.
func TestDocRawRelaysTextAndErrors(t *testing.T) {
	h := newHarness(t)
	h.reply = client.Reply{Status: http.StatusOK, Body: []byte("diff --git a/x b/x\n+<script>alert(1)</script>\n")}
	resp, body := h.do(call{method: "GET", path: "/api/docs/d-1/raw", cookie: h.cookie})
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(body, "diff --git") {
		t.Fatalf("raw: %d %q", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type %q", ct)
	}
	if ns := resp.Header.Get("X-Content-Type-Options"); ns != "nosniff" {
		t.Errorf("X-Content-Type-Options %q", ns)
	}

	h.reply = client.Reply{Status: http.StatusNotFound, Body: []byte(`{"code":"not_found","message":"doc d-2: not found"}`)}
	resp, _ = h.do(call{method: "GET", path: "/api/docs/d-2/raw", cookie: h.cookie})
	if resp.StatusCode != http.StatusNotFound || resp.Header.Get("Content-Type") != "application/json" {
		t.Errorf("missing doc: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	h.do(call{method: "POST", path: "/api/tasks/t1/actions/diff", cookie: h.cookie, header: map[string]string{"Origin": h.origin()}})
	h.do(call{method: "POST", path: "/api/tasks/t1/actions/close", body: `{"keep_worktree":true}`, cookie: h.cookie, header: map[string]string{"Origin": h.origin()}})
	h.do(call{method: "POST", path: "/api/tasks/t1/actions/close", body: `{}`, cookie: h.cookie, header: map[string]string{"Origin": "https://evil.example"}})
	h.do(call{method: "POST", path: "/api/chats/c1/close", cookie: h.cookie, header: map[string]string{"Origin": h.origin()}})
	h.do(call{method: "POST", path: "/api/chats/c1/close", cookie: h.cookie, header: map[string]string{"Origin": "https://evil.example"}})
	want := []relayCall{
		{"GET", "/v1/docs/d-1/raw", ""},
		{"GET", "/v1/docs/d-2/raw", ""},
		{"POST", "/v1/tasks/t1/actions/diff", ""},
		{"POST", "/v1/tasks/t1/actions/close", `{"keep_worktree":true}`},
		{"POST", "/v1/chats/c1/close", ""},
	}
	if got := h.relayed(); !slices.Equal(got, want) {
		t.Errorf("relayed %+v, want %+v", got, want)
	}
}
