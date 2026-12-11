package workflow

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/validate"
)

func (r *startRig) withLinear() *fakelinear.Server {
	fake := fakelinear.New(r.t)
	client := linear.New("lin_api_test")
	client.URL = fake.URL()
	r.flow.linear = client
	return fake
}

func TestTrackParentNeedsAKeyAndAParentLinearHas(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	if _, err := r.flow.TrackParent(r.ctx, "ENG-1", ""); !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "LINEAR_API_KEY") {
		t.Errorf("without a key: %v", err)
	}
	fake := r.withLinear()
	fake.AddProject(fakelinear.Project{ID: "proj-1", SlugID: "89204bfeef75", Name: "Infra"})
	for _, ref := range []string{"", "ENG-404", "https://linear.app/x/project/nothing-000000000000"} {
		if _, err := r.flow.TrackParent(r.ctx, ref, ""); !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("track %q: %v", ref, err)
		}
	}
	p, err := r.flow.TrackParent(r.ctx, "89204bfeef75", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != store.ParentProject || p.LinearID != "proj-1" || p.Title != "Infra" {
		t.Errorf("tracked %+v", p)
	}
	views, err := r.flow.ParentViews(r.ctx)
	if err != nil || len(views) != 1 || views[0].ID != p.ID {
		t.Errorf("parents = %+v, %v", views, err)
	}
	if _, err := r.flow.UntrackParent(r.ctx, "infra"); err != nil {
		t.Errorf("untrack by title: %v", err)
	}
}

func TestCreateParentFilesItInBacklogInTheProjectAndTracksIt(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	if _, err := r.flow.CreateParent(r.ctx, NewParent{Title: "x", Project: "Infra"}); !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "LINEAR_API_KEY") {
		t.Errorf("without a key: %v", err)
	}
	fake := r.withLinear()
	fake.AddProject(fakelinear.Project{ID: "proj-1", SlugID: "89204bfeef75", Name: "Infra"})
	fake.AddProject(fakelinear.Project{ID: "proj-2", SlugID: "aaaabbbbcccc", Name: "Payments"})
	if _, err := r.flow.TrackParent(r.ctx, "89204bfeef75", ""); err != nil {
		t.Fatal(err)
	}
	for _, n := range []NewParent{{Project: "infra"}, {Title: "x"}, {Title: "x", Project: "https://linear.app/x/project/nothing-000000000000"}} {
		if _, err := r.flow.CreateParent(r.ctx, n); !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("create %+v: %v", n, err)
		}
	}

	p, err := r.flow.CreateParent(r.ctx, NewParent{Title: " Speed up ingest ", Description: "Why.", Project: "infra"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != store.ParentIssue || p.Ticket == "" || p.Title != "Speed up ingest" {
		t.Errorf("tracked %+v", p)
	}
	issue, ok := fake.Issue(p.Ticket)
	if !ok || issue.State != linear.Backlog || issue.Project != "proj-1" || issue.Description != "Why." || issue.NotMine {
		t.Errorf("filed %+v", issue)
	}

	other, err := r.flow.CreateParent(r.ctx, NewParent{Title: "Untracked project", Project: "https://linear.app/x/project/payments-aaaabbbbcccc"})
	if err != nil {
		t.Fatal(err)
	}
	if issue, _ := fake.Issue(other.Ticket); issue.Project != "proj-2" {
		t.Errorf("filed in an untracked project: %+v", issue)
	}
	views, err := r.flow.ParentViews(r.ctx)
	if err != nil || len(views) != 3 {
		t.Errorf("parents = %+v, %v", views, err)
	}
}

func TestAStartedTaskMovesItsTicketToInProgress(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "x"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-3", Title: "z", State: "In Review"})
	one := r.queue("ENG-1", "x")
	missing := r.queue("ENG-2", "y")
	started := r.queue("ENG-3", "z")
	r.poll()
	for _, q := range []*store.Task{one, missing, started} {
		if got := r.task(q.ID); got.Stage != store.StageCoding {
			t.Errorf("%s did not start: %+v", q.Ticket, got)
		}
	}
	if got := fake.Moves(); !slices.Equal(got, []fakelinear.Move{{Identifier: "ENG-1", From: "Todo", To: "In Progress"}}) {
		t.Errorf("moves = %+v", got)
	}
}

func TestARepoLabelNotInTheConfigAsksAtOnce(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	q, err := r.store.CreateTask(r.ctx, store.Task{Ticket: "ENG-1", Title: "x", Repo: "trellis", Stage: store.StageQueued})
	if err != nil {
		t.Fatal(err)
	}
	r.poll()
	got := r.task(q.ID)
	if got.Stage != store.StageQueued || got.StartAttempts != maxStartAttempts || !strings.Contains(got.StartError, `repo "trellis" is not in the daemon's config`) {
		t.Errorf("task = %+v", got)
	}
	open := r.openRequests(q.ID)
	if len(open) != 1 {
		t.Fatalf("requests = %+v", open)
	}
	var question request.Question
	if err := json.Unmarshal(open[0].Payload, &question); err != nil {
		t.Fatal(err)
	}
	if question.Action != request.ActionStartFailed || !strings.HasPrefix(question.Context, "Trying again will not help") {
		t.Errorf("question = %+v", question)
	}
}

func TestTicketForASession(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	if _, err := r.flow.Ticket(r.ctx, TicketRef{Ticket: "ENG-1"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("without a key: %v", err)
	}
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Do it", Description: "All of it"})
	q := r.queue("ENG-1", "x")
	r.poll()
	session := r.sessionOf(q.ID)

	got, err := r.flow.Ticket(r.ctx, TicketRef{SessionID: session})
	if err != nil {
		t.Fatal(err)
	}
	if got.Identifier != "ENG-1" || got.Title != "Do it" || got.Description != "All of it" || got.State != "In Progress" {
		t.Errorf("ticket = %+v", got)
	}
	if got, err := r.flow.Ticket(r.ctx, TicketRef{Ticket: "eng-1", SessionID: "s-ignored"}); err != nil || got.Identifier != "ENG-1" {
		t.Errorf("by ticket: %+v, %v", got, err)
	}

	byHand, err := r.store.CreateTask(r.ctx, store.Task{Title: "no ticket", Stage: store.StageCoding})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := r.store.CreateSession(r.ctx, store.Session{TaskID: byHand.ID, Role: store.SessionRoleMain, Harness: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []TicketRef{{SessionID: sess.ID}, {}, {Ticket: "not a ticket"}, {Ticket: "ENG-404"}} {
		if _, err := r.flow.Ticket(r.ctx, ref); !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("%+v: %v", ref, err)
		}
	}
	if _, err := r.flow.Ticket(r.ctx, TicketRef{SessionID: "s-none"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a missing session: %v", err)
	}
}

func TestIngestLeavesATicketThatGotATaskMeanwhile(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	byHand := r.queue("ENG-2", "by hand")
	issue := linear.Issue{Identifier: "ENG-2", Title: "Ready", State: "Todo", BlockersKnown: true}
	got, err := r.flow.ingestTicket(r.ctx, store.Parent{ID: "p-1"}, issue, nil)
	if got != nil || err != nil {
		t.Fatalf("ingestTicket = %+v, %v", got, err)
	}
	tasks, err := r.store.ListTasks(r.ctx, store.TaskFilter{IncludeClosed: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].ID != byHand.ID || tasks[0].ParentID != "" {
		t.Errorf("tasks = %+v", tasks)
	}
}
