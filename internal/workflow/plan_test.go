package workflow

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/plan"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/validate"
)

func planFile() plan.File {
	return plan.File{Name: "widgets", Parent: "ENG-1", Repo: "trellis", Tickets: []plan.Ticket{
		{ID: "api", Title: "The API", BlockedBy: []string{"schema", "ENG-50"}, Description: "Serve it.", AcceptanceCriteria: []string{"it serves"}},
		{ID: "schema", Title: "The schema", Repo: "hopper", AcceptanceCriteria: []string{"it migrates"}},
		{ID: "later", Title: "Later work", AcceptanceCriteria: []string{"it waits"}, Hold: true},
	}}
}

// newPlanRig has trellis and the default repo hopper, both labels in Linear,
// ENG-1 tracked as the plan's parent and ENG-50 a ticket outside the plan.
func newPlanRig(t *testing.T) (*startRig, *fakelinear.Server) {
	t.Helper()
	r := newChatRig(t, "  trellis: {path: /src/trellis}\ndefault_repo: hopper\n")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Plan", State: "Backlog"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-50", Title: "Elsewhere", State: "In Progress"})
	fake.AddLabel("repo:trellis")
	fake.AddLabel("repo:hopper")
	if _, err := r.flow.TrackParent(r.ctx, "ENG-1", ""); err != nil {
		t.Fatal(err)
	}
	return r, fake
}

func filedByID(filed *FiledPlan) map[string]FiledTicket {
	ids := map[string]FiledTicket{}
	for _, ft := range filed.Tickets {
		ids[ft.ID] = ft
	}
	return ids
}

func TestFilePlanFilesInBacklogBlocksVerifiesThenMovesToTodo(t *testing.T) {
	t.Parallel()
	r, fake := newPlanRig(t)
	filed, err := r.flow.FilePlan(r.ctx, PlanFiling{File: planFile()})
	if err != nil {
		t.Fatal(err)
	}
	ids := filedByID(filed)
	schema, api, later := ids["schema"], ids["api"], ids["later"]
	if filed.Tickets[0].ID != "schema" || schema.State != linear.Todo || api.State != linear.Todo || later.State != linear.Backlog {
		t.Errorf("tickets = %+v", filed.Tickets)
	}
	if !slices.Equal(api.BlockedBy, []string{schema.Identifier, "ENG-50"}) {
		t.Errorf("api blocked by %v", api.BlockedBy)
	}
	issue, _ := fake.Issue(api.Identifier)
	if issue.Parent != "ENG-1" || !slices.Equal(issue.Labels, []string{"repo:trellis"}) || !strings.Contains(issue.Description, "## Acceptance criteria\n\n- it serves") {
		t.Errorf("api in Linear = %+v", issue)
	}
	if s, _ := fake.Issue(schema.Identifier); !slices.Equal(s.Labels, []string{"repo:hopper"}) {
		t.Errorf("the default repo's ticket has labels %v, want its label all the same", s.Labels)
	}
	for _, m := range fake.Moves() {
		if m.From != linear.Backlog || m.To != linear.Todo {
			t.Errorf("move %+v", m)
		}
	}
	if got := len(fake.Blocks()); got != 2 {
		t.Errorf("blocks = %+v", fake.Blocks())
	}

	again, err := r.flow.FilePlan(r.ctx, PlanFiling{File: planFile()})
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.Created()) != 3 || len(fake.Blocks()) != 2 || !again.Tickets[0].Reused {
		t.Errorf("filing again made %v and %+v; %+v", fake.Created(), fake.Blocks(), again.Tickets)
	}
}

