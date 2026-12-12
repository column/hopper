package linear_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/testkit/fakelinear"
)

func client(fake *fakelinear.Server) *linear.Client {
	c := linear.New("lin_api_test")
	c.URL = fake.URL()
	return c
}

func identifiers(issues []linear.Issue) []string {
	var out []string
	for _, i := range issues {
		out = append(out, i.Identifier)
	}
	return out
}

func find(t *testing.T, issues []linear.Issue, identifier string) linear.Issue {
	t.Helper()
	for _, i := range issues {
		if i.Identifier == identifier {
			return i
		}
	}
	t.Fatalf("%s is not among %v", identifier, identifiers(issues))
	return linear.Issue{}
}

func TestIssueChildrenReadsBlockersForCandidatesOnly(t *testing.T) {
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "The parent", State: "In Progress"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-9", Title: "Elsewhere", State: "In Review"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Title: "Ready", Parent: "ENG-1", Labels: []string{"repo:hopper"}})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-3", Title: "Blocked", Parent: "ENG-1", BlockedBy: []string{"ENG-9"}})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-4", Title: "Started", Parent: "ENG-1", State: "In Progress", BlockedBy: []string{"ENG-9"}})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-5", Title: "A phase", Parent: "ENG-1"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-6", Title: "In the phase", Parent: "ENG-5"})

	parent, issues, err := client(fake).IssueChildren(context.Background(), "ENG-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if parent.Identifier != "ENG-1" || parent.Name != "The parent" || parent.ID == "" {
		t.Errorf("parent = %+v", parent)
	}
	if got := identifiers(issues); !slices.Equal(got, []string{"ENG-2", "ENG-3", "ENG-4", "ENG-5"}) {
		t.Fatalf("children = %v", got)
	}
	ready := find(t, issues, "ENG-2")
	if !ready.Candidate() || !ready.BlockersKnown || len(ready.Blockers) != 0 || !slices.Equal(ready.Labels, []string{"repo:hopper"}) {
		t.Errorf("ENG-2 = %+v", ready)
	}
	blocked := find(t, issues, "ENG-3")
	if !blocked.BlockersKnown || !slices.Equal(blocked.Blockers, []linear.Blocker{{Identifier: "ENG-9", State: "In Review"}}) {
		t.Errorf("ENG-3 = %+v", blocked)
	}
	if started := find(t, issues, "ENG-4"); started.BlockersKnown || started.Blockers != nil {
		t.Errorf("blockers were read for ENG-4, which is not a candidate: %+v", started)
	}
	if phase := find(t, issues, "ENG-5"); !phase.HasChildren || phase.Candidate() {
		t.Errorf("ENG-5 = %+v", phase)
	}
	if got := fake.Ops(); !slices.Equal(got, []string{"IssueChildren", "IssueBlockers"}) {
		t.Errorf("operations = %v, want one listing and one blocker query", got)
	}
}

func TestIssue(t *testing.T) {
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{ID: "uuid-1", Identifier: "ENG-1", Title: "The parent"})
	got, err := client(fake).Issue(context.Background(), "ENG-1")
	if err != nil {
		t.Fatal(err)
	}
	if got != (linear.Parent{ID: "uuid-1", Identifier: "ENG-1", Name: "The parent"}) {
		t.Errorf("issue = %+v", got)
	}
}

func TestIssueChildrenSkipsTheBlockerQueryWithoutCandidates(t *testing.T) {
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "The parent"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Parent: "ENG-1", State: "Done"})
	if _, _, err := client(fake).IssueChildren(context.Background(), "ENG-1", nil); err != nil {
		t.Fatal(err)
	}
	if got := fake.Ops(); !slices.Equal(got, []string{"IssueChildren"}) {
		t.Errorf("operations = %v", got)
	}
}

