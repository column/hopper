package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/column/hopper/internal/crit"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

type fakeCritic struct {
	opened []string
	err    error
}

func (f *fakeCritic) Open(_ context.Context, taskID, key, dir, base string) (crit.Session, error) {
	f.opened = append(f.opened, taskID+" "+key+" "+dir+" "+base)
	return crit.Session{ID: "s1", Port: 45123}, f.err
}

// TestBenOpensATasksReviewInCrit: crit serves the open review card's diff
// from the task's worktree against origin's head, and the task's detail
// names the port so hopper up forwards it.
func TestBenOpensATasksReviewInCrit(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, Config{Dev: true})
	o := gitorigin.New(t)
	task, err := h.store.CreateTask(ctx, store.Task{Title: "reviewed", Stage: store.StageReview, Worktree: o.Clone})
	if err != nil {
		t.Fatal(err)
	}

	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+task.ID+"/crit", h.token, ""), http.StatusServiceUnavailable, nil)
	critic := &fakeCritic{}
	h.srv.WithCrit(critic)
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+task.ID+"/crit", h.token, ""), http.StatusBadRequest, nil)

	card, err := h.store.CreateRequest(ctx, store.Request{
		TaskID: task.ID, Type: store.RequestReview, Payload: json.RawMessage(`{"summary":"s"}`), RaisedBy: store.RaisedByDaemon,
	})
	if err != nil {
		t.Fatal(err)
	}
	var got CritReview
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+task.ID+"/crit", h.token, ""), http.StatusOK, &got)
	if got != (CritReview{Port: 45123, Session: "s1", Card: card.ID}) {
		t.Errorf("review = %+v", got)
	}
	if len(critic.opened) != 1 || critic.opened[0] != task.ID+" "+card.ID+" "+o.Clone+" "+o.Head(o.Clone, "origin/HEAD") {
		t.Errorf("opened %q, want the card's worktree against origin's head", critic.opened)
	}
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+task.ID+"/crit", "", ""), http.StatusUnauthorized, nil)

	critic.err = crit.ErrNotInstalled
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+task.ID+"/crit", h.token, ""), http.StatusServiceUnavailable, nil)
}