func TestFilePlanLeavesAnUnrelatedTicketWithTheSameTitleAlone(t *testing.T) {
	t.Parallel()
	r, fake := newPlanRig(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-60", Title: "The schema", State: "Backlog", Parent: "ENG-1", Description: "Someone else's."})
	filed, err := r.flow.FilePlan(r.ctx, PlanFiling{File: planFile()})
	if err != nil {
		t.Fatal(err)
	}
	if schema := filedByID(filed)["schema"]; schema.Identifier == "ENG-60" || schema.Reused {
		t.Errorf("schema = %+v", schema)
	}
	if other, _ := fake.Issue("ENG-60"); other.State != "Backlog" || len(other.BlockedBy) != 0 {
		t.Errorf("the unrelated ticket was touched: %+v", other)
	}
}

func TestFilePlanKeepsTwoPlansUnderOneParentApartThoughTheirIDsMatch(t *testing.T) {
	t.Parallel()
	r, fake := newPlanRig(t)
	widgets, err := r.flow.FilePlan(r.ctx, PlanFiling{File: planFile()})
	if err != nil {
		t.Fatal(err)
	}
	fake.SetState(filedByID(widgets)["schema"].Identifier, "Done")

	invoices := plan.File{Name: "invoices", Parent: "ENG-1", Repo: "hopper", Tickets: []plan.Ticket{
		{ID: "schema", Title: "Add the invoices table", AcceptanceCriteria: []string{"it migrates"}},
	}}
	filed, err := r.flow.FilePlan(r.ctx, PlanFiling{File: invoices})
	if err != nil {
		t.Fatal(err)
	}
	got := filed.Tickets[0]
	if got.Reused || got.Identifier == filedByID(widgets)["schema"].Identifier || got.State != linear.Todo || len(fake.Created()) != 4 {
		t.Errorf("invoices schema = %+v; created %v", got, fake.Created())
	}
}

func TestFilePlanIgnoresAMarkerQuotedInsideAnotherTicketsDescription(t *testing.T) {
	t.Parallel()
	r, fake := newPlanRig(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-70", Title: "How plans work", State: "Backlog", Parent: "ENG-1",
		Description: "A filed ticket ends like this:\n\nhopper plan ticket: widgets/schema\n\nwhich filing reads back."})
	filed, err := r.flow.FilePlan(r.ctx, PlanFiling{File: planFile()})
	if err != nil {
		t.Fatal(err)
	}
	if schema := filedByID(filed)["schema"]; schema.Reused || schema.Identifier == "ENG-70" {
		t.Errorf("schema = %+v", schema)
	}
	if fake.State("ENG-70") != "Backlog" {
		t.Errorf("the unrelated ticket moved to %s", fake.State("ENG-70"))
	}
}

func TestFilePlanAgainLeavesAFinishedTicketAndFilesOnlyNewOnes(t *testing.T) {
	t.Parallel()
	r, fake := newPlanRig(t)
	first, err := r.flow.FilePlan(r.ctx, PlanFiling{File: planFile()})
	if err != nil {
		t.Fatal(err)
	}
	schema := filedByID(first)["schema"]
	fake.SetState(schema.Identifier, "Done")
	moves := len(fake.Moves())

	grown := planFile()
	grown.Tickets = append(grown.Tickets, plan.Ticket{ID: "docs", Title: "The docs", BlockedBy: []string{"schema"}, AcceptanceCriteria: []string{"they read well"}})
	again, err := r.flow.FilePlan(r.ctx, PlanFiling{File: grown})
	if err != nil {
		t.Fatal(err)
	}
	ids := filedByID(again)
	if len(fake.Created()) != 4 || ids["schema"].Identifier != schema.Identifier || ids["schema"].State != "Done" {
		t.Errorf("created %v; tickets %+v", fake.Created(), again.Tickets)
	}
	if fake.State(schema.Identifier) != "Done" {
		t.Errorf("the finished ticket moved to %s", fake.State(schema.Identifier))
	}
	newMoves := fake.Moves()[moves:]
	if len(newMoves) != 1 || newMoves[0].Identifier != ids["docs"].Identifier {
		t.Errorf("moves on refiling = %+v", newMoves)
	}
}

