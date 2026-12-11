package httpapi

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/workflow"
)

func (h *harness) withLinear() *fakelinear.Server {
	h.t.Helper()
	fake := fakelinear.New(h.t)
	client := linear.New("lin_api_test")
	client.URL = fake.URL()
	h.flow = workflow.New(workflow.Deps{Store: h.store, Config: h.cfg, Send: h.send, Linear: client})
	h.srv.flow = h.flow
	return fake
}

func TestTrackListAndUntrackOverHTTP(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	fake := h.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})

	var tracked store.Parent
	decodeResponse(t, h.do(http.MethodPost, "/v1/parents", h.token, `{"ref":"ENG-1"}`), http.StatusOK, &tracked)
	if tracked.Ticket != "ENG-1" || tracked.Title != "Phase 1" || !tracked.Tracked() {
		t.Fatalf("tracked %+v", tracked)
	}
	var parents []workflow.ParentView
	h.getJSON("/v1/parents", &parents)
	if len(parents) != 1 || parents[0].ID != tracked.ID {
		t.Errorf("parents = %+v", parents)
	}

	decodeResponse(t, h.do(http.MethodPost, "/v1/parents", h.token, `{"ref":"ENG-404"}`), http.StatusBadRequest, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/parents", h.token, `{"ticket":"ENG-1"}`), http.StatusBadRequest, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/parents", "", `{"ref":"ENG-1"}`), http.StatusUnauthorized, nil)

	repoPath := "/v1/parents/" + tracked.ID + "/repo"
	var set store.Parent
	decodeResponse(t, h.do(http.MethodPost, repoPath, h.token, `{"repo":"hopper"}`), http.StatusOK, &set)
	if set.Repo != "hopper" {
		t.Errorf("repo set: %+v", set)
	}
	decodeResponse(t, h.do(http.MethodPost, repoPath, h.token, `{"repo":"nope"}`), http.StatusBadRequest, nil)
	var cleared store.Parent
	decodeResponse(t, h.do(http.MethodPost, repoPath, h.token, `{"repo":""}`), http.StatusOK, &cleared)
	if cleared.ID != tracked.ID || cleared.Repo != "" {
		t.Errorf("repo cleared: %+v", cleared)
	}

	var untracked store.Parent
	decodeResponse(t, h.do(http.MethodDelete, "/v1/parents/"+tracked.ID, h.token, ""), http.StatusOK, &untracked)
	if untracked.ID != tracked.ID || untracked.Tracked() {
		t.Errorf("untracked %+v", untracked)
	}
	h.getJSON("/v1/parents", &parents)
	if len(parents) != 0 {
		t.Errorf("parents after untracking = %+v", parents)
	}
	decodeResponse(t, h.do(http.MethodDelete, "/v1/parents/"+tracked.ID, h.token, ""), http.StatusNotFound, nil)
}

func TestCreateParentOverHTTP(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	fake := h.withLinear()
	fake.AddProject(fakelinear.Project{ID: "proj-1", SlugID: "89204bfeef75", Name: "Infra"})

	var created store.Parent
	decodeResponse(t, h.do(http.MethodPost, "/v1/parents/create", h.token, `{"title":"Phase 2","project":"89204bfeef75"}`), http.StatusOK, &created)
	if created.Ticket == "" || created.Title != "Phase 2" || !created.Tracked() {
		t.Fatalf("created %+v", created)
	}
	if issue, ok := fake.Issue(created.Ticket); !ok || issue.State != "Backlog" || issue.Project != "proj-1" {
		t.Errorf("filed %+v", issue)
	}
	decodeResponse(t, h.do(http.MethodPost, "/v1/parents/create", h.token, `{"title":"Phase 3"}`), http.StatusBadRequest, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/parents/create", "", `{"title":"Phase 3","project":"89204bfeef75"}`), http.StatusUnauthorized, nil)
}

func TestViewGroupsRowsByParent(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, Config{Dev: true})
	track := func(linearID, ticket, title string, kind store.ParentKind) *store.Parent {
		t.Helper()
		p, err := h.store.TrackParent(ctx, store.Parent{LinearID: linearID, Ticket: ticket, Title: title, Kind: kind})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	untrack := func(p *store.Parent) {
		t.Helper()
		if _, err := h.store.UpdateParent(ctx, p.ID, store.EventParentUntracked, func(p *store.Parent) error {
			p.UntrackedAt = time.Now()
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	under := func(task *store.Task, parentID string) {
		t.Helper()
		if _, err := h.store.UpdateTask(ctx, task.ID, func(t *store.Task) error {
			t.ParentID = parentID
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	old := track("uuid-old", "ENG-100", "Old phase", store.ParentIssue)
	gone := track("uuid-gone", "ENG-200", "Done phase", store.ParentIssue)
	phase := track("uuid-1", "ENG-1", "Phase 1", store.ParentIssue)
	project := track("proj-1", "", "Infra", store.ParentProject)
	untrack(old)
	untrack(gone)

	quiet, quietSess := h.task("quiet")
	if _, err := h.store.UpdateSession(ctx, quietSess.ID, store.EventSessionTurnStarted, func(s *store.Session) error {
		s.TurnState = store.TurnRunning
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	asking, askingSess := h.task("asking")
	h.ask(askingSess.ID, "Tabs or spaces?", "tabs", "spaces")
	leftover, _ := h.task("left over")
	loose, _ := h.task("no parent")
	orphan, _ := h.task("parent row missing")
	under(quiet, phase.ID)
	under(asking, phase.ID)
	under(leftover, old.ID)
	under(orphan, "p-missing")

	var view View
	h.getJSON("/v1/view", &view)
	type group struct {
		parent string
		tasks  []string
	}
	var got []group
	for _, g := range view.Groups {
		name := ""
		if g.Parent != nil {
			name = g.Parent.ID
		}
		got = append(got, group{name, g.Tasks})
	}
	want := []group{
		{phase.ID, []string{asking.ID, quiet.ID}},
		{project.ID, []string{}},
		{old.ID, []string{leftover.ID}},
		{"", []string{loose.ID, orphan.ID}},
	}
	if !slices.EqualFunc(got, want, func(a, b group) bool { return a.parent == b.parent && slices.Equal(a.tasks, b.tasks) }) {
		t.Errorf("groups = %+v\nwant %+v", got, want)
	}
	if len(view.Rows) != 5 {
		t.Errorf("rows = %d, want all 5", len(view.Rows))
	}
	if view.Groups[2].Parent.Tracked() || !view.Groups[0].Parent.Tracked() {
		t.Errorf("tracked flags: %+v", view.Groups)
	}
}
