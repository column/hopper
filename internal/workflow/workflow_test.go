package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
)

type harness struct {
	t       *testing.T
	ctx     context.Context
	store   *store.Store
	flow    *Service
	task    *store.Task
	sess    *store.Session
	sent    []string
	sendErr error
	// failedAttempts is what a failed send reports trying.
	failedAttempts int
	// duringSend runs inside the send, before it returns.
	duringSend func()
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "hopper.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	h := &harness{t: t, ctx: ctx, store: st}
	h.flow = New(Deps{
		Store: st,
		Send: func(_ context.Context, id, msg string) (int, error) {
			if h.duringSend != nil {
				h.duringSend()
			}
			if h.sendErr != nil {
				return h.failedAttempts, h.sendErr
			}
			h.sent = append(h.sent, id+": "+msg)
			return 1, nil
		},
		Now: func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) },
	})
	h.task, err = st.CreateTask(ctx, store.Task{Title: "t", Stage: store.StageCoding})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	h.sess = h.newSession(store.SessionRoleMain)
	return h
}

func (h *harness) newSession(role store.SessionRole) *store.Session {
	h.t.Helper()
	sess, err := h.store.CreateSession(h.ctx, store.Session{TaskID: h.task.ID, Role: role, Harness: "fake"})
	if err != nil {
		h.t.Fatalf("create session: %v", err)
	}
	return sess
}

func (h *harness) startTurn(id string) {
	h.t.Helper()
	_, err := h.store.UpdateSession(h.ctx, id, store.EventSessionTurnStarted, func(s *store.Session) error {
		s.Turn++
		s.TurnState = store.TurnRunning
		return nil
	})
	if err != nil {
		h.t.Fatalf("start turn: %v", err)
	}
}

func (h *harness) beforeTurnEnd() string {
	h.t.Helper()
	block, err := h.flow.BeforeTurnEnd(h.ctx, h.sess.ID)
	if err != nil {
		h.t.Fatalf("before turn end: %v", err)
	}
	return block
}

func (h *harness) brief() *store.Brief {
	h.t.Helper()
	b, err := h.store.GetBrief(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatalf("get brief: %v", err)
	}
	return b
}

func (h *harness) open() []store.Request {
	h.t.Helper()
	open, err := h.store.ListRequests(h.ctx, store.RequestFilter{TaskID: h.task.ID})
	if err != nil {
		h.t.Fatalf("list requests: %v", err)
	}
	return open
}

// setBrief writes the brief's goal and status, and adds f's Todo and Done
// lists as todos, the way an agent keeps them.
func (h *harness) setBrief(f brief.Fields) {
	h.t.Helper()
	todo, done := f.Todo, f.Done
	f.Todo, f.Done = nil, nil
	if f.Next == "" {
		f.Next = "the next step"
	}
	if _, err := h.flow.SetBrief(h.ctx, h.sess.ID, f); err != nil {
		h.t.Fatalf("set brief: %v", err)
	}
	for _, text := range done {
		if _, err := h.flow.AddTodo(h.ctx, h.sess.ID, text, store.TodoDone); err != nil {
			h.t.Fatalf("add todo: %v", err)
		}
	}
	for _, text := range todo {
		if _, err := h.flow.AddTodo(h.ctx, h.sess.ID, text, ""); err != nil {
			h.t.Fatalf("add todo: %v", err)
		}
	}
}

func TestTurnEndIsBlockedOnceWithoutABriefThenMarkedStale(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.startTurn(h.sess.ID)

	block := h.beforeTurnEnd()
	if !strings.Contains(block, "hopper brief set --goal '<one to three sentences: what this changes and why>' --next '<the next step>'\n\nThen bring the todos up to date") {
		t.Errorf("first miss should block with the command; got %q", block)
	}
	if block := h.beforeTurnEnd(); block != "" {
		t.Errorf("second miss in the same turn blocked again: %q", block)
	}
	if !h.brief().Stale {
		t.Error("brief not marked stale after the second miss")
	}

	h.startTurn(h.sess.ID)
	h.setBrief(brief.Fields{Goal: "the goal", Status: "it's going", Done: []string{"a", "b"}, Todo: []string{"c"}})
	if block := h.beforeTurnEnd(); block != "" {
		t.Errorf("brief written this turn, but blocked: %q", block)
	}
	if h.brief().Stale {
		t.Error("writing the brief did not clear stale")
	}

	h.startTurn(h.sess.ID)
	if _, err := h.flow.Ask(h.ctx, h.sess.ID, request.Question{Text: "Tabs or spaces?", Options: []string{"Tabs", "Spaces"}}); err != nil {
		t.Fatalf("ask: %v", err)
	}
	block = h.beforeTurnEnd()
	want := `hopper brief set --goal 'the goal' --next 'the next step' --status 'it'\''s going'` + "\n"
	if !strings.Contains(block, want) {
		t.Errorf("block should carry the current brief as\n%s\ngot\n%s", want, block)
	}
}

