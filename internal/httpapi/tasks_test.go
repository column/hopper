package httpapi

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/workflow"
)

func TestViewListsChatsApartAndHidesTheSpare(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, Config{Dev: true})
	task, _ := h.task("a task")
	chat, _, err := h.store.CreateChat(ctx, store.Task{Title: "New chat", Repo: "hopper"}, false)
	if err != nil {
		t.Fatal(err)
	}
	spare, _, err := h.store.CreateChat(ctx, store.Task{Title: "New chat", Repo: "hopper"}, true)
	if err != nil {
		t.Fatal(err)
	}

	var view View
	h.getJSON("/v1/view", &view)
	if !slices.Equal(view.Chats, []string{chat.ID}) {
		t.Errorf("chats = %v, want %s", view.Chats, chat.ID)
	}
	if len(view.Groups) != 1 || !slices.Equal(view.Groups[0].Tasks, []string{task.ID}) {
		t.Errorf("groups = %+v, want the task alone", view.Groups)
	}
	var ids []string
	for _, r := range view.Rows {
		ids = append(ids, r.ID)
		if r.ID == chat.ID && (r.State != "needs you" || r.Reason != "Your turn") {
			t.Errorf("chat row = %s %q", r.State, r.Reason)
		}
	}
	if slices.Contains(ids, spare.ID) || len(ids) != 2 {
		t.Errorf("rows = %v; want the task and the chat, not the spare %s", ids, spare.ID)
	}
}

func TestSayAndPromoteActions(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, Config{Dev: true})
	chat, _, err := h.store.CreateChat(ctx, store.Task{Title: "New chat", Repo: "hopper"}, false)
	if err != nil {
		t.Fatal(err)
	}

	var row Row
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+chat.ID+"/actions/say", h.token, `{"text":"what broke?"}`), http.StatusOK, &row)
	if row.ID != chat.ID {
		t.Errorf("row = %+v", row)
	}
	pending, err := h.store.ListMessages(ctx, store.MessageFilter{TaskID: chat.ID})
	if err != nil || len(pending) != 1 || pending[0].Body != "what broke?" || pending[0].Kind != workflow.MessageSay {
		t.Errorf("messages = %+v, %v", pending, err)
	}
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+chat.ID+"/actions/say", h.token, `{"text":""}`), http.StatusBadRequest, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/t-nope/actions/say", h.token, `{"text":"hi"}`), http.StatusNotFound, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+chat.ID+"/actions/explode", h.token, `{}`), http.StatusNotFound, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+chat.ID+"/actions/say", "", `{"text":"hi"}`), http.StatusUnauthorized, nil)

	task, _ := h.task("a task")
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+task.ID+"/actions/promote", h.token, `{"title":"x","parent":"ENG-1"}`),
		http.StatusBadRequest, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+chat.ID+"/actions/promote", h.token, `{"title":"x"}`), http.StatusBadRequest, nil)
}

func TestQuickTaskOverHTTP(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, Config{Dev: true})
	fake := h.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	parent, err := h.flow.TrackParent(ctx, "ENG-1", "")
	if err != nil {
		t.Fatal(err)
	}

	var row Row
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks", h.token, `{"kind":"task","title":"x","parent":"`+parent.ID+`"}`), http.StatusBadRequest, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks", h.token, `{"kind":"chat"}`), http.StatusBadRequest, nil)
	body := `{"kind":"task","title":"Fix the flake","text":"It fails on linux.","parent":"` + parent.ID + `","repo":"hopper"}`
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks", h.token, body), http.StatusOK, &row)
	if row.Ticket != "ENG-2" || row.Stage != store.StageQueued || row.ParentID != parent.ID {
		t.Errorf("row = %+v", row.Task)
	}
	if fake.State("ENG-2") != "Todo" {
		t.Errorf("ENG-2 is %q", fake.State("ENG-2"))
	}
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks", h.token, `{"kind":"task","title":"x","parent":"ENG-404"}`), http.StatusBadRequest, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks", h.token, `{"kind":"meeting","title":"x"}`), http.StatusBadRequest, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks", h.token, `{"kind":"chat","repo":"nope"}`), http.StatusBadRequest, nil)
	if created := fake.Created(); !slices.Equal(created, []string{"ENG-2"}) {
		t.Errorf("created %v", created)
	}
}
