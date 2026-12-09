package client

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/column/hopper/internal/httpapi"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

// daemon is a real store behind the daemon's real HTTP API in dev mode.
type daemon struct {
	t     *testing.T
	store *store.Store
	http  *httptest.Server
	cfg   Config
}

func newDaemon(t *testing.T) *daemon {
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
	flow := workflow.New(workflow.Deps{Store: st, Send: func(context.Context, string, string) (int, error) { return 1, nil }})
	srv, err := httpapi.New(st, flow, nil, httpapi.Config{Dev: true})
	if err != nil {
		t.Fatalf("new http api: %v", err)
	}
	pairing, err := st.CreatePairing(ctx)
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return &daemon{t: t, store: st, http: ts, cfg: Config{URL: ts.URL, Token: pairing.Token}}
}

func (d *daemon) newTasks(n int) {
	d.t.Helper()
	for range n {
		if _, err := d.store.CreateTask(context.Background(), store.Task{Title: "t", Stage: store.StageCoding}); err != nil {
			d.t.Fatalf("create task: %v", err)
		}
	}
}

func (d *daemon) lastSeq() int64 {
	d.t.Helper()
	seq, err := d.store.LastEventSeq(context.Background())
	if err != nil {
		d.t.Fatalf("last seq: %v", err)
	}
	return seq
}

// laptop runs a Follower and records what it applies and reports.
type laptop struct {
	t       *testing.T
	cursors *Cursors
	failSeq int64

	mu      sync.Mutex
	applied []int64
	links   []Link
}

func newLaptop(t *testing.T, cursors *Cursors) *laptop {
	return &laptop{t: t, cursors: cursors}
}

func (l *laptop) apply(_ context.Context, e store.Event) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.applied = append(l.applied, e.Seq)
	if e.Seq == l.failSeq {
		l.failSeq = 0
		return errors.New("apply failed once")
	}
	return nil
}

func (l *laptop) link(s Link) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.links = append(l.links, s)
}

func (l *laptop) snapshot() ([]int64, []Link) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.applied), slices.Clone(l.links)
}

// follow runs the follower until the returned stop is called.
func (l *laptop) follow(d *daemon) (stop func()) {
	l.t.Helper()
	f := NewFollower(NewDaemon(d.cfg), l.cursors, l.apply, l.link)
	f.sleep = func(ctx context.Context, _ time.Duration) error { return sleepCtx(ctx, time.Millisecond) }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil {
				l.t.Errorf("follower: %v", err)
			}
		case <-time.After(2 * time.Second):
			l.t.Error("follower did not stop")
		}
	}
	l.t.Cleanup(stop)
	return stop
}

func seqs(from, to int64) []int64 {
	var out []int64
	for s := from; s <= to; s++ {
		out = append(out, s)
	}
	return out
}

func newCursors(t *testing.T) *Cursors {
	t.Helper()
	c := openCursors(t, filepath.Join(t.TempDir(), "client.db"))
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Errorf("close cursors: %v", err)
		}
	})
	return c
}

// The cursor is keyed by daemon URL, which changes with every httptest
// server; tests read it through this daemon's key.
func (l *laptop) cursorFor(d *daemon) int64 {
	l.t.Helper()
	seq, err := l.cursors.Get(context.Background(), d.cfg.URL)
	if err != nil {
		l.t.Fatalf("get cursor: %v", err)
	}
	return seq
}

func (l *laptop) waitFor(d *daemon, seq int64) {
	l.t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if l.cursorFor(d) == seq {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	applied, _ := l.snapshot()
	l.t.Fatalf("cursor never reached %d; applied %v", seq, applied)
}

func TestARestartedClientAppliesOnlyTheEventsItMissed(t *testing.T) {
	d := newDaemon(t)
	d.newTasks(3)
	cursors := newCursors(t)

	first := newLaptop(t, cursors)
	stop := first.follow(d)
	first.waitFor(d, d.lastSeq())
	stop()
	applied, links := first.snapshot()
	if !slices.Equal(applied, seqs(1, d.lastSeq())) {
		t.Errorf("first run applied %v, want 1..%d", applied, d.lastSeq())
	}
	if len(links) == 0 || !links[0].Connected {
		t.Errorf("links = %+v, want connected first", links)
	}

	before := d.lastSeq()
	d.newTasks(2)
	second := newLaptop(t, cursors)
	second.follow(d)
	second.waitFor(d, d.lastSeq())
	if applied, _ := second.snapshot(); !slices.Equal(applied, seqs(before+1, d.lastSeq())) {
		t.Errorf("after restart applied %v, want %d..%d", applied, before+1, d.lastSeq())
	}
}

func TestTheFollowerReconnectsAndRetriesAnEventItFailedToApply(t *testing.T) {
	d := newDaemon(t)
	d.newTasks(3)
	l := newLaptop(t, newCursors(t))
	l.failSeq = 2
	l.follow(d)
	l.waitFor(d, d.lastSeq())

	d.http.CloseClientConnections()
	d.newTasks(1)
	l.waitFor(d, d.lastSeq())

	applied, links := l.snapshot()
	want := append([]int64{1, 2}, seqs(2, d.lastSeq())...)
	if !slices.Equal(applied, want) {
		t.Errorf("applied %v, want %v: the failed event again, nothing skipped", applied, want)
	}
	var drops int
	for _, s := range links {
		if !s.Connected && s.Error != "" {
			drops++
		}
	}
	if drops == 0 {
		t.Errorf("links %+v: no drop reported", links)
	}
}

func TestTheFollowerReadsEverythingAgainFromAReplacedDaemon(t *testing.T) {
	d := newDaemon(t)
	d.newTasks(2)
	l := newLaptop(t, newCursors(t))
	if err := l.cursors.Set(context.Background(), d.cfg.URL, 100); err != nil {
		t.Fatalf("set cursor: %v", err)
	}
	l.follow(d)
	l.waitFor(d, d.lastSeq())
	if applied, _ := l.snapshot(); !slices.Equal(applied, seqs(1, d.lastSeq())) {
		t.Errorf("applied %v, want 1..%d", applied, d.lastSeq())
	}
}

func TestTheFollowerReportsARefusedToken(t *testing.T) {
	d := newDaemon(t)
	d.cfg.Token = "stale"
	l := newLaptop(t, newCursors(t))
	stop := l.follow(d)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, links := l.snapshot(); len(links) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	stop()
	_, links := l.snapshot()
	if len(links) == 0 || links[0].Connected || !strings.Contains(links[0].Error, "not the current pairing token") {
		t.Errorf("links = %+v, want a refused-token error", links)
	}
}
