package httpapi

import (
	"context"
	"net/http"
	"testing"

	"github.com/column/hopper/internal/store"
)

func TestBenAddsATodoAndTheTaskShowsIt(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	task, err := h.store.CreateTask(context.Background(), store.Task{Title: "t", Stage: store.StageCoding})
	if err != nil {
		t.Fatal(err)
	}
	var added store.Todo
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+task.ID+"/actions/todo", h.token, `{"text":"Also cover chats"}`), http.StatusOK, &added)
	if added.By != store.TodoByBen || added.State != store.TodoNotStarted || added.TaskID != task.ID {
		t.Fatalf("added %+v", added)
	}
	var detail TaskDetail
	h.getJSON("/v1/tasks/"+task.ID, &detail)
	if len(detail.Todos) != 1 || detail.Todos[0].ID != added.ID || detail.Brief == nil || len(detail.Brief.Todo) != 1 {
		t.Errorf("detail todos = %+v, brief = %+v", detail.Todos, detail.Brief)
	}
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+task.ID+"/actions/todo", h.token, `{"text":" "}`), http.StatusBadRequest, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/task_missing/actions/todo", h.token, `{"text":"x"}`), http.StatusNotFound, nil)
}
