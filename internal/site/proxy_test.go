package site

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/tailnet"
)

type stubCall struct {
	method, uri, contentType, body string
}

// stubProxy stands in for internalappsproxy and records every call.
type stubProxy struct {
	*httptest.Server
	mu    sync.Mutex
	calls []stubCall
}

func newStubProxy(t *testing.T, reply http.HandlerFunc) *stubProxy {
	t.Helper()
	s := &stubProxy{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.calls = append(s.calls, stubCall{r.Method, r.RequestURI, r.Header.Get("Content-Type"), string(body)})
		s.mu.Unlock()
		reply(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *stubProxy) recorded() []stubCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]stubCall(nil), s.calls...)
}

func composeHTTP(t *testing.T, step run.Step) (run.Step, run.Command) {
	t.Helper()
	r := run.Request{Site: run.SiteProxy, Summary: "r", Steps: []run.Step{step}}
	cmds, err := r.Compose()
	if err != nil {
		t.Fatal(err)
	}
	return step, cmds[0]
}

var muteStep = run.Step{
	Tool:     run.ToolHTTP,
	Method:   "POST",
	Resource: "datadog",
	Path:     "/api/v1/monitor/123/mute?scope=env%3Astaging",
	Body:     `{"end": 1765400000}`,
}

func TestProxyReturnsTheStatusAndABoundedBodyToTheAgent(t *testing.T) {
	stub := newStubProxy(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, strings.Repeat("x", 3*run.TailLimit)+"\n"+`{"id": 123, "muted": true}`)
	})
	p := NewProxy(stub.URL, nil)
	step, cmd := composeHTTP(t, muteStep)
	resolved, err := p.Resolve(context.Background(), step, cmd)
	if err != nil {
		t.Fatal(err)
	}
	if want := stub.URL + "/resources/datadog/api/v1/monitor/123/mute?scope=env%3Astaging"; resolved.URL != want {
		t.Errorf("URL = %q; want %q", resolved.URL, want)
	}
	dir := t.TempDir()
	files := run.StepFiles{Stdout: filepath.Join(dir, "out"), Stderr: filepath.Join(dir, "err"), Output: filepath.Join(dir, "both")}
	exe := run.Execute(context.Background(), p.Exec, cmd, files, time.Hour, func(string) {})
	if exe.Err != nil || exe.Result.ExitCode != 0 {
		t.Fatalf("execution = %+v", exe)
	}
	if !strings.HasSuffix(exe.Tail, "{\"id\": 123, \"muted\": true}\nHTTP 201 Created") {
		t.Errorf("the agent sees %q; want the body's end, then the status", exe.Tail)
	}
	if len(exe.Tail) > run.TailLimit {
		t.Errorf("the agent sees %d bytes; want at most %d", len(exe.Tail), run.TailLimit)
	}
	calls := stub.recorded()
	want := stubCall{"POST", "/resources/datadog/api/v1/monitor/123/mute?scope=env%3Astaging", "application/json", `{"end": 1765400000}`}
	if len(calls) != 1 || calls[0] != want {
		t.Errorf("calls = %+v; want one, %+v", calls, want)
	}
	stdout, err := os.ReadFile(files.Stdout)
	if err != nil || !strings.HasSuffix(string(stdout), `"muted": true}`) {
		t.Errorf("stdout file = %.40q..., %v; want the whole body", stdout, err)
	}
}

func TestProxyFailsAStatusOtherThan2xxAndFollowsNoRedirect(t *testing.T) {
	tests := []struct {
		name   string
		status int
		want   string
	}{
		{"not found", http.StatusNotFound, "HTTP 404 Not Found\n"},
		{"forbidden", http.StatusForbidden, "HTTP 403 Forbidden\n"},
		{"a redirect", http.StatusFound, "HTTP 302 Found\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := newStubProxy(t, func(w http.ResponseWriter, r *http.Request) {
				if tt.status == http.StatusFound {
					http.Redirect(w, r, "/resources/other", tt.status)
					return
				}
				http.Error(w, "nope", tt.status)
			})
			_, cmd := composeHTTP(t, run.Step{Tool: run.ToolHTTP, Method: "DELETE", Resource: "alertserver", Path: "/snoozes/1"})
			var stdout, stderr bytes.Buffer
			got, err := NewProxy(stub.URL, nil).Exec(context.Background(), cmd, run.Output{Stdout: &stdout, Stderr: &stderr})
			if err != nil || got.ExitCode != 1 {
				t.Errorf("Exec = %+v, %v; want exit 1", got, err)
			}
			if stderr.String() != tt.want {
				t.Errorf("stderr = %q; want %q", stderr.String(), tt.want)
			}
			if calls := stub.recorded(); len(calls) != 1 || calls[0].body != "" || calls[0].contentType != "" {
				t.Errorf("calls = %+v; want one, with no body", calls)
			}
		})
	}
}

