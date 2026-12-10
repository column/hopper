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
	ActionClose      Action = "close"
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
	Seq      int64             `json:"seq"`
	Task     Row               `json:"task"`
	Brief    *store.Brief      `json:"brief"`
	Sessions []store.Session   `json:"sessions"`
	Links    []task.Link       `json:"links"`
	Notes    []store.Note      `json:"notes"`
	Docs     []store.Doc       `json:"docs"`
	Threads  []workflow.Thread `json:"threads"`
	PR       *store.PR         `json:"pr"`
	Waits    []store.Wait      `json:"waits"`
	// Questions are Ben's questions to the coder, in the order he asked them.
	Questions []workflow.QuestionView `json:"questions"`
	// CloseState is where closing moves the ticket; empty when it moves
	// nowhere. CloseRemoves says closing removes the worktree hopper made.
	CloseState   string `json:"close_state,omitempty"`
	CloseRemoves bool   `json:"close_removes"`
	// CloseBlocked is why the task or chat cannot be closed by hand now;
	// empty when it can.
	CloseBlocked string `json:"close_blocked,omitempty"`
	// Agents is who holds each role, and its session's state. Harnesses are
	// the ones a role can be switched to.
	Agents    []workflow.AgentView `json:"agents"`
	Harnesses []string             `json:"harnesses"`
	// HadReviewer says the task has had a reviewer session, live or ended.
	HadReviewer bool `json:"had_reviewer"`
	// CritPort is the box port of the task's open Crit review, or 0.
	CritPort int `json:"crit_port,omitempty"`
	// Conversation is a chat's messages from Ben and its agent's replies,
	// oldest first; empty for a task.
	Conversation []workflow.Said `json:"conversation,omitempty"`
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
	all, err := srv.store.ListSessions(ctx, store.SessionFilter{TaskID: t.ID, IncludeEnded: true})
	if err != nil {
		return nil, err
	}
	hadReviewer := slices.ContainsFunc(all, func(s store.Session) bool { return s.Role == store.SessionRoleReview })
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
	agents, err := srv.flow.Agents(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	p, err := srv.store.GetPR(ctx, t.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	waits, err := srv.store.ListWaits(ctx, store.WaitFilter{TaskID: t.ID})
	if err != nil {
		return nil, err
	}
	if waits == nil {
		waits = []store.Wait{}
	}
	threads, err := srv.flow.Threads(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	questions, err := srv.flow.Questions(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	var conversation []workflow.Said
	if t.Kind == store.TaskKindChat {
		if conversation, err = srv.flow.Conversation(ctx, t.ID); err != nil {
			return nil, err
		}
	}
	closeState, closeRemoves := srv.flow.ClosePlan(*t)
	closeBlocked, err := srv.flow.CloseBlocked(ctx, *t)
	if err != nil {
		return nil, err
	}
	return TaskDetail{
		Seq: seq, Task: row, Brief: b, Sessions: sessions, Links: links, Notes: notes, Docs: docs, Threads: threads, PR: p, Waits: waits,
		Questions:  questions,
		CloseState: closeState, CloseRemoves: closeRemoves, CloseBlocked: closeBlocked, Agents: agents, Harnesses: srv.flow.Harnesses(),
		CritPort: srv.flow.CritPort(t.ID), HadReviewer: hadReviewer, Conversation: conversation,
	}, nil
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
	if v.Kind == store.TaskKindTask && v.Stage != store.StageClosed && !v.PROpen {
		actions = append(actions, ActionClose)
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

// Unpushed is the work closing the task by hand would delete with its
// worktree; empty when there is none.
type Unpushed struct {
	Unpushed string `json:"unpushed"`
}

// unpushed is asked when Ben goes to close the task, not with every detail,
// since it runs git status in the worktree.
func (srv *Server) unpushed(ctx context.Context, r *http.Request) (any, error) {
	u, err := srv.flow.Unpushed(ctx, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return Unpushed{Unpushed: u}, nil
}

// closeTask closes the task by hand; the body is workflow.CloseOptions.
func (srv *Server) closeTask(ctx context.Context, r *http.Request) (any, error) {
	var o workflow.CloseOptions
	if err := decodeBody(r, &o); err != nil {
		return nil, err
	}
	// Closing stops sessions and calls Linear; it carries on if the caller
	// hangs up, so a half-done close is not left behind.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), answerTimeout)
	defer cancel()
	return srv.flow.CloseTask(ctx, r.PathValue("id"), o)
}

// closeChat closes a chat by hand; the body, if any, is
// workflow.WorktreeChoice. The close carries on if the caller hangs up.
func (srv *Server) closeChat(ctx context.Context, r *http.Request) (any, error) {
	var c workflow.WorktreeChoice
	if r.ContentLength != 0 {
		if err := decodeBody(r, &c); err != nil {
			return nil, err
		}
	}
	return srv.flow.CloseChat(ctx, r.PathValue("id"), c)
}

// snapshotDiff records the task's diff now.
func (srv *Server) snapshotDiff(ctx context.Context, r *http.Request) (any, error) {
	return srv.flow.SnapshotDiff(ctx, r.PathValue("id"))
}