func TestFilePlanFilingsAtOnceFileEachTicketOnce(t *testing.T) {
	t.Parallel()
	r, fake := newPlanRig(t)
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := range errs {
		wg.Go(func() { _, errs[i] = r.flow.FilePlan(r.ctx, PlanFiling{File: planFile()}) })
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if len(fake.Created()) != 3 {
		t.Errorf("created %v", fake.Created())
	}
}

func TestFilePlanReleasesNothingWhenLinearHasAnExtraBlockerOrTheWrongRepo(t *testing.T) {
	t.Parallel()
	r, fake := newPlanRig(t)
	held := planFile()
	for i := range held.Tickets {
		held.Tickets[i].Hold = true
	}
	first, err := r.flow.FilePlan(r.ctx, PlanFiling{File: held})
	if err != nil {
		t.Fatal(err)
	}
	ids := filedByID(first)
	fake.SetBlockedBy(ids["api"].Identifier, ids["schema"].Identifier, "ENG-50", ids["later"].Identifier)
	fake.SetLabels(ids["schema"].Identifier, "repo:trellis")

	_, err = r.flow.FilePlan(r.ctx, PlanFiling{File: planFile()})
	if err == nil || !strings.Contains(err.Error(), "no ticket moved to Todo") ||
		!strings.Contains(err.Error(), ids["api"].Identifier+" is blocked by") || !strings.Contains(err.Error(), "not just repo:hopper") {
		t.Errorf("err = %v", err)
	}
	if len(fake.Moves()) != 0 {
		t.Errorf("moved %+v", fake.Moves())
	}
}

func TestFilePlanDryRunNeedsNoTrackedParentButChecksLabels(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "  trellis: {path: /src/trellis}\ndefault_repo: hopper\n")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Plan", State: "Backlog"})
	fake.AddLabel("repo:hopper")

	noParent := planFile()
	noParent.Parent = ""
	if dry, err := r.flow.FilePlan(r.ctx, PlanFiling{File: noParent, DryRun: true}); err != nil || dry.Tickets[0].Repo != "hopper" {
		t.Errorf("dry run without a parent = %+v, %v", dry, err)
	}
	if _, err := r.flow.FilePlan(r.ctx, PlanFiling{File: planFile(), DryRun: true}); !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "repo:trellis") {
		t.Errorf("dry run with a missing label: %v", err)
	}
	fake.AddLabel("repo:trellis")
	if _, err := r.flow.FilePlan(r.ctx, PlanFiling{File: planFile(), DryRun: true}); err != nil {
		t.Errorf("dry run under an untracked parent: %v", err)
	}
	if _, err := r.flow.FilePlan(r.ctx, PlanFiling{File: planFile()}); !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "hopper parent track ENG-1") {
		t.Errorf("filing under an untracked parent: %v", err)
	}
	if len(fake.Created()) != 0 {
		t.Errorf("created %v", fake.Created())
	}
}

func TestFilePlanRefusesAnUnknownRepoNoRepoOrABadFile(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Plan", State: "Backlog"})
	if _, err := r.flow.TrackParent(r.ctx, "ENG-1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.flow.FilePlan(r.ctx, PlanFiling{File: planFile()}); !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), `repo "trellis"`) {
		t.Errorf("unknown repo: %v", err)
	}
	noRepo := planFile()
	noRepo.Repo, noRepo.Tickets[1].Repo = "", ""
	if _, err := r.flow.FilePlan(r.ctx, PlanFiling{File: noRepo}); !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "no repo") {
		t.Errorf("no repo and no default: %v", err)
	}
	bad := planFile()
	bad.Tickets[0].AcceptanceCriteria = nil
	if _, err := r.flow.FilePlan(r.ctx, PlanFiling{File: bad}); !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "no acceptance criteria") {
		t.Errorf("bad file: %v", err)
	}
	if len(fake.Created()) != 0 {
		t.Errorf("created %v", fake.Created())
	}
}