func TestProjectIssuesAreTheKeyOwnersOnly(t *testing.T) {
	fake := fakelinear.New(t)
	fake.AddProject(fakelinear.Project{ID: "proj-1", SlugID: "89204bfeef75", Name: "Infra: ECR"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Project: "proj-1"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-3", Project: "proj-1", NotMine: true})
	c := client(fake)

	p, err := c.Project(context.Background(), "https://linear.app/column-na/project/infra-ecr-89204bfeef75/overview")
	if err != nil {
		t.Fatal(err)
	}
	if p != (linear.Project{ID: "proj-1", SlugID: "89204bfeef75", Name: "Infra: ECR"}) {
		t.Errorf("project = %+v", p)
	}
	parent, issues, err := c.ProjectIssues(context.Background(), p.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if parent.Name != "Infra: ECR" || parent.Identifier != "" {
		t.Errorf("parent = %+v", parent)
	}
	if got := identifiers(issues); !slices.Equal(got, []string{"ENG-2"}) {
		t.Errorf("issues = %v", got)
	}
}

func TestListingsPageAndLeaveOutClosedIssues(t *testing.T) {
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", State: "In Progress"})
	fake.AddProject(fakelinear.Project{ID: "proj-1", Name: "A project"})
	closed := []string{"Done", "Canceled", "Validation"}
	var want []string
	for n := 2; n < 252; n++ {
		id := fmt.Sprintf("ENG-%d", n)
		state := "Todo"
		if n%10 == 0 {
			state = closed[n/10%len(closed)]
		} else {
			want = append(want, id)
		}
		fake.AddIssue(fakelinear.Issue{Identifier: id, State: state, Parent: "ENG-1"})
		fake.AddIssue(fakelinear.Issue{Identifier: "P" + id, State: state, Project: "proj-1"})
	}
	c := client(fake)

	_, issues, err := c.IssueChildren(context.Background(), "ENG-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := identifiers(issues); !slices.Equal(got, want) {
		t.Errorf("children: got %d %v, want %d", len(got), got, len(want))
	}
	_, issues, err = c.ProjectIssues(context.Background(), "proj-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(issues); got != len(want) {
		t.Errorf("project issues = %d, want %d", got, len(want))
	}
	var listings []string
	for _, op := range fake.Ops() {
		if op != "IssueBlockers" {
			listings = append(listings, op)
		}
	}
	if want := []string{"IssueChildren", "IssueChildren", "IssueChildren", "ProjectIssues", "ProjectIssues", "ProjectIssues"}; !slices.Equal(listings, want) {
		t.Errorf("listings = %v, want %v", listings, want)
	}
}

func TestAListingTooLongIsAnError(t *testing.T) {
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", State: "In Progress"})
	for n := 2; n < 1003; n++ {
		fake.AddIssue(fakelinear.Issue{Identifier: fmt.Sprintf("ENG-%d", n), Parent: "ENG-1"})
	}
	_, issues, err := client(fake).IssueChildren(context.Background(), "ENG-1", nil)
	if err == nil || !strings.Contains(err.Error(), "more than 1000") {
		t.Fatalf("err = %v, issues = %d", err, len(issues))
	}
	if slices.Contains(fake.Ops(), "IssueBlockers") {
		t.Error("blockers were read for a partial listing")
	}
}

func TestBlockersAreReadForQueuedIssuesToo(t *testing.T) {
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", State: "In Progress"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-9", State: "In Review"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Parent: "ENG-1", State: "In Progress", BlockedBy: []string{"ENG-9"}})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-3", Parent: "ENG-1", State: "Backlog", BlockedBy: []string{"ENG-9"}})
	c := client(fake)

	_, issues, err := c.IssueChildren(context.Background(), "ENG-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := find(t, issues, "ENG-2"); got.BlockersKnown || got.Blockers != nil {
		t.Errorf("with nothing queued: ENG-2 = %+v", got)
	}
	queued := func(ticket string) bool { return ticket == "ENG-2" }
	_, issues, err = c.IssueChildren(context.Background(), "ENG-1", queued)
	if err != nil {
		t.Fatal(err)
	}
	if got := find(t, issues, "ENG-2"); !got.BlockersKnown || len(got.Blockers) != 1 || got.Blockers[0].Identifier != "ENG-9" {
		t.Errorf("queued: ENG-2 = %+v", got)
	}
	if got := find(t, issues, "ENG-3"); got.BlockersKnown {
		t.Errorf("not queued: ENG-3 = %+v", got)
	}
}

func TestBlockersPastTheFirstPageOfRelationsAreRead(t *testing.T) {
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", State: "In Progress"})
	var related []string
	for n := 100; n < 220; n++ {
		id := fmt.Sprintf("ENG-%d", n)
		fake.AddIssue(fakelinear.Issue{Identifier: id, State: "Done"})
		related = append(related, id)
	}
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-9", State: "In Review"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Parent: "ENG-1", Related: related, BlockedBy: []string{"ENG-9"}})

	_, issues, err := client(fake).IssueChildren(context.Background(), "ENG-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	got := find(t, issues, "ENG-2")
	if !got.BlockersKnown || len(got.Blockers) != 1 || got.Blockers[0].Identifier != "ENG-9" {
		t.Errorf("ENG-2 = %+v", got)
	}
	n := 0
	for _, op := range fake.Ops() {
		if op == "IssueRelations" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("read %d more pages of relations, want 2", n)
	}
}

func TestTooManyRelationsLeaveBlockersUnknown(t *testing.T) {
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", State: "In Progress"})
	var related []string
	for n := 1000; n < 1501; n++ {
		id := fmt.Sprintf("ENG-%d", n)
		fake.AddIssue(fakelinear.Issue{Identifier: id, State: "Done"})
		related = append(related, id)
	}
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Parent: "ENG-1", Related: related})

	_, issues, err := client(fake).IssueChildren(context.Background(), "ENG-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := find(t, issues, "ENG-2"); got.BlockersKnown {
		t.Errorf("ENG-2 = %+v", got)
	}
}

