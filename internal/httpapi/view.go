package httpapi

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/workflow"
)

type Action string

const (
	ActionAnswer     Action = "answer"
	ActionSkipReview Action = "skip-review"
)

type Row struct {
	workflow.TaskView
	Actions []Action `json:"actions"`
}

// Seq is the last event the snapshot includes; a client streams events after
// it to stay current.
// Groups list every task row's ID once, under its parent; Chats lists the
// chat rows' IDs, in the order of the rows. Spare chats are not shown.
type View struct {
	Seq    int64    `json:"seq"`
	Rows   []Row    `json:"rows"`
	Groups []Group  `json:"groups"`
	Chats  []string `json:"chats"`
}

type TaskDetail struct {
	Seq      int64           `json:"seq"`
	Task     Row             `json:"task"`
	Brief    *store.Brief    `json:"brief"`
	Sessions []store.Session `json:"sessions"`
	Links    []task.Link     `json:"links"`
	Notes    []store.Note    `json:"notes"`
	Docs     []store.Doc     `json:"docs"`
}

var stateOrder = map[task.State]int{task.NeedsYou: 0, task.Working: 1, task.Waiting: 2}

func (srv *Server) view(ctx context.Context, _ *http.Request) (any, error) {
	seq, err := srv.store.LastEventSeq(ctx)
	if err != nil {
		return nil, err
	}
	tasks, err := srv.flow.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return nil, err
	}
	views, err := srv.flow.TaskViews(ctx, tasks)
	if err != nil {
		return nil, err
	}
	rows := make([]Row, 0, len(views))
	for _, v := range views {
		rows = append(rows, rowOf(v))
	}
	slices.SortStableFunc(rows, func(a, b Row) int {
		return cmp.Or(cmp.Compare(stateOrder[a.State], stateOrder[b.State]), a.Since.Compare(b.Since))
	})
	chats := []string{}
	queue := make([]Row, 0, len(rows))
	for _, r := range rows {
		if r.Kind == store.TaskKindChat {
			chats = append(chats, r.ID)
			continue
		}
		queue = append(queue, r)
	}
	groups, err := srv.groups(ctx, queue)
	if err != nil {
		return nil, err
	}
	return View{Seq: seq, Rows: rows, Groups: groups, Chats: chats}, nil
}

func (srv *Server) taskDetail(ctx context.Context, r *http.Request) (any, error) {
	seq, err := srv.store.LastEventSeq(ctx)
	if err != nil {
		return nil, err
	}
	t, err := srv.store.GetTask(ctx, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	row, err := srv.row(ctx, *t)
	if err != nil {
		return nil, err
	}
	b, err := srv.store.GetBrief(ctx, t.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	sessions, err := srv.store.ListSessions(ctx, store.SessionFilter{TaskID: t.ID})
	if err != nil {
		return nil, err
	}
	if sessions == nil {
		sessions = []store.Session{}
	}
	links, err := srv.flow.Links(ctx, *t)
	if err != nil {
		return nil, err
	}
	notes, err := srv.store.ListNotes(ctx, store.NoteFilter{TaskID: t.ID})
	if err != nil {
		return nil, err
	}
	if notes == nil {
		notes = []store.Note{}
	}
	docs, err := srv.store.ListDocs(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	return TaskDetail{Seq: seq, Task: row, Brief: b, Sessions: sessions, Links: links, Notes: notes, Docs: docs}, nil
}

func (srv *Server) row(ctx context.Context, t store.Task) (Row, error) {
	v, err := srv.flow.TaskView(ctx, t)
	if err != nil {
		return Row{}, err
	}
	return rowOf(v), nil
}

func rowOf(v workflow.TaskView) Row {
	actions := []Action{}
	if slices.ContainsFunc(v.Requests, answerable) {
		actions = append(actions, ActionAnswer)
	}
	if reviewSkippable(v) {
		actions = append(actions, ActionSkipReview)
	}
	return Row{TaskView: v, Actions: actions}
}

// reviewSkippable is when workflow.SkipReview takes the task: before the
// coder finishes, or during an agent review.
func reviewSkippable(v workflow.TaskView) bool {
	if v.Kind != store.TaskKindTask || (v.Loop != nil && v.Loop.Phase == store.LoopPhaseBen) {
		return false
	}
	return v.Stage == store.StageQueued || v.Stage == store.StageCoding || (v.Stage == store.StageReview && v.Loop != nil)
}

// A run is approved on the laptop, which composes its commands; the daemon
// refuses to answer one.
func answerable(r workflow.RequestView) bool {
	return r.Type != store.RequestRun
}

func (srv *Server) answer(ctx context.Context, r *http.Request) (any, error) {
	var a request.Answer
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	// Delivery waits for the session's turn to end, and carries on if the
	// caller hangs up, as `hopper answer` does over the socket.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), answerTimeout)
	defer cancel()
	answered, attempts, err := srv.flow.Answer(ctx, r.PathValue("id"), a)
	if err != nil {
		return nil, err
	}
	return api.AnswerResult{Request: answered, Attempts: attempts}, nil
}

// skipReview sends the task's work to Ben without the agent review, or ends
// one in progress.
func (srv *Server) skipReview(ctx context.Context, r *http.Request) (any, error) {
	return srv.flow.SkipReview(ctx, r.PathValue("id"))
}

// snapshotDiff records the task's diff now.
func (srv *Server) snapshotDiff(ctx context.Context, r *http.Request) (any, error) {
	return srv.flow.SnapshotDiff(ctx, r.PathValue("id"))
}
