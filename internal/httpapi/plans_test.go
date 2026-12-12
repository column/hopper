package httpapi

import (
	"context"
	"net/http"
	"testing"

	"github.com/column/hopper/internal/store"
)

func TestPlanLookedMovesTheMarkForwardOnly(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, Config{Dev: true})
	plan, err := h.store.CreatePlanTask(ctx, store.Task{Title: "Widgets", Ticket: "ENG-7"}, "Plan")
	if err != nil {
		t.Fatal(err)
	}
	var detail TaskDetail
	h.getJSON("/v1/tasks/"+plan.ID, &detail)
	if detail.Plan == nil || detail.Plan.LookedSeq != 0 || detail.Plan.Recent == nil {
		t.Fatalf("plan before a look = %+v", detail.Plan)
	}

	var reply struct {
		Moved bool `json:"moved"`
	}
	body := `{"seq":` + itoa(detail.Seq) + `}`
	decodeResponse(t, h.do(http.MethodPost, "/v1/plans/"+plan.ID+"/looked", h.token, body), http.StatusOK, &reply)
	if !reply.Moved {
		t.Error("the first look did not move the mark")
	}
	decodeResponse(t, h.do(http.MethodPost, "/v1/plans/"+plan.ID+"/looked", h.token, body), http.StatusOK, &reply)
	if reply.Moved {
		t.Error("the same look moved it again")
	}
	h.getJSON("/v1/tasks/"+plan.ID, &detail)
	if detail.Plan.LookedSeq == 0 || detail.Plan.LookedAt.IsZero() {
		t.Errorf("plan after a look = %+v", detail.Plan)
	}

	decodeResponse(t, h.do(http.MethodPost, "/v1/plans/"+plan.ID+"/looked", h.token, `{}`), http.StatusBadRequest, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/plans/t-nope/looked", h.token, `{"seq":1}`), http.StatusNotFound, nil)
	task, _ := h.task("a task")
	decodeResponse(t, h.do(http.MethodPost, "/v1/plans/"+task.ID+"/looked", h.token, `{"seq":1}`), http.StatusNotFound, nil)
}
