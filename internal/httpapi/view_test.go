package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/client"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/workflow"
)

func TestViewPutsNeedsYouFirstWithRequestsAndActions(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, Config{Dev: true})
	working, workingSess := h.task("working")
	if _, err := h.store.UpdateSession(ctx, workingSess.ID, store.EventSessionTurnStarted, func(s *store.Session) error {
		s.TurnState = store.TurnRunning
		return nil
	}); err != nil {
		t.Fatalf("start turn: %v", err)
	}
	asking, askingSess := h.task("asking")
	question := h.ask(askingSess.ID, "Tabs or spaces?", "tabs", "spaces")

	var view View
	h.getJSON("/v1/view", &view)
	last, err := h.store.LastEventSeq(ctx)
	if err != nil {
		t.Fatalf("last seq: %v", err)
	}
	if view.Seq != last {
		t.Errorf("view seq = %d, want the last event %d", view.Seq, last)
	}
	if len(view.Rows) != 2 {
		t.Fatalf("rows = %+v, want 2", view.Rows)
	}
	first, second := view.Rows[0], view.Rows[1]
	if first.ID != asking.ID || first.State != task.NeedsYou || first.Reason != "Tabs or spaces?" {
		t.Errorf("first row = %s %q %q, want %s needing you for the question", first.ID, first.State, first.Reason, asking.ID)
	}
	if !first.Since.Equal(question.CreatedAt) {
		t.Errorf("first row since %s, want the question's %s", first.Since, question.CreatedAt)
	}
	if len(first.Requests) != 1 || first.Requests[0].ID != question.ID || !slices.Equal(first.Requests[0].Choices, []string{"tabs", "spaces"}) {
		t.Errorf("first row requests = %+v, want the question with its choices", first.Requests)
	}
	if !slices.Equal(first.Actions, []Action{ActionAnswer, ActionSkipReview, ActionClose}) {
		t.Errorf("first row actions = %v, want answer, skip-review and close", first.Actions)
	}
	if second.ID != working.ID || second.State != task.Working || !slices.Equal(second.Actions, []Action{ActionSkipReview, ActionClose}) || second.Requests == nil {
		t.Errorf("second row = %+v, want %s working with no requests, skip-review and close", second, working.ID)
	}
}

func TestARunAloneOffersNoAnswer(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	tk, sess := h.task("needs a run")
	_, err := h.flow.RaiseRun(context.Background(), sess.ID, run.Request{
		Site:    run.SiteBastion,
		Summary: "Restart the staging deployment",
		Steps: []run.Step{
			{Title: "Restart the API", Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging", Namespace: "api"}, Args: run.Args{"rollout", "restart", "deployment/api"}},
		},
	})
	if err != nil {
		t.Fatalf("raise run: %v", err)
	}

	var view View
	h.getJSON("/v1/view", &view)
	if len(view.Rows) != 1 || view.Rows[0].ID != tk.ID {
		t.Fatalf("rows = %+v, want the one task", view.Rows)
	}
	row := view.Rows[0]
	if row.State != task.NeedsYou || len(row.Requests) != 1 || slices.Contains(row.Actions, ActionAnswer) {
		t.Errorf("row = %s with %d requests and actions %v, want needs you, the run, and no answer", row.State, len(row.Requests), row.Actions)
	}
}

func TestTaskDetail(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, Config{Dev: true})
	tk, sess := h.task("detail")
	question := h.ask(sess.ID, "Ship it?", "yes", "no")
	if _, err := h.flow.SetBrief(ctx, sess.ID, brief.Fields{Goal: "ship the API", Status: "tests pass"}); err != nil {
		t.Fatalf("set brief: %v", err)
	}

	var detail TaskDetail
	h.getJSON("/v1/tasks/"+tk.ID, &detail)
	if detail.Task.ID != tk.ID || detail.Task.State != task.NeedsYou {
		t.Errorf("task = %+v", detail.Task)
	}
	if detail.Brief == nil || detail.Brief.Goal != "ship the API" {
		t.Errorf("brief = %+v, want the goal", detail.Brief)
	}
	if len(detail.Task.Requests) != 1 || detail.Task.Requests[0].ID != question.ID {
		t.Errorf("requests = %+v, want the question", detail.Task.Requests)
	}
	if len(detail.Sessions) != 1 || detail.Sessions[0].ID != sess.ID {
		t.Errorf("sessions = %+v, want %s", detail.Sessions, sess.ID)
	}

	if detail.Notes == nil || len(detail.Notes) != 0 {
		t.Errorf("notes = %#v, want an empty list", detail.Notes)
	}
	err := h.store.InTx(ctx, func(tx store.Tx) error {
		_, _, err := tx.CreateNote(ctx, store.Note{TaskID: tk.ID, Source: store.NoteLinear, ExternalID: "c-1", Author: "Alice", Body: "use v2", URL: "https://linear.app/c-1"})
		return err
	})
	if err != nil {
		t.Fatalf("create note: %v", err)
	}
	h.getJSON("/v1/tasks/"+tk.ID, &detail)
	if len(detail.Notes) != 1 || detail.Notes[0].Body != "use v2" || detail.Notes[0].URL != "https://linear.app/c-1" {
		t.Errorf("notes = %+v, want Alice's note", detail.Notes)
	}

	bare, _ := h.task("no brief")
	var noBrief TaskDetail
	h.getJSON("/v1/tasks/"+bare.ID, &noBrief)
	if noBrief.Brief != nil {
		t.Errorf("brief = %+v for a task that has none, want null", noBrief.Brief)
	}
	if len(noBrief.Notes) != 0 {
		t.Errorf("notes = %+v for another task, want none", noBrief.Notes)
	}

	var apiErr api.Error
	decodeResponse(t, h.do(http.MethodGet, "/v1/tasks/t-missing", h.token, ""), http.StatusNotFound, &apiErr)
	if apiErr.Code != api.CodeNotFound {
		t.Errorf("code = %q, want not_found", apiErr.Code)
	}
}