func TestOnlyTheMainSessionIsHeldToTheBrief(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	reviewer := h.newSession(store.SessionRoleReview)
	h.startTurn(reviewer.ID)
	block, err := h.flow.BeforeTurnEnd(h.ctx, reviewer.ID)
	if err != nil || block != "" {
		t.Errorf("review session: block %q, err %v; want neither", block, err)
	}
	if _, err := h.flow.SetBrief(h.ctx, reviewer.ID, brief.Fields{Goal: "g", Status: "s"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("review session set the brief: %v", err)
	}
	if err := h.flow.AfterTurnEnd(h.ctx, reviewer.ID); err != nil || len(h.open()) != 0 {
		t.Errorf("review session's turn end raised %d requests, %v", len(h.open()), err)
	}
}

func TestATurnEndingWithNothingOpenRaisesAReview(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatalf("after turn end: %v", err)
	}
	open := h.open()
	if len(open) != 1 || open[0].Type != store.RequestReview || open[0].RaisedBy != store.RaisedByDaemon {
		t.Fatalf("open = %+v, want one daemon review", open)
	}
	if got := ViewRequest(open[0]).Title; got != noBriefSummary {
		t.Errorf("summary with no brief = %q", got)
	}
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil || len(h.open()) != 1 {
		t.Errorf("a second turn end with a review open raised another: %d open, %v", len(h.open()), err)
	}

	if _, _, err := h.flow.Answer(h.ctx, open[0].ID, request.Answer{Text: "keep going"}); err != nil {
		t.Fatalf("answer: %v", err)
	}
	h.setBrief(brief.Fields{Goal: "g", Status: strings.Repeat("s", brief.StatusLimit), Todo: []string{"open the PR", "land it"}})
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatalf("after turn end: %v", err)
	}
	open = h.open()
	if len(open) != 1 {
		t.Fatalf("open = %+v, want one review", open)
	}
	var review request.Review
	if err := json.Unmarshal(open[0].Payload, &review); err != nil {
		t.Fatal(err)
	}
	if err := review.Validate(); err != nil || !strings.HasPrefix(review.Summary, "sss") || review.Next != "open the PR" {
		t.Errorf("review from the brief = %+v, %v; want the status within the limit and next[0]", review, err)
	}
}

func TestAnswerDeliversThenRecords(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	asked, err := h.flow.Ask(h.ctx, h.sess.ID, request.Question{Text: "Tabs or spaces?", Options: []string{"Tabs", "Spaces"}})
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if _, _, err := h.flow.Answer(h.ctx, asked.ID, request.Answer{Option: 3}); !errors.Is(err, validate.ErrInvalid) || len(h.sent) != 0 {
		t.Errorf("option 3: err %v, sent %q; want invalid and nothing sent", err, h.sent)
	}

	h.sendErr = errors.New("pane gone")
	if _, _, err := h.flow.Answer(h.ctx, asked.ID, request.Answer{Option: 2}); err == nil || !strings.Contains(err.Error(), "still open") {
		t.Errorf("failed send: got %v, want an error saying the request is still open", err)
	}
	if len(h.open()) != 1 {
		t.Fatalf("a failed send closed the request")
	}

	h.sendErr = nil
	answered, attempts, err := h.flow.Answer(h.ctx, asked.ID, request.Answer{Option: 2})
	if err != nil {
		t.Fatalf("answer: %v", err)
	}
	want := h.sess.ID + `: Ben answered your question ` + asked.ID + ` ("Tabs or spaces?"): 2. Spaces`
	if len(h.sent) != 1 || h.sent[0] != want {
		t.Errorf("sent %q, want %q", h.sent, want)
	}
	if attempts != 1 || answered.State != store.RequestAnswered || string(answered.Answer) != `{"option":2}` || answered.AnsweredAt.IsZero() {
		t.Errorf("answered = %+v after %d attempts", answered, attempts)
	}
	if _, _, err := h.flow.Answer(h.ctx, asked.ID, request.Answer{Option: 1}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("answering twice: got %v, want invalid", err)
	}
}

func TestReviewAnswersApproveOrRedirect(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for _, tt := range []struct {
		review request.Review
		answer request.Answer
		want   string
	}{
		{request.Review{Summary: "s", Next: "open the PR"}, request.Answer{Option: 1}, "Go ahead with your proposed next step: open the PR"},
		{request.Review{Summary: "s"}, request.Answer{Option: 1}, "Carry on with the next step in your brief."},
		{request.Review{Summary: "s"}, request.Answer{Text: "add a test first"}, "Ben replied to your review rqst_"},
	} {
		raised, err := h.flow.Review(h.ctx, h.sess.ID, tt.review)
		if err != nil {
			t.Fatalf("review: %v", err)
		}
		if _, _, err := h.flow.Answer(h.ctx, raised.ID, tt.answer); err != nil {
			t.Fatalf("answer: %v", err)
		}
		if last := h.sent[len(h.sent)-1]; !strings.Contains(last, tt.want) {
			t.Errorf("sent %q, want it to contain %q", last, tt.want)
		}
	}
}

