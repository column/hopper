package workflow

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/validate"
)

// laterRig is a started task, ENG-2, under the tracked parent ENG-1.
func laterRig(t *testing.T) (*startRig, *fakelinear.Server, *store.Session) {
	t.Helper()
	r := newStartRig(t, "default_repo: hopper\n")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	if _, err := r.flow.TrackParent(r.ctx, "ENG-1", ""); err != nil {
		t.Fatal(err)
	}
	task, err := r.flow.CreateQuickTask(r.ctx, QuickTask{Title: "Ship the cache", Parent: "ENG-1", Repo: "hopper"})
	if err != nil {
		t.Fatal(err)
	}
	r.poll()
	return r, fake, r.liveSession(task.ID)
}

func TestFileLaterFilesABacklogTicketDueTheDayItWakes(t *testing.T) {
	t.Parallel()
	r, fake, sess := laterRig(t)
	at := r.now.Add(7 * 24 * time.Hour)
	for name, f := range map[string]LaterFiling{
		"no title":      {Context: "c", At: at},
		"two lines":     {Title: "a\nb", Context: "c", At: at},
		"no context":    {Title: "Check the hit rate", At: at},
		"no time":       {Title: "Check the hit rate", Context: "c"},
		"past":          {Title: "Check the hit rate", Context: "c", At: r.now.Add(-time.Minute)},
		"too far":       {Title: "Check the hit rate", Context: "c", At: r.now.Add(400 * 24 * time.Hour)},
		"untracked":     {Title: "Check the hit rate", Context: "c", At: at, Parent: "ENG-9"},
		"unknown agent": {Title: "Check the hit rate", Context: "c", At: at, SessionID: "sess_nope"},
	} {
		if f.SessionID == "" {
			f.SessionID = sess.ID
		}
		if _, err := r.flow.FileLater(r.ctx, f); err == nil {
			t.Errorf("%s: filed", name)
		}
	}
	if created := fake.Created(); len(created) != 1 {
		t.Fatalf("refused filings created %v", created)
	}

	l, err := r.flow.FileLater(r.ctx, LaterFiling{
		SessionID: sess.ID, Title: "Check the cache hit rate", Context: "Look at cache.hits in Datadog; it should be above 90%.", At: at,
	})
	if err != nil {
		t.Fatal(err)
	}
	if l.Ticket != "ENG-3" || l.State != store.LaterWaiting || !l.WakeAt.Equal(at) || l.TaskID != sess.TaskID {
		t.Errorf("later = %+v", l)
	}
	issue, _ := fake.Issue("ENG-3")
	if issue.State != "Backlog" || issue.Parent != "ENG-1" || issue.DueDate != at.In(time.Local).Format(time.DateOnly) {
		t.Errorf("issue = %+v", issue)
	}
	if !strings.HasPrefix(issue.Description, "Look at cache.hits") || !strings.Contains(issue.Description, "Filed by hopper from ENG-2 (Ship the cache)") {
		t.Errorf("description = %q", issue.Description)
	}
	laters, err := r.flow.ListLaters(r.ctx)
	if err != nil || len(laters) != 1 || laters[0].ID != l.ID {
		t.Errorf("laters = %+v, %v", laters, err)
	}
}