func TestAnswerDeliversExactlyAsTheSocketDoes(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, Config{Dev: true})
	_, sess := h.task("asking")
	overSocket := h.ask(sess.ID, "Which way?", "left", "right")
	overHTTP := h.ask(sess.ID, "Which way?", "left", "right")
	sock := h.serveSocket(t)

	var socketResult api.AnswerResult
	if err := client.New(sock).Call(ctx, "request.answer", map[string]any{"request_id": overSocket.ID, "option": 2}, &socketResult); err != nil {
		t.Fatalf("answer over the socket: %v", err)
	}
	var httpResult api.AnswerResult
	resp := h.do(http.MethodPost, "/v1/requests/"+overHTTP.ID+"/answer", h.token, `{"option":2}`)
	decodeResponse(t, resp, http.StatusOK, &httpResult)

	sends := h.sent()
	if len(sends) != 2 {
		t.Fatalf("sends = %q, want one per answer", sends)
	}
	if strings.ReplaceAll(sends[0], overSocket.ID, "<id>") != strings.ReplaceAll(sends[1], overHTTP.ID, "<id>") {
		t.Errorf("the HTTP answer sent\n%s\nbut the socket answer sent\n%s", sends[1], sends[0])
	}
	if !strings.HasPrefix(sends[1], sess.ID+": ") || !strings.Contains(sends[1], "2. right") {
		t.Errorf("send = %q, want option 2 delivered to %s", sends[1], sess.ID)
	}
	if httpResult.Request.State != store.RequestAnswered || httpResult.Attempts != socketResult.Attempts {
		t.Errorf("result = %+v, want answered after %d attempt(s)", httpResult, socketResult.Attempts)
	}
}

func TestAnswerRefusals(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	_, sess := h.task("asking")
	q := h.ask(sess.ID, "Which way?", "left", "right")
	tests := []struct {
		name       string
		id, body   string
		wantStatus int
	}{
		{"an option that does not exist", q.ID, `{"option":3}`, http.StatusBadRequest},
		{"an unknown field", q.ID, `{"opton":1}`, http.StatusBadRequest},
		{"not JSON", q.ID, `option 1`, http.StatusBadRequest},
		{"an unknown request", "r-missing", `{"option":1}`, http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decodeResponse(t, h.do(http.MethodPost, "/v1/requests/"+tt.id+"/answer", h.token, tt.body), tt.wantStatus, nil)
		})
	}
	if sends := h.sent(); len(sends) != 0 {
		t.Errorf("sends = %q, want none", sends)
	}
	got, err := h.store.GetRequest(context.Background(), q.ID)
	if err != nil || got.State != store.RequestOpen {
		t.Errorf("request = %+v, %v; want it still open", got, err)
	}
}

type unusedSessions struct{}

func (unusedSessions) StartForTask(context.Context, string) (*store.Session, error) {
	panic("not used")
}