func TestNotFound(t *testing.T) {
	fake := fakelinear.New(t)
	c := client(fake)
	ctx := context.Background()
	if _, _, err := c.IssueChildren(ctx, "ENG-404", nil); !errors.Is(err, linear.ErrNotFound) {
		t.Errorf("IssueChildren: %v", err)
	}
	if _, err := c.Issue(ctx, "ENG-404"); !errors.Is(err, linear.ErrNotFound) {
		t.Errorf("Issue: %v", err)
	}
	if _, err := c.Project(ctx, "89204bfeef75"); !errors.Is(err, linear.ErrNotFound) {
		t.Errorf("Project: %v", err)
	}
	if _, err := c.Ticket(ctx, "ENG-404"); !errors.Is(err, linear.ErrNotFound) {
		t.Errorf("Ticket: %v", err)
	}
	if _, err := c.Project(ctx, "  "); err == nil {
		t.Error("Project with a blank reference: no error")
	}
}

func TestRateLimit(t *testing.T) {
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1"})
	fake.RateLimit(1)
	if _, _, err := client(fake).IssueChildren(context.Background(), "ENG-1", nil); !errors.Is(err, linear.ErrRateLimited) {
		t.Errorf("RATELIMITED: err = %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte("slow down"))
	}))
	defer srv.Close()
	c := linear.New("lin_api_test")
	c.URL = srv.URL
	if _, err := c.Ticket(context.Background(), "ENG-1"); !errors.Is(err, linear.ErrRateLimited) {
		t.Errorf("429: err = %v", err)
	}
}

func TestOtherErrorsAreNotRateLimits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer srv.Close()
	c := linear.New("lin_api_test")
	c.URL = srv.URL
	_, err := c.Ticket(context.Background(), "ENG-1")
	if err == nil || errors.Is(err, linear.ErrRateLimited) || !strings.Contains(err.Error(), "HTTP 500: boom") {
		t.Errorf("err = %v", err)
	}
}

func TestTicket(t *testing.T) {
	fake := fakelinear.New(t)
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	fake.AddIssue(fakelinear.Issue{
		Identifier: "ENG-2", Title: "Do it", Description: "All of it", State: "In Progress",
		Comments: []fakelinear.Comment{
			{Author: "Ben", Body: "second", CreatedAt: at.Add(time.Hour)},
			{Author: "GitHub", Body: "deployed", Bot: true, CreatedAt: at},
			{Author: "Ada", Body: "first", CreatedAt: at},
		},
	})
	got, err := client(fake).Ticket(context.Background(), "ENG-2")
	if err != nil {
		t.Fatal(err)
	}
	if got.Identifier != "ENG-2" || got.Title != "Do it" || got.State != "In Progress" || got.Description != "All of it" || got.URL == "" {
		t.Errorf("ticket = %+v", got)
	}
	want := []linear.Comment{{Author: "Ada", Body: "first", CreatedAt: at}, {Author: "Ben", Body: "second", CreatedAt: at.Add(time.Hour)}}
	if !slices.EqualFunc(got.Comments, want, func(a, b linear.Comment) bool {
		return a.Author == b.Author && a.Body == b.Body && a.CreatedAt.Equal(b.CreatedAt)
	}) {
		t.Errorf("comments = %+v, want %+v", got.Comments, want)
	}
}

