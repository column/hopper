package httpapi

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

func TestTheLaptopDecidesAGrantOverHTTP(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, Config{Dev: true})
	_, sess := h.task("needs a grant")
	raised, err := h.flow.RaiseGrant(ctx, sess.ID, run.Grant{
		Scope:    run.Scope{Site: run.SiteBastion, Tool: run.ToolKubectl, Context: "eks-staging", Namespace: "api", Verbs: []string{"rollout"}, Kinds: []string{"deployment"}},
		Duration: "30m",
		Reason:   "Restart api",
	})
	if err != nil {
		t.Fatal(err)
	}
	var open []workflow.GrantView
	h.getJSON("/v1/grants/open", &open)
	if len(open) != 1 || open[0].ID != raised.ID || open[0].Grant.Reason != "Restart api" {
		t.Fatalf("open = %+v", open)
	}
	var view View
	h.getJSON("/v1/view", &view)
	if row := view.Rows[0]; slices.Contains(row.Actions, ActionAnswer) {
		t.Errorf("actions = %v; a grant is not answered on the daemon", row.Actions)
	}

	resp := h.do(http.MethodPost, "/v1/grants/"+raised.ID+"/decision", h.token, `{"decision":"approved"}`)
	decodeResponse(t, resp, http.StatusBadRequest, nil)
	var answered store.Request
	resp = h.do(http.MethodPost, "/v1/grants/"+raised.ID+"/decision", h.token,
		`{"decision":"approved","run_grant_id":"grant-abc","expires_at":"2099-01-01T00:00:00Z","max_runs":5}`)
	decodeResponse(t, resp, http.StatusOK, &answered)
	if answered.State != store.RequestAnswered {
		t.Errorf("state = %s", answered.State)
	}
	if sent := h.sent(); len(sent) != 1 || !strings.Contains(sent[0], "grant-abc") {
		t.Errorf("sent %v", sent)
	}
	resp = h.do(http.MethodPost, "/v1/grants/r-nope/decision", h.token, `{"decision":"denied","reason":"no"}`)
	decodeResponse(t, resp, http.StatusNotFound, nil)
	h.getJSON("/v1/grants/open", &open)
	if len(open) != 0 {
		t.Errorf("open after the decision = %+v", open)
	}
}