func (unusedSessions) Send(context.Context, string, string) (int, error) {
	panic("not used")
}

func (unusedSessions) Hook(context.Context, string, string, json.RawMessage) (string, error) {
	panic("not used")
}

// serveSocket serves the unix socket API over the harness's store and workflow,
// so a test can compare it with the HTTP API.
func (h *harness) serveSocket(t *testing.T) string {
	t.Helper()
	// macOS caps unix socket paths at 104 bytes, which t.TempDir() can exceed.
	dir, err := os.MkdirTemp("", "hopper")
	if err != nil {
		t.Fatalf("make temp dir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "hopper.sock")
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- api.New(h.store, unusedSessions{}, h.flow).Serve(ctx, sock) }()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("serve socket: %v", err)
		}
	})
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(sock); err == nil {
			return sock
		}
	}
	t.Fatal("socket did not appear")
	return ""
}

func TestSkipReview(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	task, _ := h.task("skipping")
	path := "/v1/tasks/" + task.ID + "/actions/skip-review"

	var l store.Loop
	decodeResponse(t, h.do(http.MethodPost, path, h.token, ""), http.StatusOK, &l)
	if l.Phase != store.LoopPhaseBen || l.WaitingOn != store.WaitingOnCoder {
		t.Errorf("loop = %+v, want Ben's review marked for when the coder finishes", l)
	}
	var detail TaskDetail
	h.getJSON("/v1/tasks/"+task.ID, &detail)
	if slices.Contains(detail.Task.Actions, ActionSkipReview) || detail.Task.Loop == nil || detail.Task.Loop.Phase != store.LoopPhaseBen {
		t.Errorf("after skipping, actions = %v and loop = %+v, want no skip-review and Ben's phase", detail.Task.Actions, detail.Task.Loop)
	}
	decodeResponse(t, h.do(http.MethodPost, path, h.token, ""), http.StatusBadRequest, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/t-missing/actions/skip-review", h.token, ""), http.StatusNotFound, nil)
	decodeResponse(t, h.do(http.MethodPost, path, "", ""), http.StatusUnauthorized, nil)
}

func TestCloseTask(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	tk, sess := h.task("closing")
	question := h.ask(sess.ID, "Tabs or spaces?", "tabs", "spaces")
	path := "/v1/tasks/" + tk.ID + "/actions/close"

	var u Unpushed
	h.getJSON("/v1/tasks/"+tk.ID+"/unpushed", &u)
	if u.Unpushed != "" {
		t.Errorf("unpushed = %q for a task with no worktree", u.Unpushed)
	}
	decodeResponse(t, h.do(http.MethodGet, "/v1/tasks/t-missing/unpushed", h.token, ""), http.StatusNotFound, nil)
	decodeResponse(t, h.do(http.MethodPost, path, h.token, `{"keep_worktree":true,"force":true}`), http.StatusBadRequest, nil)
	var closed store.Task
	decodeResponse(t, h.do(http.MethodPost, path, h.token, `{"keep_worktree":true,"no_linear":true}`), http.StatusOK, &closed)
	if closed.Stage != store.StageClosed || !slices.Equal(h.stopped, []string{tk.ID}) {
		t.Errorf("closed = %+v, stopped %v", closed, h.stopped)
	}
	if got, err := h.store.GetRequest(context.Background(), question.ID); err != nil || got.State != store.RequestCancelled {
		t.Errorf("question = %+v, %v; want cancelled", got, err)
	}
	var detail TaskDetail
	h.getJSON("/v1/tasks/"+tk.ID, &detail)
	if len(detail.Task.Actions) != 0 {
		t.Errorf("a closed task offers %v", detail.Task.Actions)
	}
	decodeResponse(t, h.do(http.MethodPost, path, h.token, `{}`), http.StatusBadRequest, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/t-missing/actions/close", h.token, `{}`), http.StatusNotFound, nil)
	decodeResponse(t, h.do(http.MethodPost, path, "", `{}`), http.StatusUnauthorized, nil)
}

func TestCloseWaitsForAnUnfinishedRun(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	tk, sess := h.task("needs a run")
	if _, err := h.flow.RaiseRun(context.Background(), sess.ID, run.Request{
		Site:    run.SiteBastion,
		Summary: "Restart the staging deployment",
		Steps: []run.Step{
			{Title: "Restart the API", Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging", Namespace: "api"}, Args: run.Args{"rollout", "restart", "deployment/api"}},
		},
	}); err != nil {
		t.Fatalf("raise run: %v", err)
	}
	var detail TaskDetail
	h.getJSON("/v1/tasks/"+tk.ID, &detail)
	if !strings.Contains(detail.CloseBlocked, "steps not finished") {
		t.Errorf("close_blocked = %q, want the unfinished run", detail.CloseBlocked)
	}
	var refused api.Error
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+tk.ID+"/actions/close", h.token, `{}`), http.StatusBadRequest, &refused)
	if refused.Message != detail.CloseBlocked {
		t.Errorf("the close was refused with %q, but the page shows %q", refused.Message, detail.CloseBlocked)
	}
	if got, err := h.store.GetTask(context.Background(), tk.ID); err != nil || got.Stage == store.StageClosed || len(h.stopped) != 0 {
		t.Errorf("task = %+v, %v, stopped %v; want it left open", got, err, h.stopped)
	}
}

func TestTaskDetailListsLinks(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	task, sess := h.task("linking")
	var empty map[string]json.RawMessage
	h.getJSON("/v1/tasks/"+task.ID, &empty)
	if string(empty["links"]) != "[]" {
		t.Errorf("links with none = %s, want []", empty["links"])
	}
	if _, err := h.flow.SetLink(context.Background(), sess.ID, "http://localhost:5173/", "Page"); err != nil {
		t.Fatal(err)
	}
	var d TaskDetail
	h.getJSON("/v1/tasks/"+task.ID, &d)
	if len(d.Links) != 1 || d.Links[0].Text != "Page" || d.Links[0].URL != "http://localhost:5173/" {
		t.Errorf("links = %+v", d.Links)
	}
}

func TestReviewSkippableMatchesSkipReview(t *testing.T) {
	agent := &store.Loop{Phase: store.LoopPhaseAgent, WaitingOn: store.WaitingOnReviewer}
	ben := &store.Loop{Phase: store.LoopPhaseBen, WaitingOn: store.WaitingOnBen}
	tests := []struct {
		name  string
		kind  store.TaskKind
		stage store.Stage
		loop  *store.Loop
		want  bool
	}{
		{"queued", store.TaskKindTask, store.StageQueued, nil, true},
		{"coding", store.TaskKindTask, store.StageCoding, nil, true},
		{"agent review", store.TaskKindTask, store.StageReview, agent, true},
		{"review without a loop", store.TaskKindTask, store.StageReview, nil, false},
		{"already Ben's", store.TaskKindTask, store.StageReview, ben, false},
		{"skipped while coding", store.TaskKindTask, store.StageCoding, &store.Loop{Phase: store.LoopPhaseBen, WaitingOn: store.WaitingOnCoder}, false},
		{"landing", store.TaskKindTask, store.StageLanding, ben, false},
		{"chat", store.TaskKindChat, store.StageCoding, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := workflow.TaskView{Task: store.Task{Kind: tt.kind, Stage: tt.stage}, Loop: tt.loop}
			if got := reviewSkippable(v); got != tt.want {
				t.Errorf("reviewSkippable = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestTaskDetailSaysWhetherTheTaskHadAReviewer(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, Config{Dev: true})
	tk, _ := h.task("reviewed")
	var detail TaskDetail
	h.getJSON("/v1/tasks/"+tk.ID, &detail)
	if detail.HadReviewer {
		t.Error("had_reviewer is true for a task with only a coder")
	}

	rev, err := h.store.CreateSession(ctx, store.Session{TaskID: tk.ID, Role: store.SessionRoleReview, Harness: "fake"})
	if err != nil {
		t.Fatalf("create reviewer: %v", err)
	}
	h.getJSON("/v1/tasks/"+tk.ID, &detail)
	if !detail.HadReviewer {
		t.Error("had_reviewer is false with a live reviewer")
	}

	if _, err := h.store.UpdateSession(ctx, rev.ID, store.EventSessionEnded, func(s *store.Session) error {
		s.EndedAt = time.Now()
		return nil
	}); err != nil {
		t.Fatalf("end reviewer: %v", err)
	}
	h.getJSON("/v1/tasks/"+tk.ID, &detail)
	if !detail.HadReviewer || len(detail.Sessions) != 1 {
		t.Errorf("had_reviewer = %v with sessions %+v, want true and only the coder live", detail.HadReviewer, detail.Sessions)
	}
}
