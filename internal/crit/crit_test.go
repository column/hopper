package crit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/column/hopper/internal/testkit/fakecrit"
)

const wait = 10 * time.Second

var fakeBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fakecrit")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if fakeBin, err = fakecrit.Build(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type finish struct {
	task     string
	key      string
	comments []Comment
}

type harness struct {
	t        *testing.T
	m        *Manager
	state    string
	finishes chan finish
	sendErr  error
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	// The daemon's environment must not put crit on the network.
	t.Setenv("CRIT_ALLOW_UNAUTHENTICATED_NETWORK", "1")
	t.Setenv("CRIT_HOST", "0.0.0.0")
	h := &harness{t: t, state: t.TempDir(), finishes: make(chan finish, 4)}
	h.m = New(func(_ context.Context, taskID, key string, comments []Comment) error {
		h.finishes <- finish{taskID, key, comments}
		return h.sendErr
	})
	h.m.command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		cmd := defaultCommand(ctx, dir, args...)
		cmd.Path, cmd.Err = fakeBin, nil
		cmd.Env = append(cmd.Env, "FAKECRIT_DIR="+h.state)
		return cmd
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- h.m.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(wait):
			t.Error("Run did not return")
		}
	})
	return h
}

func (h *harness) post(port int, path, body string) {
	h.t.Helper()
	resp, err := http.Post(fmt.Sprintf("http://127.0.0.1:%d%s", port, path), "application/json", strings.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		h.t.Fatalf("POST %s: %s", path, resp.Status)
	}
}

// finished is the next review to finish, once hopper is done with it.
func (h *harness) finished() finish {
	h.t.Helper()
	select {
	case f := <-h.finishes:
		h.m.wg.Wait()
		return f
	case <-time.After(wait):
		h.t.Fatal("the review never finished")
		return finish{}
	}
}

// stopCrit runs crit stop in dir, as Ben might, or a crit update.
func (h *harness) stopCrit(dir string) {
	h.t.Helper()
	if _, err := h.m.output(context.Background(), dir, "stop"); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) argv() string {
	h.t.Helper()
	data, err := os.ReadFile(filepath.Join(h.state, "argv.log"))
	if err != nil {
		h.t.Fatal(err)
	}
	return string(data)
}

func TestFinishingAReviewReportsItsComments(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	sess, err := h.m.Open(context.Background(), "t-1", "r-1", dir, "origin/main")
	if err != nil {
		t.Fatal(err)
	}
	if sess.Port == 0 || sess.ID != "fake1" || h.m.Port("t-1") != sess.Port {
		t.Fatalf("session = %+v, port %d", sess, h.m.Port("t-1"))
	}
	again, err := h.m.Open(context.Background(), "t-1", "r-1", dir, "origin/main")
	if err != nil || again != sess {
		t.Errorf("opening the same card again: %+v, %v; want the running review", again, err)
	}
	h.post(sess.Port, "/api/file/comments?path=f.go", `{"body":"Why?","start_line":2,"end_line":3,"quote":"x","side":"new"}`)
	h.post(sess.Port, "/api/finish", "")
	f := h.finished()
	if f.task != "t-1" || f.key != "r-1" || len(f.comments) != 1 || f.comments[0].Path != "f.go" || f.comments[0].Body != "Why?" || f.comments[0].StartLine != 2 {
		t.Errorf("finished %+v", f)
	}
	if h.m.Port("t-1") != 0 {
		t.Error("a finished review keeps its port")
	}
	argv := h.argv()
	if !strings.Contains(argv, dir+"\t--base-branch origin/main --host 127.0.0.1 --no-open") || strings.Contains(argv, "unauthenticated") {
		t.Errorf("crit was run as:\n%s", argv)
	}
}

