package httpapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/workflow"
)

type Action string

const (
	ActionAnswer Action = "answer"
	ActionClose  Action = "close"
)

type Row struct {
	workflow.TaskView
	Actions []Action `json:"actions"`
}

// Seq is the last event the snapshot includes; a client streams events after
// it to stay current.
// Groups list every task row's ID once, under its parent; Chats lists the
// chat rows' IDs, in the order of the rows. Spare chats are not shown.
// Laters are the tickets waiting in Backlog for their time, soonest first.
// Plans are the plans home lists; their tickets' rows are in Rows too.
type View struct {
	Seq    int64                  `json:"seq"`
	Rows   []Row                  `json:"rows"`
	Groups []Group                `json:"groups"`
	Chats  []string               `json:"chats"`
	Laters []store.Later          `json:"laters"`
	Plans  []workflow.PlanSummary `json:"plans"`
}

type TaskDetail struct {
	Seq      int64             `json:"seq"`
	Task     Row               `json:"task"`
	Brief    *store.Brief      `json:"brief"`
	Todos    []store.Todo      `json:"todos"`
	Sessions []store.Session   `json:"sessions"`
	Links    []task.Link       `json:"links"`
	Clips    []task.Clip       `json:"clips"`
	Notes    []store.Note      `json:"notes"`
	Docs     []store.Doc       `json:"docs"`
	Threads  []workflow.Thread `json:"threads"`
	PR       *store.PR         `json:"pr"`
	Waits    []store.Wait      `json:"waits"`
	// CloseState is where closing moves the ticket; empty when it moves
	// nowhere. CloseRemoves says closing removes the worktree hopper made.
	CloseState   string `json:"close_state,omitempty"`
	CloseRemoves bool   `json:"close_removes"`
	// CloseBlocked is why the task or chat cannot be closed by hand now;
	// empty when it can.
	CloseBlocked string `json:"close_blocked,omitempty"`
	// Agents is who holds each role, and its session's state. Harnesses are
	// the ones a role can be switched to, and Models the models each lists.
	Agents    []workflow.AgentView `json:"agents"`
	Harnesses []string             `json:"harnesses"`
	Models    config.Models        `json:"models,omitempty"`
	// HadReviewer says the task has had a reviewer session, live or ended.
	HadReviewer bool `json:"had_reviewer"`
	// CritPort is the box port of the task's open Crit review, or 0.
	CritPort int `json:"crit_port,omitempty"`
	// Conversation is a chat's or a plan's messages from Ben and its agent's replies,
	// oldest first; empty for a task.
	Conversation []workflow.Said `json:"conversation,omitempty"`
	// Plan is a plan's doc, changelog and tickets; nil for a task or chat.
	Plan *workflow.PlanView `json:"plan,omitempty"`
	// ParentPlan is the plan a ticket's task belongs to, open or ended.
	ParentPlan *workflow.PlanRef `json:"parent_plan,omitempty"`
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
	laters, err := srv.flow.ListLaters(ctx)
	if err != nil {
		return nil, err
	}
	plans, err := srv.flow.PlanSummaries(ctx, views)
	if err != nil {
		return nil, err
	}
	return View{Seq: seq, Rows: rows, Groups: groups, Chats: chats, Laters: laters, Plans: plans}, nil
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
	clips, err := srv.flow.Clips(ctx, t.ID)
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
	todos, err := srv.flow.ListTodos(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	var conversation []workflow.Said
	if t.Kind == store.TaskKindChat || t.Kind == store.TaskKindPlan {
		if conversation, err = srv.flow.Conversation(ctx, *t); err != nil {
			return nil, err
		}
	}
	var planView *workflow.PlanView
	if t.Kind == store.TaskKindPlan {
		if planView, err = srv.flow.PlanView(ctx, *t); err != nil {
			return nil, err
		}
	}
	parentPlan, err := srv.flow.ParentPlan(ctx, *t)
	if err != nil {
		return nil, err
	}
	closeState, closeRemoves := srv.flow.ClosePlan(*t)
	closeBlocked, err := srv.flow.CloseBlocked(ctx, *t)
	if err != nil {
		return nil, err
	}
	return TaskDetail{
		Seq: seq, Task: row, Brief: b, Todos: todos, Sessions: sessions, Links: links, Clips: clips, Notes: notes, Docs: docs, Threads: threads, PR: p, Waits: waits,
		CloseState: closeState, CloseRemoves: closeRemoves, CloseBlocked: closeBlocked, Agents: agents, Harnesses: srv.flow.Harnesses(), Models: srv.flow.Models(ctx),
		CritPort: srv.flow.CritPort(t.ID), HadReviewer: hadReviewer, Conversation: conversation, Plan: planView,
		ParentPlan: parentPlan,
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
	if (v.Kind == store.TaskKindTask || v.Kind == store.TaskKindPlan) && v.Stage != store.StageClosed && !v.PROpen {
		actions = append(actions, ActionClose)
	}
	return Row{TaskView: v, Actions: actions}
}

// A run is approved on the laptop, which composes its commands, and a grant
// on the laptop, which keeps it; the daemon refuses to answer either.
func answerable(r workflow.RequestView) bool {
	return r.Type != store.RequestRun && r.Type != store.RequestRunGrant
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

// setSetting changes one of the task's settings; the body is
// {"setting": "...", "on": true}.
func (srv *Server) setSetting(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		Setting string `json:"setting"`
		On      *bool  `json:"on"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	if body.On == nil {
		return nil, &api.Error{Code: api.CodeInvalidParams, Message: "invalid request body: missing on"}
	}
	setting, err := task.ParseSetting(body.Setting)
	if err != nil {
		return nil, &api.Error{Code: api.CodeInvalidParams, Message: err.Error()}
	}
	return srv.flow.SetSetting(ctx, workflow.SettingChange{TaskID: r.PathValue("id"), Setting: setting, On: *body.On})
}

// configSettings lists every setting of the daemon's config file.
func (srv *Server) configSettings(ctx context.Context, _ *http.Request) (any, error) {
	return srv.flow.ConfigSettings(ctx)
}

// setConfigSetting saves one setting of the config file; the body is
// {"path": ["review", "auto"], "value": false}. It answers with every setting.
func (srv *Server) setConfigSetting(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		Path  []string        `json:"path"`
		Value json.RawMessage `json:"value"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	if len(body.Path) == 0 || len(body.Value) == 0 {
		return nil, &api.Error{Code: api.CodeInvalidParams, Message: "invalid request body: needs path and value"}
	}
	return srv.flow.SetConfigSetting(ctx, body.Path, body.Value)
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

// setDocHidden is Ben hiding a doc from the page, or showing it again.
func (srv *Server) setDocHidden(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		Hidden *bool `json:"hidden"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	if body.Hidden == nil {
		return nil, &api.Error{Code: api.CodeInvalidParams, Message: "invalid request body: missing hidden"}
	}
	return srv.flow.SetDocHidden(ctx, r.PathValue("id"), *body.Hidden)
}

// removeClip is Ben removing a clip an agent left on the task.
func (srv *Server) removeClip(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		Label string `json:"label"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	if body.Label == "" {
		return nil, &api.Error{Code: api.CodeInvalidParams, Message: "invalid request body: missing label"}
	}
	return struct{}{}, srv.flow.RemoveTaskClip(ctx, r.PathValue("id"), body.Label)
}

// settlePRComments is Ben sending the task's new PR comments to the coder, or
// dismissing them.
func (srv *Server) settlePRComments(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		Send *bool `json:"send"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	if body.Send == nil {
		return nil, &api.Error{Code: api.CodeInvalidParams, Message: "invalid request body: missing send"}
	}
	n, err := srv.flow.SettlePRComments(ctx, r.PathValue("id"), *body.Send)
	if err != nil {
		return nil, err
	}
	return map[string]int{"settled": n}, nil
}

// removeLink is Ben removing a link an agent added to the task.
func (srv *Server) removeLink(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		URL string `json:"url"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	if body.URL == "" {
		return nil, &api.Error{Code: api.CodeInvalidParams, Message: "invalid request body: missing url"}
	}
	return struct{}{}, srv.flow.RemoveTaskLink(ctx, r.PathValue("id"), body.URL)
}
