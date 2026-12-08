package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/tmux"
)

var hopperBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "hopper-bin")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	hopperBin = filepath.Join(dir, "hopper")
	if out, err := exec.Command("go", "build", "-o", hopperBin, "github.com/column/hopper/cmd/hopper").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build hopper: %s: %v\n", out, err)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// rig is a daemon in miniature: a real store, the socket API, the session
// service and a tmux runner on its own tmux server, with the fake harness in
// place of Claude Code. The fake harness reports hooks through the real
// `hopper hook` binary.
type rig struct {
	store  *store.Store
	tmux   *tmux.Tmux
	runner *TmuxRunner
	svc    *Service
	task   *store.Task
}

func newRig(t *testing.T, harnessArgs ...string) *rig {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	fakeHarness, err := filepath.Abs("testdata/fakeharness.sh")
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.MkdirTemp("", "hopper")
	if err != nil {
		t.Fatalf("make home: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })

	ctx, cancel := context.WithCancel(context.Background())
	st, err := store.Open(ctx, filepath.Join(home, "hopper.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	tm := tmux.New(fmt.Sprintf("hopper-test-%d-%d", os.Getpid(), time.Now().UnixNano()))
	runner := NewTmuxRunner(tm, home, hopperBin)
	runner.command = func(string) ([]string, error) {
		return append([]string{"sh", fakeHarness, hopperBin}, harnessArgs...), nil
	}
	runner.trust = func(string) error { return nil }
	runner.confirmTimeout = time.Second
	runner.pollInterval = 100 * time.Millisecond
	svc := NewService(st, runner)

	sock := filepath.Join(home, "hopper.sock")
	done := make(chan struct{}, 3)
	for _, run := range []func(context.Context) error{
		func(ctx context.Context) error { return api.New(st, svc).Serve(ctx, sock) },
		runner.Run,
		svc.Run,
	} {
		go func() {
			if err := run(ctx); err != nil {
				t.Errorf("daemon loop: %v", err)
			}
			done <- struct{}{}
		}()
	}
	t.Cleanup(func() {
		cancel()
		for range 3 {
			<-done
		}
		_ = tm.KillServer(context.Background())
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	waitUntil(t, "socket is up", func() bool {
		_, err := os.Stat(sock)
		return err == nil
	})

	task, err := st.CreateTask(context.Background(), store.Task{Title: "rig", Worktree: t.TempDir()})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	return &rig{store: st, tmux: tm, runner: runner, svc: svc, task: task}
}

func waitUntil(
	t *testing.T,
	what string,
	cond func() bool,
) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (r *rig) session(t *testing.T, id string) *store.Session {
	t.Helper()
	sess, err := r.store.GetSession(context.Background(), id)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	return sess
}

func (r *rig) eventTypes(t *testing.T) []store.EventType {
	t.Helper()
	events, err := r.store.EventsAfter(context.Background(), 0, 100)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	var types []store.EventType
	for _, e := range events {
		types = append(types, e.Type)
	}
	return types
}

func TestSendRetriesADroppedConfirmationThenConfirms(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, "--drop-first")

	sess, err := r.svc.StartForTask(ctx, r.task.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	attempts, err := r.svc.Send(ctx, sess.ID, "hello hopper")
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	// Paste (confirmation dropped), Enter alone (an empty line the harness ignores), paste again.
	if attempts != 3 {
		t.Errorf("attempts = %d, want 3", attempts)
	}
	pane, err := r.tmux.CapturePane(ctx, sess.TmuxName)
	if err != nil {
		t.Fatalf("capture pane: %v", err)
	}
	if n := strings.Count(pane, "got: hello hopper"); n != 2 {
		t.Errorf("harness received the message %d times, want 2:\n%s", n, pane)
	}

	waitUntil(t, "the turn ends", func() bool {
		s := r.session(t, sess.ID)
		return s.Turn == 1 && s.TurnState == store.TurnIdle
	})
	if got := r.session(t, sess.ID); got.NativeID != "fake-"+sess.ID || got.TmuxName != sess.ID {
		t.Errorf("session = %+v, want native ID fake-%s and tmux name %s", got, sess.ID, sess.ID)
	}
	types := r.eventTypes(t)
	for _, want := range []store.EventType{
		store.EventSessionCreated, store.EventSessionLaunched, store.EventSessionStarted,
		store.EventSessionTurnStarted, store.EventSessionTurnEnded,
	} {
		if !slices.Contains(types, want) {
			t.Errorf("event log %v is missing %s", types, want)
		}
	}
}

func TestSendGivesUpWhenNothingConfirms(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.runner.confirmTimeout = 200 * time.Millisecond
	sess, err := r.svc.StartForTask(ctx, r.task.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	// The harness confirms with the line it read, which never contains this text.
	_, err = r.svc.Send(ctx, sess.ID, "line one\nline two")
	if !errors.Is(err, ErrNotConfirmed) {
		t.Fatalf("send: got %v, want ErrNotConfirmed", err)
	}
}

func TestKillingTheTmuxSessionEndsTheSession(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	sess, err := r.svc.StartForTask(ctx, r.task.ID)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	waitUntil(t, "the harness reports SessionStart", func() bool { return r.session(t, sess.ID).NativeID != "" })

	if err := r.tmux.KillSession(ctx, sess.TmuxName); err != nil {
		t.Fatalf("kill: %v", err)
	}
	waitUntil(t, "the session is marked ended", func() bool { return r.session(t, sess.ID).Ended() })

	if _, err := r.svc.Send(ctx, sess.ID, "anyone there?"); !errors.Is(err, ErrEnded) {
		t.Errorf("send to ended session: got %v, want ErrEnded", err)
	}
	if n := countOf(r.eventTypes(t), store.EventSessionEnded); n != 1 {
		t.Errorf("got %d session.ended events, want 1", n)
	}
}

func TestConcurrentStartsAllLaunch(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	const n = 8
	errs := make(chan error, n)
	for range n {
		go func() {
			_, err := r.svc.StartForTask(ctx, r.task.ID)
			errs <- err
		}()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Errorf("start: %v", err)
		}
	}
	live, err := r.store.ListSessions(ctx, store.SessionFilter{})
	if err != nil || len(live) != n {
		t.Errorf("live sessions = %d, %v; want %d", len(live), err, n)
	}
}

func TestPollIgnoresASessionStillLaunching(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	ref := Ref{ID: "s-launching", TmuxName: "s-launching"}
	r.runner.track(ref, false, false, false)

	if err := r.runner.Poll(ctx); err != nil {
		t.Fatalf("poll: %v", err)
	}
	select {
	case ev := <-r.runner.Events():
		t.Fatalf("poll reported %+v for a session that has not been created yet", ev)
	default:
	}
	r.runner.mu.Lock()
	_, tracked := r.runner.live[ref.ID]
	r.runner.mu.Unlock()
	if !tracked {
		t.Error("poll forgot a session that is still launching")
	}
}

func countOf(types []store.EventType, want store.EventType) int {
	n := 0
	for _, typ := range types {
		if typ == want {
			n++
		}
	}
	return n
}