func TestProxyKeepsAtMostResponseLimit(t *testing.T) {
	stub := newStubProxy(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("y"), ResponseLimit+100))
	})
	_, cmd := composeHTTP(t, muteStep)
	var stdout, stderr bytes.Buffer
	got, err := NewProxy(stub.URL, nil).Exec(context.Background(), cmd, run.Output{Stdout: &stdout, Stderr: &stderr})
	if err != nil || got.ExitCode != 0 {
		t.Fatalf("Exec = %+v, %v", got, err)
	}
	if stdout.Len() != ResponseLimit {
		t.Errorf("kept %d bytes; want %d", stdout.Len(), ResponseLimit)
	}
	if want := "\nhopper: the response was cut at 4194304 bytes\nHTTP 200 OK\n"; stderr.String() != want {
		t.Errorf("stderr = %q; want %q", stderr.String(), want)
	}
}

func TestProxyKeepsTheStatusWhenTheResponseIsCutOff(t *testing.T) {
	stub := newStubProxy(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id": 1`)
		w.(http.Flusher).Flush()
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			conn.Close()
		}
	})
	_, cmd := composeHTTP(t, muteStep)
	var stdout, stderr bytes.Buffer
	_, err := NewProxy(stub.URL, nil).Exec(context.Background(), cmd, run.Output{Stdout: &stdout, Stderr: &stderr})
	if !errors.Is(err, run.ErrOutcomeUnknown) {
		t.Fatalf("err = %v; want the outcome unknown, so it is never run again", err)
	}
	for _, want := range []string{"was made and answered HTTP 201 Created", "reading the response failed", "check its effect before making it again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q; want it to say %q", err, want)
		}
	}
	if stdout.String() != `{"id": 1` || stderr.String() != "\nHTTP 201 Created\n" {
		t.Errorf("output = %q, %q; want what arrived, then the status", stdout.String(), stderr.String())
	}
	if n := len(stub.recorded()); n != 1 {
		t.Errorf("%d calls; want 1", n)
	}
}

func TestProxyKeepsTheStatusWhenItCannotBeWritten(t *testing.T) {
	stub := newStubProxy(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id": 1}`)
	})
	_, cmd := composeHTTP(t, muteStep)
	var stdout bytes.Buffer
	_, err := NewProxy(stub.URL, nil).Exec(context.Background(), cmd, run.Output{Stdout: &stdout, Stderr: failingWriter{}})
	if !errors.Is(err, run.ErrOutcomeUnknown) {
		t.Fatalf("err = %v; want the outcome unknown, so it is never run again", err)
	}
	for _, want := range []string{"was made and answered HTTP 201 Created", "writing its status failed", "no space left on device"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q; want it to say %q", err, want)
		}
	}
	if n := len(stub.recorded()); n != 1 {
		t.Errorf("%d calls; want 1", n)
	}
}

func TestProxyUnreachableIsUnknown(t *testing.T) {
	stub := newStubProxy(t, func(http.ResponseWriter, *http.Request) {})
	stub.Close()
	_, cmd := composeHTTP(t, muteStep)
	var out bytes.Buffer
	_, err := NewProxy(stub.URL, nil).Exec(context.Background(), cmd, run.Output{Stdout: &out, Stderr: &out})
	if err == nil || !strings.Contains(err.Error(), "is unknown") {
		t.Errorf("err = %v; want the outcome unknown, so it is never retried", err)
	}
}

func TestProxyNeedsTheMainTailnet(t *testing.T) {
	p := NewProxy(DefaultProxyURL, fixedTailnet{status: tailnet.Status{Tailnet: tailnet.PCI, State: "Running"}})
	if p.Tailnet() != tailnet.Main {
		t.Errorf("tailnet = %q; want main", p.Tailnet())
	}
	st, err := p.Ready(context.Background())
	if err != nil || st.Ready || !st.OnlyWrongTailnet() {
		t.Errorf("Ready = %+v, %v; want only the wrong tailnet", st, err)
	}
	if local := NewProxy("http://127.0.0.1:1", nil); local.Tailnet() != "" {
		t.Errorf("a local stand-in needs tailnet %q", local.Tailnet())
	}
	if _, err := p.Resolve(context.Background(), run.Step{Tool: run.ToolAWS}, run.Command{}); err == nil {
		t.Error("the proxy site resolved an aws step")
	}
}