// ingest reads ENG-1's tickets once, as the ingest loop does.
func (r *startRig) ingest() {
	r.t.Helper()
	parents, err := r.store.ListParents(r.ctx, store.ParentFilter{})
	if err != nil || len(parents) != 1 {
		r.t.Fatalf("parents = %+v, %v", parents, err)
	}
	lp, issues, err := r.flow.linear.IssueChildren(r.ctx, parents[0].Ticket, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.flow.ApplyIssues(r.ctx, Seen{Parent: parents[0], Linear: lp, Issues: issues}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *startRig) toTodoTimers(ticket string, state store.TimerState) []store.Timer {
	r.t.Helper()
	timers, err := r.store.ListTimers(r.ctx, store.TimerFilter{Kind: store.TimerToTodo, State: state, Ticket: ticket})
	if err != nil {
		r.t.Fatal(err)
	}
	return timers
}

func TestALatersTimerMovesItsTicketToTodoAtItsTime(t *testing.T) {
	t.Parallel()
	r, fake, sess := laterRig(t)
	file := func(title string, in time.Duration) *store.Later {
		t.Helper()
		l, err := r.flow.FileLater(r.ctx, LaterFiling{SessionID: sess.ID, Title: title, Context: "c", At: r.now.Add(in)})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	soon := file("Soon", time.Hour)
	later := file("Later", 48*time.Hour)
	done := file("Done meanwhile", time.Hour)
	early := file("Moved early", 48*time.Hour)
	fake.SetState(done.Ticket, "Done")
	timer := r.toTodoTimers(soon.Ticket, store.TimerPending)
	if len(timer) != 1 || timer[0].OwnerID != sess.TaskID || !timer[0].DueAt.Equal(soon.WakeAt) || string(timer[0].Payload) != `{"ticket":"`+soon.Ticket+`"}` {
		t.Fatalf("%s's timers = %+v", soon.Ticket, timer)
	}

	r.pollTimers()
	if issue, _ := fake.Issue(soon.Ticket); issue.State != "Backlog" {
		t.Errorf("before its time %s is %s", soon.Ticket, issue.State)
	}

	r.now = r.now.Add(time.Hour)
	r.pollTimers()
	if issue, _ := fake.Issue(soon.Ticket); issue.State != "Todo" {
		t.Errorf("at its time %s is %s", soon.Ticket, issue.State)
	}
	if issue, _ := fake.Issue(done.Ticket); issue.State != "Done" {
		t.Errorf("a done ticket was moved to %s", issue.State)
	}
	for _, c := range []struct {
		l    *store.Later
		note string
	}{{soon, "moved to Todo"}, {done, "left alone: started, done or cancelled in Linear"}} {
		got, err := r.store.GetLater(r.ctx, c.l.ID)
		if err != nil || got.State != store.LaterWoken || got.Note != c.note || !got.WakeAt.Equal(c.l.WakeAt) {
			t.Errorf("%s = %+v, %v", c.l.Ticket, got, err)
		}
		if fired := r.toTodoTimers(c.l.Ticket, store.TimerFired); len(fired) != 1 {
			t.Errorf("%s's fired timers = %+v", c.l.Ticket, fired)
		}
	}
	r.ingest()
	if id, err := r.flow.ticketTask(r.ctx, soon.Ticket); err != nil || id == "" {
		t.Errorf("ingest made no task of %s once it was in Todo", soon.Ticket)
	}

	// Ben moved one to Todo early, and ingest made it a task: its later
	// ends and its timer is cancelled.
	fake.SetState(early.Ticket, "Todo")
	r.ingest()
	if got, _ := r.store.GetLater(r.ctx, early.ID); got.State != store.LaterWoken || !strings.HasPrefix(got.Note, "already task task_") {
		t.Errorf("a later taken early = %+v", got)
	}
	if pending := r.toTodoTimers(early.Ticket, store.TimerPending); len(pending) != 0 {
		t.Errorf("a later taken early still has %+v", pending)
	}
	if cancelled := r.toTodoTimers(early.Ticket, store.TimerCancelled); len(cancelled) != 1 {
		t.Errorf("a later taken early has cancelled timers %+v", cancelled)
	}

	// A task made by hand, not by ingest, ends it at once too.
	if _, err := r.flow.CreateTask(r.ctx, NewTask{Title: "Later", Ticket: later.Ticket, Repo: "hopper"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.store.GetLater(r.ctx, later.ID); got.State != store.LaterWoken || !strings.HasPrefix(got.Note, "already task ") {
		t.Errorf("a later taken by hand = %+v", got)
	}
	if waiting, err := r.flow.ListLaters(r.ctx); err != nil || len(waiting) != 0 {
		t.Errorf("still waiting before its time = %+v, %v", waiting, err)
	}
	if pending := r.toTodoTimers(later.Ticket, store.TimerPending); len(pending) != 0 {
		t.Errorf("a later taken by hand still has %+v", pending)
	}
	r.now = r.now.Add(48 * time.Hour)
	r.pollTimers()
	if issue, _ := fake.Issue(later.Ticket); issue.State != "Backlog" {
		t.Errorf("a taken later's ticket was moved to %s", issue.State)
	}
}

func TestBenWakesOrDropsALater(t *testing.T) {
	t.Parallel()
	r, fake, sess := laterRig(t)
	file := func(title string) *store.Later {
		t.Helper()
		l, err := r.flow.FileLater(r.ctx, LaterFiling{SessionID: sess.ID, Title: title, Context: "c", At: r.now.Add(24 * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	woken, dropped := file("Wake me"), file("Drop me")
	if _, err := r.flow.WakeLater(r.ctx, woken.ID); err != nil {
		t.Fatal(err)
	}
	if issue, _ := fake.Issue(woken.Ticket); issue.State != "Todo" {
		t.Errorf("woken ticket is %s", issue.State)
	}
	if _, err := r.flow.WakeLater(r.ctx, woken.ID); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("waking twice: %v", err)
	}
	if fired := r.toTodoTimers(woken.Ticket, store.TimerFired); len(fired) != 1 {
		t.Errorf("Wake now left timers %+v", fired)
	}
	if got, _ := r.store.GetLater(r.ctx, woken.ID); got.State != store.LaterWoken || got.Note != "moved to Todo" {
		t.Errorf("woken later = %+v", got)
	}
	if _, err := r.flow.DropLater(r.ctx, dropped.ID); err != nil {
		t.Fatal(err)
	}
	if issue, _ := fake.Issue(dropped.Ticket); issue.State != "Backlog" {
		t.Errorf("dropped ticket is %s", issue.State)
	}
	if cancelled := r.toTodoTimers(dropped.Ticket, store.TimerCancelled); len(cancelled) != 1 {
		t.Errorf("Drop left timers %+v", r.toTodoTimers(dropped.Ticket, ""))
	}
	r.now = r.now.Add(48 * time.Hour)
	r.pollTimers()
	if issue, _ := fake.Issue(dropped.Ticket); issue.State != "Backlog" {
		t.Errorf("a dropped later's ticket moved to %s at its time", issue.State)
	}
	if _, err := r.flow.DropLater(r.ctx, dropped.ID); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("dropping twice: %v", err)
	}
	if _, err := r.flow.WakeLater(r.ctx, "latr_nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("waking an unknown later: %v", err)
	}
	if waiting, _ := r.flow.ListLaters(r.ctx); len(waiting) != 0 {
		t.Errorf("still waiting: %+v", waiting)
	}
}

// TestAStaleTimerReadMovesNoTicket: the poll read a due timer, then a
// revision moved it later; firing what the poll read calls no Linear.
func TestAStaleTimerReadMovesNoTicket(t *testing.T) {
	t.Parallel()
	r, fake, sess := laterRig(t)
	l, err := r.flow.FileLater(r.ctx, LaterFiling{SessionID: sess.ID, Title: "Moved later", Context: "c", At: r.now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	r.now = r.now.Add(time.Hour)
	read := r.toTodoTimers(l.Ticket, store.TimerPending)[0]
	if _, err := r.store.UpdateTimer(r.ctx, read.ID, func(t *store.Timer) error {
		t.DueAt = t.DueAt.Add(24 * time.Hour)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ops := len(fake.Ops())
	if fired, err := r.flow.fireTimer(r.ctx, read, false); fired || err != nil {
		t.Errorf("fire = %t, %v; want the moved timer left alone", fired, err)
	}
	if got := fake.Ops()[ops:]; len(got) != 0 {
		t.Errorf("a stale read called Linear: %v", got)
	}
	if issue, _ := fake.Issue(l.Ticket); issue.State != "Backlog" {
		t.Errorf("%s is %s", l.Ticket, issue.State)
	}
}

// TestDropWaitsForAMoveInFlight: Drop during a timer's Linear move does not
// report success for a ticket that then moves; it waits for the move and
// finds the later woken.
func TestDropWaitsForAMoveInFlight(t *testing.T) {
	t.Parallel()
	r, fake, sess := laterRig(t)
	l, err := r.flow.FileLater(r.ctx, LaterFiling{SessionID: sess.ID, Title: "Dropped mid-move", Context: "c", At: r.now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	target, err := url.Parse(fake.URL())
	if err != nil {
		t.Fatal(err)
	}
	upstream := httputil.NewSingleHostReverseProxy(target)
	paused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		if bytes.Contains(body, []byte("MoveIssue")) {
			close(entered)
			<-release
		}
		upstream.ServeHTTP(w, req)
	}))
	t.Cleanup(paused.Close)
	var once sync.Once
	unpause := func() { once.Do(func() { close(release) }) }
	// Runs before paused.Close, which waits for the paused call.
	t.Cleanup(unpause)
	r.flow.linear.URL = paused.URL

	r.now = r.now.Add(time.Hour)
	fireErr := make(chan error, 1)
	go func() { fireErr <- r.flow.PollTimers(r.ctx) }()
	<-entered
	dropErr := make(chan error, 1)
	go func() {
		_, err := r.flow.DropLater(r.ctx, l.ID)
		dropErr <- err
	}()
	var dropped error
	select {
	case dropped = <-dropErr:
		t.Errorf("drop returned %v while the move was in flight", dropped)
	case <-time.After(100 * time.Millisecond):
		unpause()
		dropped = <-dropErr
	}
	unpause()
	if err := <-fireErr; err != nil {
		t.Fatal(err)
	}
	if !errors.Is(dropped, validate.ErrInvalid) {
		t.Errorf("drop after the move = %v; want it refused as woken", dropped)
	}
	if got, _ := r.store.GetLater(r.ctx, l.ID); got.State != store.LaterWoken {
		t.Errorf("later = %+v", got)
	}
	if issue, _ := fake.Issue(l.Ticket); issue.State != "Todo" {
		t.Errorf("%s is %s", l.Ticket, issue.State)
	}
}