func TestTheNextRoundSendsOnlyWhatWasNotSent(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	open := func(key string) Session {
		t.Helper()
		sess, err := h.m.Open(context.Background(), "t-1", key, dir, "origin/main")
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}
	one := open("r-1")
	h.post(one.Port, "/api/file/comments?path=a.go", `{"body":"round one","start_line":1,"end_line":1}`)
	h.post(one.Port, "/api/finish", "")
	h.finished()
	if argv := h.argv(); !strings.Contains(argv, "comment --reply-to c_1 --resolve ") {
		t.Errorf("a sent comment was not resolved in crit:\n%s", argv)
	}

	two := open("r-2")
	h.post(two.Port, "/api/file/comments?path=b.go", `{"body":"round two","start_line":4,"end_line":4}`)
	h.sendErr = errors.New("the store is down")
	h.post(two.Port, "/api/finish", "")
	if f := h.finished(); len(f.comments) != 1 || f.comments[0].Body != "round two" {
		t.Errorf("round two sent %+v", f.comments)
	}

	h.sendErr = nil
	three := open("r-3")
	h.post(three.Port, "/api/finish", "")
	if f := h.finished(); len(f.comments) != 1 || f.comments[0].Body != "round two" {
		t.Errorf("round three sends what round two failed to: %+v", f.comments)
	}

	four := open("r-4")
	h.post(four.Port, "/api/finish", "")
	if f := h.finished(); len(f.comments) != 0 {
		t.Errorf("a round with nothing new approves: %+v", f.comments)
	}
	if argv := h.argv(); strings.Count(argv, dir+"\tstop\n") != 1 {
		t.Errorf("crit was not stopped once, after the approval:\n%s", argv)
	}

	five := open("r-5")
	h.stopCrit(dir)
	select {
	case f := <-h.finishes:
		t.Errorf("crit stop approved the review: %+v", f)
	case <-time.After(300 * time.Millisecond):
	}
	if h.m.Port("t-1") != 0 || five.Port == 0 {
		t.Error("a stopped crit keeps its review open")
	}
}

func TestANewCardStartsANewRoundAndStoppingReportsNothing(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	one, err := h.m.Open(context.Background(), "t-1", "r-1", dir, "origin/main")
	if err != nil {
		t.Fatal(err)
	}
	two, err := h.m.Open(context.Background(), "t-1", "r-2", dir, "origin/main")
	if err != nil {
		t.Fatal(err)
	}
	if two.ID != "fake2" || two.Port == one.Port {
		t.Errorf("a new card's review: %+v after %+v", two, one)
	}
	h.m.Stop("t-1")
	if h.m.Port("t-1") != 0 {
		t.Error("a stopped review keeps its port")
	}
	select {
	case f := <-h.finishes:
		t.Errorf("a review that was replaced or stopped reported %+v", f)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestOpenSaysWhenCritIsMissingOrFails(t *testing.T) {
	m := New(func(context.Context, string, string, []Comment) error { return nil })
	m.command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "hopper-no-such-crit")
	}
	if _, err := m.Open(context.Background(), "t-1", "r-1", t.TempDir(), "origin/main"); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("missing crit: %v", err)
	}
	m.command = func(ctx context.Context, dir string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "sh", "-c", "echo 'not a git repository' >&2; exit 1")
	}
	if _, err := m.Open(context.Background(), "t-1", "r-1", t.TempDir(), "origin/main"); err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Errorf("a failing crit: %v", err)
	}
}

func TestReadSessionFindsTheAddressAndVerdictInCritsOwnWords(t *testing.T) {
	ends := map[string]verdict{
		"approved: true\n\nSession: 1 file and 1s reviewed\n": approvedVerdict,
		"approved: false\n": changesVerdict,
		"":                  noVerdict,
	}
	for _, line := range []string{
		"Started crit daemon at http://localhost:55733 (session 0d8c1e67a900, PID 55530)",
		"Connected to crit daemon at http://localhost:56905 (session e019b9843f89)",
	} {
		for end, want := range ends {
			sess, ended, err := readSession(context.Background(), bytes.NewBufferString("tip: approved: true\n"+line+"\n"+end))
			if err != nil || sess.Port == 0 || sess.ID == "" {
				t.Errorf("%q: %+v, %v", line, sess, err)
				continue
			}
			if got := <-ended; got != want {
				t.Errorf("%q then %q: verdict %d, want %d", line, end, got, want)
			}
		}
	}
}

func TestOpenWaitsForCritToLoadTheReview(t *testing.T) {
	var calls atomic.Int32
	failing := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/session" {
			t.Errorf("asked %s", r.URL.Path)
		}
		switch {
		case failing:
			http.Error(w, `{"message":"no git repository"}`, http.StatusInternalServerError)
		case calls.Add(1) < 3:
			http.Error(w, `{"message":"Initializing..."}`, http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(srv.Close)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	m := New(func(context.Context, string, string, []Comment) error { return nil })
	if err := m.waitReady(context.Background(), port); err != nil || calls.Load() != 3 {
		t.Errorf("waitReady: %v after %d calls, want ready on the third", err, calls.Load())
	}
	failing = true
	if err := m.waitReady(context.Background(), port); err == nil || !strings.Contains(err.Error(), "no git repository") {
		t.Errorf("a crit that failed to load: %v", err)
	}
}
