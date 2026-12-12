package httpapi

import (
	"context"
	"net/http"
	"testing"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/workflow"
)

func TestTheLaptopReportsARunOverHTTP(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, Config{Dev: true})
	_, sess := h.task("needs a run")
	raised, err := h.flow.RaiseRun(ctx, sess.ID, run.Request{
		Site:    run.SiteLaptop,
		Summary: "List clusters",
		Steps: []run.Step{
			{Title: "List the clusters", Tool: run.ToolAWS, Target: run.Target{Profile: "staging", Region: "us-west-2"}, Args: run.Args{"eks", "list-clusters"}},
		},
	})
	if err != nil {
		t.Fatalf("raise run: %v", err)
	}

	var unfinished []workflow.RunView
	h.getJSON("/v1/runs/unfinished", &unfinished)
	if len(unfinished) != 1 || unfinished[0].ID != raised.ID || len(unfinished[0].Steps) != 1 || unfinished[0].Run.Summary != "List clusters" {
		t.Fatalf("unfinished = %+v; want the run with its step and payload", unfinished)
	}
	stepID := unfinished[0].Steps[0].ID

	var st store.Run
	resp := h.do(http.MethodPost, "/v1/runs/"+stepID+"/approval", h.token, `{"state":"approved","by":"auto"}`)
	decodeResponse(t, resp, http.StatusOK, &st)
	if st.State != store.RunApproved {
		t.Errorf("after approval = %+v; want approved", st)
	}
	if req, err := h.store.GetRequest(ctx, raised.ID); err != nil || string(req.Answer) != `{"decision":"approved","by":"auto"}` {
		t.Errorf("the run's answer after an approval by auto = %s, %v; want it answered by auto", req.Answer, err)
	}
	resp = h.do(http.MethodPost, "/v1/runs/"+stepID+"/approval", h.token, `{"state":"approved","summary":"held for the tailnet"}`)
	decodeResponse(t, resp, http.StatusOK, &st)
	if st.State != store.RunApproved || st.Summary != "held for the tailnet" {
		t.Errorf("after a held approval = %+v; want approved with why it waits", st)
	}
	resp = h.do(http.MethodPost, "/v1/runs/"+stepID+"/output", h.token, `{"started_at":"2026-12-09T10:00:00Z","summary":"so far"}`)
	decodeResponse(t, resp, http.StatusOK, &st)
	if st.State != store.RunRunning || st.Summary != "so far" {
		t.Errorf("after output = %+v; want running with the output so far", st)
	}
	var view View
	h.getJSON("/v1/view", &view)
	if row := view.Rows[0]; row.State != task.Waiting || row.Reason != "Run on laptop: List clusters" {
		t.Errorf("row while running = %s %q; want waiting on the run", row.State, row.Reason)
	}

	resp = h.do(http.MethodPost, "/v1/runs/"+stepID+"/result", h.token, `{"state":"running"}`)
	decodeResponse(t, resp, http.StatusBadRequest, nil)
	resp = h.do(http.MethodPost, "/v1/runs/"+stepID+"/result", h.token,
		`{"state":"succeeded","exit_code":0,"started_at":"2026-12-09T10:00:00Z","ended_at":"2026-12-09T10:00:01Z","summary":"{\"clusters\":[\"staging\"]}"}`)
	decodeResponse(t, resp, http.StatusOK, &st)
	if st.State != store.RunSucceeded || st.ExitCode == nil || *st.ExitCode != 0 {
		t.Errorf("after result = %+v; want succeeded with exit 0", st)
	}
	resp = h.do(http.MethodPost, "/v1/runs/run-nope/result", h.token, `{"state":"failed"}`)
	decodeResponse(t, resp, http.StatusNotFound, nil)

	if err := h.flow.DeliverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	if sent := h.sent(); len(sent) != 1 {
		t.Errorf("sent %v; want the result delivered once", sent)
	}
	h.getJSON("/v1/runs/unfinished", &unfinished)
	if len(unfinished) != 0 {
		t.Errorf("unfinished after the result = %+v; want none", unfinished)
	}
}
