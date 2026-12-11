package workflow

import (
	"errors"
	"strings"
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

func TestPollLatersMovesTicketsToTodoAtTheirTime(t *testing.T) {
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
	fake.SetState(done.Ticket, "Done")

	if err := r.flow.PollLaters(r.ctx); err != nil {
		t.Fatal(err)
	}
	if issue, _ := fake.Issue(soon.Ticket); issue.State != "Backlog" {
		t.Errorf("before its time %s is %s", soon.Ticket, issue.State)
	}

	r.now = r.now.Add(time.Hour)
	if err := r.flow.PollLaters(r.ctx); err != nil {
		t.Fatal(err)
	}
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
		if err != nil || got.State != store.LaterWoken || got.Note != c.note {
			t.Errorf("%s = %+v, %v", c.l.Ticket, got, err)
		}
	}
	waiting, err := r.flow.ListLaters(r.ctx)
	if err != nil || len(waiting) != 1 || waiting[0].ID != later.ID {
		t.Errorf("still waiting = %+v, %v", waiting, err)
	}

	// Ben moved it to Todo early, and ingest made it a task.
	if _, err := r.flow.CreateTask(r.ctx, NewTask{Title: "Later", Ticket: later.Ticket, Repo: "hopper"}); err != nil {
		t.Fatal(err)
	}
	if err := r.flow.PollLaters(r.ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.store.GetLater(r.ctx, later.ID); got.State != store.LaterWoken || !strings.HasPrefix(got.Note, "already task ") {
		t.Errorf("a taken later = %+v", got)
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
	if _, err := r.flow.DropLater(r.ctx, dropped.ID); err != nil {
		t.Fatal(err)
	}
	if issue, _ := fake.Issue(dropped.Ticket); issue.State != "Backlog" {
		t.Errorf("dropped ticket is %s", issue.State)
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