func TestRequestsFromAnEndedSessionAreRefused(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, err := h.store.UpdateSession(h.ctx, h.sess.ID, store.EventSessionEnded, func(s *store.Session) error {
		s.EndedAt = time.Now()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.Ask(h.ctx, h.sess.ID, request.Question{Text: "q?", Options: []string{"a", "b"}}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("ask from an ended session: got %v, want invalid", err)
	}
	if block := h.beforeTurnEnd(); block != "" {
		t.Errorf("an ended session's turn was blocked: %q", block)
	}
}

func TestTaskViewFeedsTheReducer(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.startTurn(h.sess.ID)
	h.setBrief(brief.Fields{Goal: "g", Status: "s", Todo: []string{"write tests"}})
	view, err := h.flow.TaskView(h.ctx, *h.task)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != task.Working || view.Reason != "coding: write tests" {
		t.Errorf("running: %q %q", view.State, view.Reason)
	}

	if _, err := h.flow.Ask(h.ctx, h.sess.ID, request.Question{Text: "Tabs or spaces?", Options: []string{"a", "b"}}); err != nil {
		t.Fatal(err)
	}
	h.startTurn(h.sess.ID)
	if h.beforeTurnEnd() == "" || h.beforeTurnEnd() != "" {
		t.Fatal("expected one block then a stale brief")
	}
	view, err = h.flow.TaskView(h.ctx, *h.task)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != task.Working || len(view.Requests) != 0 || !view.BriefStale {
		t.Errorf("asked mid-turn: %+v, want working with the card held", view)
	}
	h.setTurn(h.sess.ID, store.TurnIdle)
	view, err = h.flow.TaskView(h.ctx, *h.task)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != task.NeedsYou || view.Reason != "Tabs or spaces?" || len(view.Requests) != 1 {
		t.Errorf("asked, turn over: %+v", view)
	}
}

func TestARunNeedsBenAndCannotBeAnsweredFromTheDaemon(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.startTurn(h.sess.ID)
	r := run.Request{
		Site:    run.SiteBastion,
		Summary: "Roll the staging nodegroup to the patched AMI",
		Steps: []run.Step{
			{Title: "Hold the API to one pod down", Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging", Namespace: "karpenter"}, Args: run.Args{"create", "pdb", "tmp-roll"}},
			{Title: "Roll the nodegroup", Tool: run.ToolAWS, Target: run.Target{Profile: "staging", Region: "us-west-2"}, Args: run.Args{"eks", "update-nodegroup-version"}},
		},
	}
	raised, err := h.flow.RaiseRun(h.ctx, h.sess.ID, r)
	if err != nil {
		t.Fatalf("raise run: %v", err)
	}
	if raised.Type != store.RequestRun || raised.SessionID != h.sess.ID {
		t.Errorf("raised = %+v", raised)
	}

	runs, err := h.store.ListRuns(h.ctx, raised.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || runs[0].Site != "bastion" || runs[1].Tool != "aws" || runs[1].Argv[1] != "--profile" {
		t.Errorf("runs = %+v", runs)
	}
	if string(runs[0].Target) != `{"context":"eks-staging","namespace":"karpenter"}` {
		t.Errorf("target = %s", runs[0].Target)
	}

	if _, err := h.store.UpdateSession(h.ctx, h.sess.ID, store.EventSessionTurnEnded, func(s *store.Session) error {
		s.TurnState = store.TurnIdle
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil || len(h.open()) != 1 {
		t.Errorf("turn end with a run open: %d open, %v; want only the run", len(h.open()), err)
	}
	view, err := h.flow.TaskView(h.ctx, *h.task)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != task.NeedsYou || view.Reason != r.Summary {
		t.Errorf("view = %s %q; want needs you with the run's summary", view.State, view.Reason)
	}

	_, _, err = h.flow.Answer(h.ctx, raised.ID, request.Answer{Option: 1})
	if !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "approved or denied on the laptop") {
		t.Errorf("answer a run: %v; want it refused", err)
	}
	if len(h.sent) != 0 {
		t.Errorf("sent %v; want nothing", h.sent)
	}
}

func TestAnInvalidRunRecordsNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	r := run.Request{
		Site:    run.SiteLaptop,
		Summary: "r",
		Steps:   []run.Step{{Title: "List the pods", Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging"}, Args: run.Args{"get", "pods", "--context", "eks-prod"}}},
	}
	_, err := h.flow.RaiseRun(h.ctx, h.sess.ID, r)
	if !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "sets --context") {
		t.Errorf("err = %v; want the smuggled --context refused", err)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v; want none", open)
	}
}
