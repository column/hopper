package workflow

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/plan"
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