func TestMoveToLeavesStartedTicketsAlone(t *testing.T) {
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-2"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-3", State: "In Review"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-4", State: "Backlog"})
	c := client(fake)
	ctx := context.Background()
	for ticket, want := range map[string]bool{"ENG-2": true, "ENG-3": false, "ENG-4": true} {
		moved, err := c.MoveTo(ctx, ticket, linear.InProgress)
		if err != nil {
			t.Fatalf("%s: %v", ticket, err)
		}
		if moved != want {
			t.Errorf("%s moved = %t, want %t", ticket, moved, want)
		}
	}
	if fake.State("ENG-2") != "In Progress" || fake.State("ENG-3") != "In Review" || fake.State("ENG-4") != "In Progress" {
		t.Errorf("states: %s %s %s", fake.State("ENG-2"), fake.State("ENG-3"), fake.State("ENG-4"))
	}
	if _, err := c.MoveTo(ctx, "ENG-2", "Nowhere"); err != nil {
		t.Errorf("a started ticket is left alone before the state is looked up: %v", err)
	}
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-5"})
	if _, err := c.MoveTo(ctx, "ENG-5", "Nowhere"); err == nil || !strings.Contains(err.Error(), `no "Nowhere" state`) {
		t.Errorf("an unknown state: %v", err)
	}
}

func TestSetStateMovesFromAnyStateAndLeavesOneAlreadyThere(t *testing.T) {
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-2", State: "In Review"})
	c := client(fake)
	ctx := context.Background()
	from, to, err := c.SetState(ctx, "ENG-2", "validation")
	if err != nil || from != "In Review" || to != "Validation" || fake.State("ENG-2") != "Validation" {
		t.Errorf("SetState = %q, %q, %v; ENG-2 is %s", from, to, err, fake.State("ENG-2"))
	}
	from, to, err = c.SetState(ctx, "ENG-2", "Validation")
	if err != nil || from != to || len(fake.Moves()) != 1 {
		t.Errorf("again = %q, %q, %v; moves %+v", from, to, err, fake.Moves())
	}
	if _, _, err := c.SetState(ctx, "ENG-2", "Nowhere"); err == nil || !strings.Contains(err.Error(), `no "Nowhere" state`) {
		t.Errorf("an unknown state: %v", err)
	}
}

func TestFinishMovesStartedTicketsOnly(t *testing.T) {
	fake := fakelinear.New(t)
	for ticket, state := range map[string]string{"ENG-1": "In Progress", "ENG-2": "Validation", "ENG-3": "Done", "ENG-4": "Canceled", "ENG-5": "Todo"} {
		fake.AddIssue(fakelinear.Issue{Identifier: ticket, State: state})
	}
	c := client(fake)
	ctx := context.Background()
	for ticket, want := range map[string]bool{"ENG-1": true, "ENG-2": false, "ENG-3": false, "ENG-4": false, "ENG-5": true} {
		moved, err := c.Finish(ctx, ticket, "Validation")
		if err != nil || moved != want {
			t.Errorf("Finish(%s) = %v, %v; want %v", ticket, moved, err, want)
		}
	}
	if got := fake.State("ENG-1"); got != "Validation" {
		t.Errorf("ENG-1 is %s", got)
	}
	if _, err := c.Finish(ctx, "ENG-9", "Validation"); !errors.Is(err, linear.ErrNotFound) {
		t.Errorf("Finish of a missing issue = %v", err)
	}
}

func TestTicketCommentsSinceReadsOneTicketAfterATime(t *testing.T) {
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "The parent"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Title: "Ours", Parent: "ENG-1"})
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-3", Title: "A sibling", Parent: "ENG-1"})
	merged := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fake.AddComment("ENG-2", fakelinear.Comment{Author: "Deploy Bot", Body: "before the merge", CreatedAt: merged.Add(-time.Hour)})
	fake.AddComment("ENG-2", fakelinear.Comment{Author: "Deploy Bot", Body: "deployed", CreatedAt: merged.Add(time.Hour)})
	fake.AddComment("ENG-3", fakelinear.Comment{Author: "Deploy Bot", Body: "another ticket's", CreatedAt: merged.Add(time.Hour)})
	fake.AddComment("ENG-2", fakelinear.Comment{Author: "Deploy Bot", Body: "redeployed", CreatedAt: merged.Add(2 * time.Hour)})

	got, err := client(fake).TicketCommentsSince(context.Background(), "ENG-2", merged)
	if err != nil {
		t.Fatal(err)
	}
	var bodies []string
	for _, c := range got {
		if c.Issue != "ENG-2" || c.Author != "Deploy Bot" || c.URL == "" {
			t.Errorf("comment = %+v", c)
		}
		bodies = append(bodies, c.Body)
	}
	if !slices.Equal(bodies, []string{"deployed", "redeployed"}) {
		t.Errorf("bodies = %q, want ENG-2's two after the merge, oldest first", bodies)
	}
	if _, err := client(fake).TicketCommentsSince(context.Background(), "ENG-404", merged); !errors.Is(err, linear.ErrNotFound) {
		t.Errorf("a missing ticket: %v, want not found", err)
	}
}
