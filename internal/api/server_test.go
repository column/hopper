package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/client"
	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/harness"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/workflow"
)

type fakeSessions struct {
	store   *store.Store
	mu      sync.Mutex
	hooks   []string
	sends   []string
	hookErr error
	block   string
}

func (f *fakeSessions) StartForTask(ctx context.Context, taskID string) (*store.Session, error) {
	return f.store.CreateSession(ctx, store.Session{TaskID: taskID, Harness: "fake", TmuxName: "tmux-" + taskID})
}

func (f *fakeSessions) Send(_ context.Context, id, msg string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, id+": "+msg)
	return 2, nil
}

func (f *fakeSessions) Hook(_ context.Context, id, event string, payload json.RawMessage) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hooks = append(f.hooks, id+" "+event+" "+string(payload))
	return f.block, f.hookErr
}

// An operator's send goes through the outbox like Ben's messages, so the
// event log shows it queued and delivered, with its own kind.
func TestSendIsQueuedAndDeliveredWithEvents(t *testing.T) {
	ctx := context.Background()
	sock, sessions := startServerWithSessions(t)
	c := client.New(sock)
	st := sessions.store
	task, err := st.CreateTask(ctx, store.Task{Title: "t", Stage: store.StageCoding})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := st.CreateSession(ctx, store.Session{TaskID: task.ID, Role: store.SessionRoleMain, Harness: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateSession(ctx, sess.ID, store.EventSessionStarted, func(s *store.Session) error {
		s.TmuxName, s.NativeID = "tmux-"+s.ID, "n-"+s.ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var sent api.SendResult
	if err := c.Call(ctx, "session.send", map[string]string{"session_id": sess.ID, "text": "say hi"}, &sent); err != nil {
		t.Fatalf("session.send: %v", err)
	}
	if sent.Attempts != 1 {
		t.Errorf("attempts = %d, want 1", sent.Attempts)
	}
	sessions.mu.Lock()
	sends := slices.Clone(sessions.sends)
	sessions.mu.Unlock()
	if want := []string{sess.ID + ": say hi"}; !slices.Equal(sends, want) {
		t.Errorf("sends = %q, want %q", sends, want)
	}
	events, err := st.EventsAfter(ctx, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range events {
		if !strings.HasPrefix(string(e.Type), "message.") {
			continue
		}
		var m store.Message
		if err := json.Unmarshal(e.Payload, &m); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%s %s %s %s %s", e.Type, e.TaskID, m.Role, m.Kind, m.Body))
	}
	want := []string{
		"message.queued " + task.ID + " main send say hi",
		"message.delivered " + task.ID + " main send say hi",
	}
	if !slices.Equal(got, want) {
		t.Errorf("message events %q, want %q", got, want)
	}

	if _, err := st.UpdateSession(ctx, sess.ID, store.EventSessionEnded, func(s *store.Session) error {
		s.EndedAt = time.Now()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var apiErr *api.Error
	err = c.Call(ctx, "session.send", map[string]string{"session_id": sess.ID, "text": "anyone?"}, &sent)
	if !errors.As(err, &apiErr) || apiErr.Code != api.CodeInvalidParams {
		t.Errorf("send to an ended session: got %v, want invalid_params", err)
	}
}

func startServer(t *testing.T) string {
	t.Helper()
	sock, _ := startServerWithSessions(t)
	return sock
}

func startServerWithSessions(t *testing.T) (string, *fakeSessions) {
	t.Helper()
	// macOS caps unix socket paths at 104 bytes, which t.TempDir() can exceed.
	dir, err := os.MkdirTemp("", "hopper")
	if err != nil {
		t.Fatalf("make temp dir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })

	st, err := store.Open(context.Background(), filepath.Join(dir, "hopper.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})

	sock := filepath.Join(dir, "hopper.sock")
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	sessions := &fakeSessions{store: st}
	cfg, err := config.Parse([]byte("repos:\n  hopper: {path: /src/hopper}\n"))
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	flow := workflow.New(workflow.Deps{Store: st, Send: sessions.Send, StartSession: sessions.StartForTask, Config: cfg})
	go func() { served <- api.New(st, sessions, flow).WithStatus(testStatus).Serve(ctx, sock) }()
	outbox := make(chan error, 1)
	go func() { outbox <- flow.RunOutbox(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("serve: %v", err)
		}
		if err := <-outbox; err != nil {
			t.Errorf("outbox: %v", err)
		}
		if _, err := os.Stat(sock); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("socket still exists after shutdown: %v", err)
		}
	})

	deadline := time.Now().Add(2 * time.Second)
	for {
		info, err := os.Stat(sock)
		if err == nil && info.Mode().Perm() == 0o600 {
			return sock, sessions
		}
		if time.Now().After(deadline) {
			t.Fatalf("socket not ready with mode 0600: %v %v", info, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

var testStatus = api.DaemonStatus{Version: "test", PID: 42, DB: "/home/ben/.hopper/hopper.db", Listen: "100.64.0.5:7467"}

func TestDaemonStatus(t *testing.T) {
	var got api.DaemonStatus
	if err := client.New(startServer(t)).Call(context.Background(), "daemon.status", nil, &got); err != nil {
		t.Fatalf("daemon.status: %v", err)
	}
	if got != testStatus {
		t.Errorf("got %+v, want %+v", got, testStatus)
	}
}

func TestTaskCreateThenList(t *testing.T) {
	ctx := context.Background()
	c := client.New(startServer(t))
	dir := t.TempDir()

	var result api.TaskCreated
	if err := c.Call(ctx, "task.create", map[string]string{"title": "hello", "dir": dir}, &result); err != nil {
		t.Fatalf("task.create: %v", err)
	}
	created := result.Task
	if created.ID == "" || created.Title != "hello" || created.Worktree != dir || created.Stage != store.StageCoding {
		t.Errorf("created = %+v", created)
	}
	if result.Session == nil || result.Session.TaskID != created.ID {
		t.Errorf("session = %+v, want one started for %s", result.Session, created.ID)
	}

	var tasks []workflow.TaskView
	if err := c.Call(ctx, "task.list", nil, &tasks); err != nil {
		t.Fatalf("task.list: %v", err)
	}
	if len(tasks) != 1 || tasks[0].ID != created.ID || tasks[0].State != task.NeedsYou || tasks[0].Reason != "idle, nothing asked" {
		t.Errorf("tasks = %+v, want [%s] needing you while idle", tasks, created.ID)
	}
}

func TestTaskNewQueuesATask(t *testing.T) {
	ctx := context.Background()
	c := client.New(startServer(t))

	var queued api.TaskQueued
	params := map[string]string{"title": "Fix it", "ticket": "ENG-1", "repo": "hopper"}
	if err := c.Call(ctx, "task.new", params, &queued); err != nil {
		t.Fatalf("task.new: %v", err)
	}
	q := queued.Task
	if q.ID == "" || q.Stage != store.StageQueued || q.Ticket != "ENG-1" || q.Repo != "hopper" || q.Worktree != "" {
		t.Errorf("queued = %+v", q)
	}
	var sessions []store.Session
	if err := c.Call(ctx, "session.list", map[string]any{"all": true}, &sessions); err != nil {
		t.Fatalf("session.list: %v", err)
	}
	if len(sessions) != 0 {
		t.Errorf("task.new started %d sessions; the start loop starts them", len(sessions))
	}
	var tasks []workflow.TaskView
	if err := c.Call(ctx, "task.list", nil, &tasks); err != nil {
		t.Fatalf("task.list: %v", err)
	}
	if len(tasks) != 1 || tasks[0].State != task.Working || tasks[0].Reason != "Starting" {
		t.Errorf("tasks = %+v, want one working: Starting", tasks)
	}
}

func TestCallErrorsCarryACode(t *testing.T) {
	ctx := context.Background()
	c := client.New(startServer(t))

	tests := []struct {
		name   string
		method string
		params any
		want   api.ErrorCode
	}{
		{"unknown method", "task.explode", nil, api.CodeUnknownMethod},
		{"missing title", "task.create", map[string]string{"dir": t.TempDir()}, api.CodeInvalidParams},
		{"relative dir", "task.create", map[string]string{"title": "x", "dir": "."}, api.CodeInvalidParams},
		{"dir does not exist", "task.create", map[string]string{"title": "x", "dir": "/does/not/exist"}, api.CodeInvalidParams},
		{"bad params", "task.create", []int{1}, api.CodeInvalidParams},
		{"task.new without a title", "task.new", map[string]string{"ticket": "ENG-1", "repo": "hopper"}, api.CodeInvalidParams},
		{"task.new in a repo not configured", "task.new", map[string]string{"title": "x", "repo": "nope"}, api.CodeInvalidParams},
		{"task.new with a bad ticket", "task.new", map[string]string{"title": "x", "ticket": "../x", "repo": "hopper"}, api.CodeInvalidParams},
		{"event without session", "session.event", map[string]string{"event": "Stop"}, api.CodeInvalidParams},
		{"event without name", "session.event", map[string]string{"session_id": "s-1"}, api.CodeInvalidParams},
		{"send without text", "session.send", map[string]string{"session_id": "s-1"}, api.CodeInvalidParams},
		{"event limit too big", "event.list", map[string]int{"limit": 5000}, api.CodeInvalidParams},
		{"newest event limit too big", "event.list", map[string]any{"newest": true, "limit": 5000}, api.CodeInvalidParams},
		{"newest events after a seq", "event.list", map[string]any{"newest": true, "after": 3}, api.CodeInvalidParams},
		{"chat.new in a repo not configured", "chat.new", map[string]string{"repo": "nope"}, api.CodeInvalidParams},
		{"task.promote naming no chat", "task.promote", map[string]string{"title": "x", "parent": "ENG-1"}, api.CodeInvalidParams},
		{"task.promote naming two", "task.promote", map[string]string{"task_id": "t-1", "session_id": "s-1"}, api.CodeInvalidParams},
		{"task.say without a task", "task.say", map[string]string{"text": "hi"}, api.CodeInvalidParams},
		{"task.say to no task", "task.say", map[string]string{"task_id": "t-nope", "text": "hi"}, api.CodeNotFound},
		{"plan.decided naming no plan", "plan.decided", map[string]string{}, api.CodeInvalidParams},
		{"plan.decided of no plan", "plan.decided", map[string]string{"plan": "ENG-404"}, api.CodeInvalidParams},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := c.Call(ctx, tt.method, tt.params, nil)
			var apiErr *api.Error
			if !errors.As(err, &apiErr) {
				t.Fatalf("got %v, want an *api.Error", err)
			}
			if apiErr.Code != tt.want {
				t.Errorf("code = %q (%s), want %q", apiErr.Code, apiErr.Message, tt.want)
			}
		})
	}
}

func TestCallWithNoDaemon(t *testing.T) {
	dir, err := os.MkdirTemp("", "hopper")
	if err != nil {
		t.Fatalf("make temp dir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	c := client.New(filepath.Join(dir, "missing.sock"))
	err = c.Call(context.Background(), "task.list", nil, nil)
	if !errors.Is(err, client.ErrDaemonNotRunning) {
		t.Fatalf("got %v, want ErrDaemonNotRunning", err)
	}
}

func TestSessionMethodsReachTheSessionService(t *testing.T) {
	ctx := context.Background()
	sock, sessions := startServerWithSessions(t)
	c := client.New(sock)

	if err := c.Call(ctx, "session.event", map[string]any{"session_id": "s-1", "event": "Stop", "payload": map[string]bool{"x": true}}, nil); err != nil {
		t.Fatalf("session.event: %v", err)
	}
	sessions.mu.Lock()
	hooks := slices.Clone(sessions.hooks)
	sessions.mu.Unlock()
	if !slices.Equal(hooks, []string{`s-1 Stop {"x":true}`}) {
		t.Errorf("hooks = %q", hooks)
	}

	sessions.mu.Lock()
	sessions.hookErr = harness.ErrUnknownHook
	sessions.mu.Unlock()
	err := c.Call(ctx, "session.event", map[string]string{"session_id": "s-1", "event": "Nope"}, nil)
	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != api.CodeInvalidParams {
		t.Errorf("unknown hook: got %v, want invalid_params", err)
	}
}

func TestEventListPagesTheLog(t *testing.T) {
	ctx := context.Background()
	c := client.New(startServer(t))
	for _, title := range []string{"a", "b"} {
		if err := c.Call(ctx, "task.create", map[string]string{"title": title, "dir": t.TempDir()}, nil); err != nil {
			t.Fatalf("task.create: %v", err)
		}
	}
	var events []store.Event
	if err := c.Call(ctx, "event.list", map[string]int{"after": 1, "limit": 2}, &events); err != nil {
		t.Fatalf("event.list: %v", err)
	}
	if len(events) != 2 || events[0].Seq != 2 || events[0].Type != store.EventSessionCreated || events[1].Type != store.EventTaskCreated {
		t.Errorf("events = %+v, want seq 2 session.created then task.created", events)
	}

	var all []store.Event
	if err := c.Call(ctx, "event.list", map[string]int{"limit": 1000}, &all); err != nil {
		t.Fatalf("event.list: %v", err)
	}
	var newest []store.Event
	if err := c.Call(ctx, "event.list", map[string]any{"newest": true, "limit": 2}, &newest); err != nil {
		t.Fatalf("event.list newest: %v", err)
	}
	if len(all) < 4 || len(newest) != 2 || newest[0].Seq != all[len(all)-2].Seq || newest[1].Seq != all[len(all)-1].Seq {
		t.Errorf("newest = %+v, want the last two of %d, oldest first", newest, len(all))
	}
}

func TestEventListFiltersByTask(t *testing.T) {
	ctx := context.Background()
	c := client.New(startServer(t))
	var ids []string
	for _, title := range []string{"a", "b"} {
		var created api.TaskCreated
		if err := c.Call(ctx, "task.create", map[string]string{"title": title, "dir": t.TempDir()}, &created); err != nil {
			t.Fatalf("task.create: %v", err)
		}
		ids = append(ids, created.Task.ID)
	}
	list := func(params map[string]any) []store.Event {
		t.Helper()
		var events []store.Event
		if err := c.Call(ctx, "event.list", params, &events); err != nil {
			t.Fatalf("event.list %v: %v", params, err)
		}
		return events
	}
	onlyTask := func(name string, events []store.Event, id string) {
		t.Helper()
		if len(events) == 0 {
			t.Fatalf("%s: no events", name)
		}
		for _, e := range events {
			if e.TaskID != id {
				t.Errorf("%s: event %d belongs to %q, want %q", name, e.Seq, e.TaskID, id)
			}
		}
	}

	all := list(map[string]any{"task": ids[0], "limit": 1000})
	onlyTask("after", all, ids[0])
	page := list(map[string]any{"task": ids[0], "after": all[0].Seq, "limit": 1})
	onlyTask("next page", page, ids[0])
	if len(all) < 2 || len(page) != 1 || page[0].Seq != all[1].Seq {
		t.Errorf("page after %d = %+v, want seq %d", all[0].Seq, page, all[1].Seq)
	}
	newest := list(map[string]any{"task": ids[0], "newest": true, "limit": 1})
	onlyTask("newest", newest, ids[0])
	if len(newest) != 1 || newest[0].Seq != all[len(all)-1].Seq {
		t.Errorf("newest = %+v, want seq %d", newest, all[len(all)-1].Seq)
	}

	if got := list(map[string]any{"limit": 1000}); len(got) <= len(all) {
		t.Errorf("no task filter returned %d events, want more than task %s's %d", len(got), ids[0], len(all))
	}

	for _, tt := range []struct {
		name   string
		params map[string]any
		want   api.ErrorCode
	}{
		{"unknown task", map[string]any{"task": "t-nope"}, api.CodeNotFound},
		{"empty task", map[string]any{"task": "", "after": 0}, api.CodeInvalidParams},
		{"blank task", map[string]any{"task": "  ", "newest": true}, api.CodeInvalidParams},
	} {
		err := c.Call(ctx, "event.list", tt.params, nil)
		var apiErr *api.Error
		if !errors.As(err, &apiErr) || apiErr.Code != tt.want {
			t.Errorf("%s: got %v, want %s", tt.name, err, tt.want)
		}
	}
}

func TestRequestAndBriefMethods(t *testing.T) {
	ctx := context.Background()
	sock, sessions := startServerWithSessions(t)
	c := client.New(sock)
	var created api.TaskCreated
	if err := c.Call(ctx, "task.create", map[string]string{"title": "t", "dir": t.TempDir()}, &created); err != nil {
		t.Fatalf("task.create: %v", err)
	}
	sessionID := created.Session.ID
	invalid := func(method string, params any, want string) {
		t.Helper()
		err := c.Call(ctx, method, params, nil)
		var apiErr *api.Error
		if !errors.As(err, &apiErr) || apiErr.Code != api.CodeInvalidParams || !strings.Contains(apiErr.Message, want) {
			t.Errorf("%s: got %v, want invalid_params naming %q", method, err, want)
		}
	}

	seven := []string{"1", "2", "3", "4", "5", "6", "7"}
	invalid("request.ask", map[string]any{"session_id": sessionID, "text": "q?", "options": seven}, "7 options; the limit is 6")
	invalid("request.ask", map[string]any{"session_id": sessionID, "text": strings.Repeat("x", 500), "options": []string{"a", "b"}}, "question is 500 characters; the limit is 400")
	invalid("brief.set", map[string]any{"session_id": sessionID, "status": "s"}, "goal is required")
	invalid("brief.set", map[string]any{"session_id": sessionID, "goal": "g", "todo": []string{"n"}}, "--todo and --done are gone")
	invalid("brief.set", map[string]any{"session_id": sessionID, "goal": "g"}, "--next is required on a ticket")

	var asked store.Request
	params := map[string]any{"session_id": sessionID, "text": "Tabs or spaces?", "options": []string{"Tabs", "Spaces"}}
	if err := c.Call(ctx, "request.ask", params, &asked); err != nil {
		t.Fatalf("request.ask: %v", err)
	}
	var listed []workflow.RequestView
	if err := c.Call(ctx, "request.list", nil, &listed); err != nil {
		t.Fatalf("request.list: %v", err)
	}
	if len(listed) != 1 || listed[0].Title != "Tabs or spaces?" || !slices.Equal(listed[0].Choices, []string{"Tabs", "Spaces"}) {
		t.Errorf("listed = %+v", listed)
	}
	var tasks []workflow.TaskView
	if err := c.Call(ctx, "task.list", nil, &tasks); err != nil || len(tasks) != 1 || tasks[0].Reason != "Tabs or spaces?" {
		t.Errorf("task.list = %+v, %v; want the question as the reason", tasks, err)
	}

	var answered api.AnswerResult
	if err := c.Call(ctx, "request.answer", map[string]any{"request_id": asked.ID, "option": 2, "by": "sess_driver"}, &answered); err != nil {
		t.Fatalf("request.answer: %v", err)
	}
	sessions.mu.Lock()
	sends := slices.Clone(sessions.sends)
	sessions.mu.Unlock()
	if answered.Request.State != store.RequestAnswered || len(sends) != 1 || !strings.HasSuffix(sends[0], ": 2. Spaces") {
		t.Errorf("answered = %+v, sends = %q", answered.Request, sends)
	}
	if !strings.Contains(string(answered.Request.Answer), `"by":"sess_driver"`) {
		t.Errorf("answer = %s; want the agent that answered recorded", answered.Request.Answer)
	}
	invalid("request.answer", map[string]any{"request_id": asked.ID, "option": 1}, "already answered")

	if err := c.Call(ctx, "brief.set", map[string]any{"session_id": sessionID, "goal": "g", "next": "n", "live": "on main"}, nil); err != nil {
		t.Fatalf("brief.set: %v", err)
	}
	var got store.Brief
	if err := c.Call(ctx, "brief.get", map[string]any{"session_id": sessionID}, &got); err != nil || got.Next != "n" || got.Live != "on main" {
		t.Errorf("brief.get = %+v, %v; want next and live", got, err)
	}
	var first, done store.Todo
	if err := c.Call(ctx, "todo.add", map[string]any{"session_id": sessionID, "text": "Ship it"}, &first); err != nil || first.State != store.TodoNotStarted {
		t.Fatalf("todo.add = %+v, %v", first, err)
	}
	if err := c.Call(ctx, "todo.add", map[string]any{"session_id": sessionID, "text": "Wrote it", "state": "done"}, &done); err != nil || done.State != store.TodoDone {
		t.Fatalf("todo.add done = %+v, %v", done, err)
	}
	if err := c.Call(ctx, "todo.start", map[string]any{"session_id": sessionID, "id": first.ID}, nil); err != nil {
		t.Fatalf("todo.start: %v", err)
	}
	invalid("todo.done", map[string]any{"session_id": sessionID, "id": done.ID}, "already done")
	invalid("todo.drop", map[string]any{"session_id": sessionID, "id": first.ID}, "reason is required")
	invalid("todo.add", map[string]any{"session_id": sessionID, "text": "two\nlines"}, "todo is one line")
	var todos []store.Todo
	if err := c.Call(ctx, "todo.list", map[string]any{"session_id": sessionID}, &todos); err != nil || len(todos) != 2 || todos[0].State != store.TodoInProgress {
		t.Errorf("todo.list = %+v, %v", todos, err)
	}
	var b store.Brief
	if err := c.Call(ctx, "brief.get", map[string]string{"session_id": sessionID}, &b); err != nil || b.Goal != "g" || b.TaskID != created.Task.ID ||
		!slices.Equal(b.Todo, []string{"Ship it"}) || !slices.Equal(b.Done, []string{"Wrote it"}) {
		t.Errorf("brief.get = %+v, %v", b, err)
	}

	const block = `{"decision":"block","reason":"rewrite the brief"}`
	sessions.mu.Lock()
	sessions.block = block
	sessions.mu.Unlock()
	var hook api.HookResult
	if err := c.Call(ctx, "session.event", map[string]string{"session_id": sessionID, "event": "Stop"}, &hook); err != nil || hook.Output != block {
		t.Errorf("session.event = %+v, %v; want the block passed through", hook, err)
	}
}

func TestRunRaise(t *testing.T) {
	ctx := context.Background()
	sock := startServer(t)
	c := client.New(sock)
	var created api.TaskCreated
	if err := c.Call(ctx, "task.create", map[string]string{"title": "t", "dir": t.TempDir()}, &created); err != nil {
		t.Fatalf("task.create: %v", err)
	}
	step := map[string]any{"title": "List the pods", "tool": "kubectl", "target": map[string]string{"context": "eks-staging"}, "args": []string{"get", "pods"}}
	params := func(summary string, args ...string) map[string]any {
		s := maps.Clone(step)
		if args != nil {
			s["args"] = args
		}
		return map[string]any{"session_id": created.Session.ID, "site": "laptop", "summary": summary, "steps": []any{s}}
	}

	for _, tt := range []struct {
		params map[string]any
		want   string
	}{
		{params(strings.Repeat("x", 241)), "summary is 241 characters; the limit is 240"},
		{params("r", "get", "pods", "-n", "prod"), `step 1: argument 3 "-n" sets -n (--namespace)`},
		{map[string]any{"site": "laptop"}, "missing session_id"},
	} {
		err := c.Call(ctx, "run.raise", tt.params, nil)
		var apiErr *api.Error
		if !errors.As(err, &apiErr) || apiErr.Code != api.CodeInvalidParams || !strings.Contains(apiErr.Message, tt.want) {
			t.Errorf("run.raise: got %v, want invalid_params naming %q", err, tt.want)
		}
	}

	var raised store.Request
	if err := c.Call(ctx, "run.raise", params("List the pods"), &raised); err != nil {
		t.Fatalf("run.raise: %v", err)
	}
	if raised.Type != store.RequestRun || raised.State != store.RequestOpen {
		t.Errorf("raised = %+v", raised)
	}
	var tasks []workflow.TaskView
	if err := c.Call(ctx, "task.list", nil, &tasks); err != nil || len(tasks) != 1 || tasks[0].State != task.NeedsYou || tasks[0].Reason != "List the pods" {
		t.Errorf("task.list = %+v, %v; want needs you with the run's reason", tasks, err)
	}
}

func TestPlanDecidedListsTheCardsHopperAnsweredForBen(t *testing.T) {
	ctx := context.Background()
	sock, sessions := startServerWithSessions(t)
	st := sessions.store
	plan, err := st.CreateTask(ctx, store.Task{Title: "Widgets", Ticket: "ENG-50", Kind: store.TaskKindPlan, Stage: store.StageImplementing})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.InTx(ctx, func(tx store.Tx) error { return tx.CreatePlan(ctx, plan.ID, "Make widgets", "made") }); err != nil {
		t.Fatal(err)
	}
	answered := time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)
	for _, answer := range []string{`{"option":1,"by":"auto"}`, `{"option":2}`} {
		r, err := st.CreateRequest(ctx, store.Request{
			TaskID: plan.ID, Type: store.RequestQuestion, RaisedBy: store.RaisedByAgent,
			Payload: json.RawMessage(`{"text":"Which cache?","options":["Redis (recommended)","None"]}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.UpdateRequest(ctx, r.ID, store.EventRequestAnswered, func(r *store.Request) error {
			r.State, r.Answer, r.AnsweredAt = store.RequestAnswered, json.RawMessage(answer), answered
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}

	c := client.New(sock)
	var rows []workflow.Decided
	if err := c.Call(ctx, "plan.decided", map[string]any{"plan": "ENG-50", "since": answered.Add(-time.Hour)}, &rows); err != nil {
		t.Fatal(err)
	}
	want := workflow.Decided{At: answered, Ticket: "ENG-50", TaskID: plan.ID, Card: "question", Asked: "Which cache?", Chose: "Redis (recommended)", Link: "/tasks/" + plan.ID}
	if len(rows) != 1 || rows[0].RequestID == "" {
		t.Fatalf("rows = %+v; want hopper's answer alone", rows)
	}
	rows[0].RequestID = ""
	if !rows[0].At.Equal(want.At) {
		t.Errorf("at = %v, want %v", rows[0].At, want.At)
	}
	rows[0].At = want.At
	if rows[0] != want {
		t.Errorf("row = %+v\nwant %+v", rows[0], want)
	}
	if err := c.Call(ctx, "plan.decided", map[string]any{"plan": plan.ID, "since": answered.Add(time.Minute)}, &rows); err != nil || len(rows) != 0 {
		t.Errorf("since after the answer: %+v, %v; want none", rows, err)
	}
}