func TestFilePlanStopsWithEverythingInBacklogWhenABlockerIsMissing(t *testing.T) {
	t.Parallel()
	r, fake := newPlanRig(t)
	f := planFile()
	f.Tickets[0].BlockedBy = []string{"schema", "ENG-404"}
	_, err := r.flow.FilePlan(r.ctx, PlanFiling{File: f})
	if err == nil || !strings.Contains(err.Error(), "ENG-404") || !strings.Contains(err.Error(), "file again") {
		t.Errorf("err = %v", err)
	}
	if len(fake.Moves()) != 0 {
		t.Errorf("moved %+v", fake.Moves())
	}
}

// TestFilePlanKeepsAStartAfterTicketInBacklogUntilItsTimer: a start_after
// ticket stays in Backlog on a to_todo timer its filer owns, filing again
// keeps that timer, and once it reaches Todo its blockers still hold it, so
// it starts at the later of the two.
func TestFilePlanKeepsAStartAfterTicketInBacklogUntilItsTimer(t *testing.T) {
	t.Parallel()
	r, fake := newPlanRig(t)
	r.now = r.now.Truncate(time.Second)
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	sess := r.liveSession(chat.ID)
	f := planFile()
	f.Tickets[0].StartAfter = "3d"

	dry, err := r.flow.FilePlan(r.ctx, PlanFiling{File: f, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if api := filedByID(dry)["api"]; api.StartAfter != "3d" || !api.StartAt.Equal(r.now.Add(72*time.Hour)) {
		t.Errorf("dry run's api = %+v", api)
	}
	if _, err := r.flow.FilePlan(r.ctx, PlanFiling{File: f}); !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "start_after needs a task") {
		t.Errorf("filing start_after with no owner: %v", err)
	}
	if len(fake.Created()) != 0 {
		t.Fatalf("a refused filing created %v", fake.Created())
	}

	filed, err := r.flow.FilePlan(r.ctx, PlanFiling{File: f, SessionID: sess.ID})
	if err != nil {
		t.Fatal(err)
	}
	ids := filedByID(filed)
	api, schema := ids["api"], ids["schema"]
	due := r.now.Add(72 * time.Hour)
	if api.State != linear.Backlog || !api.StartAt.Equal(due) || schema.State != linear.Todo {
		t.Errorf("filed = %+v", filed.Tickets)
	}
	if issue, _ := fake.Issue(api.Identifier); !strings.Contains(issue.Description, "## Start after\n\nNot before 3d") {
		t.Errorf("api's description = %q", issue.Description)
	}
	timers := r.toTodoTimers(api.Identifier, store.TimerPending)
	if len(timers) != 1 || timers[0].OwnerID != chat.ID || !timers[0].DueAt.Equal(due) ||
		string(timers[0].Payload) != `{"ticket":"`+api.Identifier+`","start_after":"3d"}` {
		t.Fatalf("api's timers = %+v", timers)
	}

	// Filed again an hour later, "3d" still counts from the first filing.
	r.now = r.now.Add(time.Hour)
	again, err := r.flow.FilePlan(r.ctx, PlanFiling{File: f, SessionID: sess.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got := filedByID(again)["api"]; !got.StartAt.Equal(due) || got.State != linear.Backlog {
		t.Errorf("filed again, api = %+v", got)
	}
	if all := r.toTodoTimers(api.Identifier, ""); len(all) != 1 {
		t.Errorf("filing again left timers %+v", all)
	}
	// A changed start_after moves the timer.
	f.Tickets[0].StartAfter = "4d"
	if _, err := r.flow.FilePlan(r.ctx, PlanFiling{File: f, SessionID: sess.ID}); err != nil {
		t.Fatal(err)
	}
	due = r.now.Add(96 * time.Hour)
	if pending := r.toTodoTimers(api.Identifier, store.TimerPending); len(pending) != 1 || !pending[0].DueAt.Equal(due) {
		t.Errorf("after start_after changed, timers = %+v", pending)
	}

	r.now = due.Add(-time.Minute)
	r.pollTimers()
	if issue, _ := fake.Issue(api.Identifier); issue.State != linear.Backlog {
		t.Errorf("before its start_after api is %s", issue.State)
	}
	r.now = due
	r.pollTimers()
	if issue, _ := fake.Issue(api.Identifier); issue.State != linear.Todo {
		t.Errorf("at its start_after api is %s", issue.State)
	}
	r.ingest()
	id, err := r.flow.ticketTask(r.ctx, api.Identifier)
	if err != nil || id == "" {
		t.Fatalf("api's task = %q, %v", id, err)
	}
	waits, err := r.store.ListWaits(r.ctx, store.WaitFilter{TaskID: id, Kind: store.WaitBlockedBy})
	if err != nil || len(waits) != 2 {
		t.Errorf("api in Todo with open blockers has waits %+v, %v; want both blockers", waits, err)
	}
}

// TestARevisionCannotStartAScheduledTicketEarly: a start_after ticket
// changed to hold loses its timer, so it does not move at the old time, and
// a start_after given to a ticket already in Todo is refused before filing
// changes anything, since nothing would hold it back.
func TestARevisionCannotStartAScheduledTicketEarly(t *testing.T) {
	t.Parallel()
	r, fake := newPlanRig(t)
	r.now = r.now.Truncate(time.Second)
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	sess := r.liveSession(chat.ID)
	f := planFile()
	f.Tickets[0].StartAfter = "3d"
	filed, err := r.flow.FilePlan(r.ctx, PlanFiling{File: f, SessionID: sess.ID})
	if err != nil {
		t.Fatal(err)
	}
	api, schema := filedByID(filed)["api"], filedByID(filed)["schema"]

	f.Tickets[0].StartAfter, f.Tickets[0].Hold = "", true
	if _, err := r.flow.FilePlan(r.ctx, PlanFiling{File: f, SessionID: sess.ID}); err != nil {
		t.Fatal(err)
	}
	if pending := r.toTodoTimers(api.Identifier, store.TimerPending); len(pending) != 0 {
		t.Errorf("held now, api still has timers %+v", pending)
	}
	r.now = r.now.Add(72 * time.Hour)
	r.pollTimers()
	if issue, _ := fake.Issue(api.Identifier); issue.State != linear.Backlog {
		t.Errorf("a held ticket moved to %s at its old start_after", issue.State)
	}

	// schema is in Todo with its task still queued.
	r.ingest()
	f.Tickets[1].StartAfter = "2d"
	f.Tickets[1].Title = "The schema, revised"
	_, err = r.flow.FilePlan(r.ctx, PlanFiling{File: f, SessionID: sess.ID})
	if !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), schema.Identifier+" (schema) is already Todo, so start_after 2d cannot hold it back") {
		t.Errorf("start_after on a ticket in Todo: %v", err)
	}
	if issue, _ := fake.Issue(schema.Identifier); issue.Title != "The schema" || issue.State != linear.Todo {
		t.Errorf("a refused filing changed schema: %+v", issue)
	}
	if all := r.toTodoTimers(schema.Identifier, ""); len(all) != 0 {
		t.Errorf("a refused filing made timers %+v", all)
	}
}

func TestAPlanTicketCannotHoldAndStartAfter(t *testing.T) {
	t.Parallel()
	f := planFile()
	f.Tickets[2].StartAfter = "2026-12-20 09:00"
	if _, err := f.Check(); !errors.Is(err, plan.ErrInvalid) || !strings.Contains(err.Error(), "both hold and start_after") {
		t.Errorf("hold and start_after: %v", err)
	}
	f.Tickets[2].Hold = false
	f.Tickets[1].StartAfter = "Saturday"
	if _, err := f.Check(); !errors.Is(err, plan.ErrInvalid) || !strings.Contains(err.Error(), `schema has start_after "Saturday" is not a time`) {
		t.Errorf("a start_after that is not a time: %v", err)
	}
}

// pauseLinear routes the rig's Linear calls through a proxy that holds the
// first call of op until unpause, and closes entered when it arrives.
func pauseLinear(t *testing.T, r *startRig, fake *fakelinear.Server, op string) (entered <-chan struct{}, unpause func()) {
	t.Helper()
	target, err := url.Parse(fake.URL())
	if err != nil {
		t.Fatal(err)
	}
	upstream := httputil.NewSingleHostReverseProxy(target)
	in, release := make(chan struct{}), make(chan struct{})
	var first sync.Once
	paused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		if bytes.Contains(body, []byte(" "+op+"(")) {
			first.Do(func() {
				close(in)
				<-release
			})
		}
		upstream.ServeHTTP(w, req)
	}))
	t.Cleanup(paused.Close)
	var once sync.Once
	unpause = func() { once.Do(func() { close(release) }) }
	t.Cleanup(unpause)
	r.flow.linear.URL = paused.URL
	return in, unpause
}

// TestARevisionLosingToTheOldWakeSaysSo: the old start_after timer fires
// while a refile that moves it, or holds the ticket, is reading Linear. The
// wake won, so the refile reports the conflict instead of a schedule that no
// longer holds the ticket back.
func TestARevisionLosingToTheOldWakeSaysSo(t *testing.T) {
	t.Parallel()
	type revision struct {
		revise func(*plan.Ticket)
		// pause is the Linear read the old wake beats: the first read of
		// the plan's tickets, or the later read of their blockers.
		pause string
		want  string
	}
	postpone := func(tk *plan.Ticket) { tk.StartAfter = "2h" }
	hold := func(tk *plan.Ticket) { tk.StartAfter, tk.Hold = "", true }
	for name, c := range map[string]revision{
		"postponed after the tickets were read":  {postpone, "IssueRelations", "moved to Todo at its old start_after"},
		"held after the tickets were read":       {hold, "IssueRelations", "moved to Todo at its old start_after"},
		"postponed before the tickets were read": {postpone, "AllChildren", "is already Todo, so start_after 2h cannot hold it back"},
		"held before the tickets were read":      {hold, "AllChildren", "moved to Todo at its old start_after"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, fake := newPlanRig(t)
			chat, err := r.flow.NewChat(r.ctx, "hopper")
			if err != nil {
				t.Fatal(err)
			}
			sess := r.liveSession(chat.ID)
			f := planFile()
			f.Tickets[0].StartAfter = "1h"
			filed, err := r.flow.FilePlan(r.ctx, PlanFiling{File: f, SessionID: sess.ID})
			if err != nil {
				t.Fatal(err)
			}
			api := filedByID(filed)["api"]
			r.now = r.now.Add(time.Hour)
			c.revise(&f.Tickets[0])

			entered, unpause := pauseLinear(t, r, fake, c.pause)
			refiled := make(chan error, 1)
			go func() {
				_, err := r.flow.FilePlan(r.ctx, PlanFiling{File: f, SessionID: sess.ID})
				refiled <- err
			}()
			select {
			case <-entered:
			case err := <-refiled:
				t.Fatalf("the refile never made Linear call %s: %v", c.pause, err)
			}
			r.pollTimers()
			unpause()
			err = <-refiled
			if !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), api.Identifier) || !strings.Contains(err.Error(), c.want) {
				t.Errorf("refile after the old wake won = %v", err)
			}
			if issue, _ := fake.Issue(api.Identifier); issue.State != linear.Todo {
				t.Errorf("api is %s; want the old wake's Todo", issue.State)
			}
			if pending := r.toTodoTimers(api.Identifier, store.TimerPending); len(pending) != 0 {
				t.Errorf("the losing refile left timers %+v", pending)
			}
		})
	}
}
