package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/testkit/gitorigin"
	"github.com/column/hopper/internal/validate"
)

// inAgentReview puts the harness's task in round one of an agent review,
// with a started, idle reviewer session, and returns that session.
func (h *harness) inAgentReview() *store.Session {
	h.t.Helper()
	h.ready(h.sess.ID)
	rev := h.newSession(store.SessionRoleReview)
	h.ready(rev.ID)
	err := h.store.InTx(h.ctx, func(tx store.Tx) error {
		if _, err := tx.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
			t.Stage = store.StageReview
			return nil
		}); err != nil {
			return err
		}
		return tx.SaveLoop(h.ctx, &store.Loop{TaskID: h.task.ID, Round: 1, Phase: store.LoopPhaseAgent, WaitingOn: store.WaitingOnReviewer})
	})
	if err != nil {
		h.t.Fatalf("start the agent review: %v", err)
	}
	return rev
}

// ready makes the session started and idle, so the outbox can send to it.
func (h *harness) ready(id string) {
	h.t.Helper()
	h.started(id)
	h.setTurn(id, store.TurnIdle)
}

func (h *harness) loop() *store.Loop {
	h.t.Helper()
	l, err := h.store.GetLoop(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatalf("get loop: %v", err)
	}
	return l
}

func (h *harness) pending(role store.SessionRole) []store.Message {
	h.t.Helper()
	pending, err := h.store.ListMessages(h.ctx, store.MessageFilter{TaskID: h.task.ID, Role: role, State: store.MessagePending})
	if err != nil {
		h.t.Fatalf("list messages: %v", err)
	}
	return pending
}

func (h *harness) feedback(rev *store.Session, body string) {
	h.t.Helper()
	if _, err := h.flow.Feedback(h.ctx, rev.ID, body); err != nil {
		h.t.Fatalf("feedback: %v", err)
	}
}

// coderTurn has the coder read its pending messages, then ends its turn.
func (h *harness) coderTurn() {
	h.t.Helper()
	if err := h.deliver(); err != nil {
		h.t.Fatalf("deliver: %v", err)
	}
	h.startTurn(h.sess.ID)
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		h.t.Fatalf("after the coder's turn: %v", err)
	}
}

// reviewerTurn has the reviewer read its pending messages and start a turn.
func (h *harness) reviewerTurn(rev *store.Session) {
	h.t.Helper()
	if err := h.deliver(); err != nil {
		h.t.Fatalf("deliver: %v", err)
	}
	h.startTurn(rev.ID)
}

func (h *harness) reviewerTurnEnds(rev *store.Session) string {
	h.t.Helper()
	block, err := h.flow.BeforeTurnEnd(h.ctx, rev.ID)
	if err != nil {
		h.t.Fatalf("before the reviewer's turn ends: %v", err)
	}
	if block == "" {
		h.setTurn(rev.ID, store.TurnIdle)
		if err := h.flow.AfterTurnEnd(h.ctx, rev.ID); err != nil {
			h.t.Fatalf("after the reviewer's turn ends: %v", err)
		}
	}
	return block
}

func (h *harness) answer(id string, option int) {
	h.t.Helper()
	if _, _, err := h.flow.Answer(h.ctx, id, request.Answer{Option: option}); err != nil {
		h.t.Fatalf("answer %s: %v", id, err)
	}
}

func payloadOf[T any](t *testing.T, r store.Request) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(r.Payload, &v); err != nil {
		t.Fatalf("decode %s: %v", r.ID, err)
	}
	return v
}

func wantInvalid(t *testing.T, err error, contains string) {
	t.Helper()
	if !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), contains) {
		t.Errorf("err = %v, want an invalid-input error containing %q", err, contains)
	}
}

func TestFeedbackGoesToTheCoderAndEndsTheRound(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	rev := h.inAgentReview()

	_, err := h.flow.Feedback(h.ctx, h.sess.ID, "fix it")
	wantInvalid(t, err, "only the review session runs review-loop feedback")
	_, err = h.flow.Feedback(h.ctx, rev.ID, "  \n")
	wantInvalid(t, err, "feedback is required")
	_, err = h.flow.Feedback(h.ctx, rev.ID, strings.Repeat("x", FeedbackLimit+1))
	wantInvalid(t, err, "the limit is 8000")

	h.feedback(rev, "Rename x to y.")
	if l := h.loop(); l.Round != 2 || l.WaitingOn != store.WaitingOnCoder || l.Phase != store.LoopPhaseAgent {
		t.Errorf("loop = %+v, want round 2 waiting on the coder", l)
	}
	pending := h.pending(store.SessionRoleMain)
	if len(pending) != 1 || pending[0].Kind != MessageLoopFeedback || pending[0].Body != "Use the `review-loop` skill for t. You are the coder agent. Read the new review-loop event (feedback, round 1), "+
		"act exactly as the skill instructs, and respond with the appropriate `hopper review-loop` command.\n\nRename x to y." {
		t.Errorf("messages for the coder = %+v", pending)
	}
	_, err = h.flow.Feedback(h.ctx, rev.ID, "and another thing")
	wantInvalid(t, err, "the verdict on round 1 is in")
	_, err = h.flow.Approve(h.ctx, rev.ID, "fine")
	wantInvalid(t, err, "the verdict on round 1 is in")
}

func TestTheCodersTurnEndSendsTheWorkBackForReReview(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	rev := h.inAgentReview()

	_, err := h.flow.Ready(h.ctx, h.sess.ID, "done")
	wantInvalid(t, err, "there is no feedback to answer")
	h.feedback(rev, "Rename x to y.")
	_, err = h.flow.Ready(h.ctx, rev.ID, "done")
	wantInvalid(t, err, "only the main session runs review-loop ready")
	_, err = h.flow.Ready(h.ctx, h.sess.ID, strings.Repeat("x", ReadyNoteLimit+1))
	wantInvalid(t, err, "the limit is 1000")
	if _, err := h.flow.Ready(h.ctx, h.sess.ID, "Renamed it."); err != nil {
		t.Fatalf("ready: %v", err)
	}

	h.coderTurn()
	if l := h.loop(); l.Round != 2 || l.WaitingOn != store.WaitingOnReviewer {
		t.Errorf("loop = %+v, want round 2 with the reviewer", l)
	}
	pending := h.pending(store.SessionRoleReview)
	if len(pending) != 1 || pending[0].Kind != MessageLoopRereview ||
		!strings.HasPrefix(pending[0].Body, "Use the `review-loop` skill for t. You are the reviewer agent. Read the new review-loop event (ready, round 2)") ||
		!strings.HasSuffix(pending[0].Body, "This is round 2 of 5. The coder's note:\n\nRenamed it.") {
		t.Errorf("messages for the reviewer = %+v", pending)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v; a turn end in the agent review raises nothing for Ben", open)
	}

	// A coder turn that ends while the reviewer has the round changes nothing.
	h.coderTurn()
	all, err := h.store.ListMessages(h.ctx, store.MessageFilter{TaskID: h.task.ID, Role: store.SessionRoleReview})
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	if len(all) != 1 {
		t.Errorf("%d messages for the reviewer, want the one re-review", len(all))
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v, want nothing for Ben", open)
	}
}

func TestACoderTurnWithSomethingOpenWaitsForIt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	rev := h.inAgentReview()
	h.feedback(rev, "Rename x to y.")
	if _, err := h.flow.Ask(h.ctx, h.sess.ID, request.Question{Text: "Which name?", Options: []string{"y", "z"}}); err != nil {
		t.Fatalf("ask: %v", err)
	}
	h.coderTurn()
	if l := h.loop(); l.WaitingOn != store.WaitingOnCoder {
		t.Errorf("loop = %+v, want it still with the coder while Ben's answer is due", l)
	}
	if n := len(h.pending(store.SessionRoleReview)); n != 0 {
		t.Errorf("%d messages for the reviewer, want none yet", n)
	}
}

func TestACoderTurnWithARunOutstandingWaitsForIt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	rev := h.inAgentReview()
	h.feedback(rev, "Prove it on staging.")
	_, steps := h.raiseTwoStepRun()
	h.approve(steps...)
	if open, waits := h.open(), h.waits(); len(open) != 0 || len(waits) != 1 {
		t.Fatalf("open = %+v, waits = %+v; want only the run's wait", open, waits)
	}
	h.coderTurn()
	if l := h.loop(); l.WaitingOn != store.WaitingOnCoder {
		t.Errorf("loop = %+v, want it still with the coder while the run is out", l)
	}
	if n := len(h.pending(store.SessionRoleReview)); n != 0 {
		t.Errorf("%d messages for the reviewer, want none before the run's results", n)
	}
}

func TestTheLastRoundAsksBenThenOneMoreRoundGoesOn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.flow.cfg.Review.MaxRounds = 2
	rev := h.inAgentReview()
	for range 2 {
		h.reviewerTurn(rev)
		h.feedback(rev, "Still wrong.")
		h.setTurn(rev.ID, store.TurnIdle)
		h.coderTurn()
	}
	open := h.open()
	if len(open) != 1 {
		t.Fatalf("open = %+v, want the loop_cap question", open)
	}
	q := payloadOf[request.Question](t, open[0])
	if q.Action != request.ActionLoopCap || q.Options[0] != "One more round" || !strings.Contains(q.Text, "2 rounds of feedback") ||
		q.Context != "The reviewer's last feedback: Still wrong." || open[0].RaisedBy != store.RaisedByDaemon {
		t.Errorf("question = %+v", q)
	}
	h.coderTurn()
	if open := h.open(); len(open) != 1 {
		t.Errorf("open = %+v, want the one question, not a second", open)
	}

	h.answer(open[0].ID, 1)
	if l := h.loop(); l.Extended != 1 || l.WaitingOn != store.WaitingOnReviewer || l.Round != 3 {
		t.Errorf("loop = %+v, want round 3 with the reviewer and one round past the cap", l)
	}
	if pending := h.pending(store.SessionRoleReview); len(pending) != 1 || !strings.Contains(pending[0].Body, "round 3 of 3") {
		t.Errorf("messages for the reviewer = %+v", pending)
	}

	h.reviewerTurn(rev)
	h.feedback(rev, "Still wrong, again.")
	h.setTurn(rev.ID, store.TurnIdle)
	h.coderTurn()
	open = h.open()
	if len(open) != 1 || !strings.Contains(payloadOf[request.Question](t, open[0]).Text, "3 rounds of feedback") {
		t.Fatalf("open = %+v, want the question again after the extra round", open)
	}
	h.answer(open[0].ID, 2)
	open = h.open()
	if len(open) != 1 || open[0].Type != store.RequestReview || open[0].SessionID != h.sess.ID {
		t.Fatalf("open = %+v, want Ben's review card for the coder", open)
	}
	r := payloadOf[request.Review](t, open[0])
	if r.Summary != "Sent to you after 3 rounds of agent review without approval. The reviewer's last feedback: Still wrong, again." {
		t.Errorf("review = %+v", r)
	}
	if l := h.loop(); l.Phase != store.LoopPhaseBen || l.WaitingOn != store.WaitingOnBen {
		t.Errorf("loop = %+v, want Ben's", l)
	}
}

func TestApproveSendsTheWorkToBenWithTheSummary(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	rev := h.inAgentReview()
	h.setBrief(brief.Fields{Goal: "g", Status: "s", Todo: []string{"Open the PR"}})

	_, err := h.flow.Approve(h.ctx, h.sess.ID, "fine")
	wantInvalid(t, err, "only the review session runs review-loop approve")
	_, err = h.flow.Approve(h.ctx, rev.ID, strings.Repeat("x", ApprovalLimit+1))
	wantInvalid(t, err, "the limit is 400")
	if _, err := h.flow.Approve(h.ctx, rev.ID, "Looks good: x is renamed."); err != nil {
		t.Fatalf("approve: %v", err)
	}

	open := h.open()
	if len(open) != 1 || open[0].Type != store.RequestReview || open[0].RaisedBy != store.RaisedByDaemon || open[0].SessionID != h.sess.ID {
		t.Fatalf("open = %+v, want Ben's review card for the coder", open)
	}
	if r := payloadOf[request.Review](t, open[0]); r.Summary != "Looks good: x is renamed." || r.Next != "Open the PR" {
		t.Errorf("review = %+v", r)
	}
	if l := h.loop(); l.Phase != store.LoopPhaseBen || l.WaitingOn != store.WaitingOnBen || l.Round != 2 {
		t.Errorf("loop = %+v, want Ben's after round 1", l)
	}
	if task, _ := h.store.GetTask(h.ctx, h.task.ID); task.Stage != store.StageReview {
		t.Errorf("stage = %s, want review", task.Stage)
	}
	_, err = h.flow.Approve(h.ctx, rev.ID, "again")
	wantInvalid(t, err, "the agent review of task "+h.task.ID+" is over")
	events, err := h.store.ListLoopEvents(h.ctx, h.task.ID)
	if err != nil || len(events) != 1 || events[0].Type != store.LoopApprove || events[0].SessionID != rev.ID {
		t.Errorf("loop events = %+v, %v", events, err)
	}
}

func TestAReviewerWithoutAVerdictAsksBen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	rev := h.inAgentReview()
	h.reviewerTurn(rev)

	if block := h.reviewerTurnEnds(rev); block != "" {
		t.Errorf("a reviewer without a verdict was held: %q", block)
	}
	open := h.open()
	if len(open) != 1 || payloadOf[request.Question](t, open[0]).Action != request.ActionReviewerSilent {
		t.Fatalf("open = %+v, want the reviewer_silent question", open)
	}

	h.answer(open[0].ID, 1)
	pending := h.pending(store.SessionRoleReview)
	if len(pending) != 1 || pending[0].Kind != MessageLoopNudge ||
		!strings.HasPrefix(pending[0].Body, "Use the `review-loop` skill for t. You are the reviewer agent. Read the new review-loop event (Ben asks for your verdict, round 1)") {
		t.Fatalf("messages for the reviewer = %+v", pending)
	}
	h.reviewerTurn(rev)
	h.reviewerTurnEnds(rev)
	open = h.open()
	if len(open) != 1 {
		t.Fatalf("open = %+v, want the question again", open)
	}
	h.answer(open[0].ID, 2)
	open = h.open()
	if len(open) != 1 || open[0].Type != store.RequestReview || payloadOf[request.Review](t, open[0]).Summary != "Sent to you: the reviewer agent gave no verdict on round 1." {
		t.Errorf("open = %+v, want Ben's review card", open)
	}
}

func TestTheReviewersLateVerdictCancelsTheSilentCard(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		verdict func(h *harness, rev *store.Session)
		want    store.RequestType
	}{
		{"approve", func(h *harness, rev *store.Session) {
			if _, err := h.flow.Approve(h.ctx, rev.ID, "Looks good."); err != nil {
				t.Fatalf("approve: %v", err)
			}
		}, store.RequestReview},
		{"feedback", func(h *harness, rev *store.Session) { h.feedback(rev, "Rename x.") }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			rev := h.inAgentReview()
			h.reviewerTurn(rev)
			h.reviewerTurnEnds(rev)
			open := h.open()
			if len(open) != 1 || payloadOf[request.Question](t, open[0]).Action != request.ActionReviewerSilent {
				t.Fatalf("open = %+v, want the reviewer_silent question", open)
			}
			silent := open[0].ID

			tc.verdict(h, rev)

			if r, err := h.store.GetRequest(h.ctx, silent); err != nil || r.State != store.RequestCancelled {
				t.Errorf("reviewer_silent card = %+v, %v; want cancelled", r, err)
			}
			open = h.open()
			if tc.want == "" && len(open) != 0 || tc.want != "" && (len(open) != 1 || open[0].Type != tc.want) {
				t.Errorf("open = %+v, want only %q", open, tc.want)
			}
		})
	}
}

// A verdict that commits between the turn end's read of the loop and its
// card's transaction leaves the turn end nothing to ask.
func TestAVerdictBeforeTheSilentCardsTransactionRaisesNoCard(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		verdict func(h *harness, rev *store.Session)
	}{
		{"approve", func(h *harness, rev *store.Session) {
			if _, err := h.flow.Approve(h.ctx, rev.ID, "Looks good."); err != nil {
				t.Fatalf("approve: %v", err)
			}
		}},
		{"feedback", func(h *harness, rev *store.Session) { h.feedback(rev, "Rename x.") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			rev := h.inAgentReview()
			h.reviewerTurn(rev)
			round := h.loop().Round

			tc.verdict(h, rev)
			var raised bool
			err := h.store.InTx(h.ctx, func(tx store.Tx) error {
				var err error
				raised, err = raiseReviewerSilent(h.ctx, tx, h.task.ID, round, Ticket{ID: "ENG-1"})
				return err
			})
			if err != nil || raised {
				t.Errorf("raised = %v, %v; want no card for a round with a verdict", raised, err)
			}
			for _, r := range h.open() {
				if questionAction(r) == request.ActionReviewerSilent {
					t.Errorf("open = %+v, want no reviewer_silent card", r)
				}
			}
		})
	}
}

func TestAReviewerThatGaveItsVerdictIsNotHeld(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	rev := h.inAgentReview()
	h.reviewerTurn(rev)
	h.feedback(rev, "Rename x.")
	if block := h.reviewerTurnEnds(rev); block != "" {
		t.Errorf("held a reviewer that gave feedback: %q", block)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v; a reviewer that gave its verdict asks Ben nothing", open)
	}
}

// inWorktree gives the harness's task a real clone to work in.
func (h *harness) inWorktree() *gitorigin.Origin {
	h.t.Helper()
	o := gitorigin.New(h.t)
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.Worktree = o.Clone
		return nil
	}); err != nil {
		h.t.Fatalf("set worktree: %v", err)
	}
	return o
}

func (h *harness) change(o *gitorigin.Origin) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(o.Clone, "feature.txt"), []byte("x\n"), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) stage() store.Stage {
	h.t.Helper()
	task, err := h.store.GetTask(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatalf("get task: %v", err)
	}
	return task.Stage
}

func TestAFinishedCoderTurnStartsTheAgentReview(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.change(h.inWorktree())
	h.ready(h.sess.ID)
	h.coderTurn()

	if stage := h.stage(); stage != store.StageReview {
		t.Errorf("stage = %s, want review", stage)
	}
	if l := h.loop(); l.Round != 1 || l.Phase != store.LoopPhaseAgent || l.WaitingOn != store.WaitingOnReviewer {
		t.Errorf("loop = %+v, want round 1 with the reviewer", l)
	}
	pending := h.pending(store.SessionRoleReview)
	if len(pending) != 1 || pending[0].Kind != MessageReviewKickoff || !strings.HasPrefix(pending[0].Body, "Use the `review` skill for t. Follow that skill exactly.") {
		t.Errorf("messages for the reviewer = %+v", pending)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v; Ben is not asked while the reviewer has it", open)
	}
	select {
	case <-h.flow.startWake:
	default:
		t.Error("the start loop was not woken to start the reviewer")
	}
	if v := h.view(); v.State != "working" || v.Reason != "Agent review: round 1 is with the reviewer" {
		t.Errorf("view = %s %q, want working on the agent review", v.State, v.Reason)
	}
}

func TestAFinishedCoderTurnGoesToBenWithoutAReview(t *testing.T) {
	t.Parallel()
	for name, skip := range map[string]func(h *harness){
		"review.auto off":  func(h *harness) { h.flow.cfg.Review.Auto = false },
		"agent review off": func(h *harness) { h.set(task.SettingAgentReview, false) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.change(h.inWorktree())
			h.ready(h.sess.ID)
			h.setBrief(brief.Fields{Goal: "g", Status: "Renamed x."})
			skip(h)
			h.coderTurn()

			open := h.open()
			if len(open) != 1 || open[0].Type != store.RequestReview || payloadOf[request.Review](t, open[0]).Summary != "Renamed x." {
				t.Fatalf("open = %+v, want Ben's review card from the brief", open)
			}
			if l := h.loop(); l.Phase != store.LoopPhaseBen || l.WaitingOn != store.WaitingOnBen {
				t.Errorf("loop = %+v, want Ben's", l)
			}
			if stage := h.stage(); stage != store.StageReview {
				t.Errorf("stage = %s, want review", stage)
			}
			if n := len(h.pending(store.SessionRoleReview)); n != 0 {
				t.Errorf("%d messages for a reviewer, want none", n)
			}
		})
	}
}

func TestACoderTurnWithNoChangesOrSomethingOpenStartsNoReview(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.inWorktree()
	h.ready(h.sess.ID)
	h.coderTurn()
	if stage := h.stage(); stage != store.StageCoding {
		t.Errorf("stage = %s; nothing changed, so no review starts", stage)
	}
	if open := h.open(); len(open) != 1 || open[0].Type != store.RequestReview {
		t.Fatalf("open = %+v, want today's review from the brief", open)
	}

	h.change(o)
	h.coderTurn()
	if stage := h.stage(); stage != store.StageCoding {
		t.Errorf("stage = %s; Ben's open review holds the task", stage)
	}
}

func TestTheReviewerIsStartedOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.inAgentReview()
	h.clearReviewers()
	starts := 0
	startErr := errors.New("tmux: no server")
	h.flow.startReviewer = func(ctx context.Context, taskID string) (*store.Session, error) {
		starts++
		if startErr != nil {
			return nil, startErr
		}
		return h.store.CreateSession(ctx, store.Session{TaskID: taskID, Role: store.SessionRoleReview, Harness: "fake", TmuxName: "tmux-r"})
	}

	for i := 1; i <= maxReviewerStarts-1; i++ {
		if err := h.flow.PollReviewers(h.ctx); err == nil {
			t.Errorf("poll %d: the failed start was not reported", i)
		}
	}
	startErr = nil
	for range 2 {
		if err := h.flow.PollReviewers(h.ctx); err != nil {
			t.Fatalf("poll: %v", err)
		}
	}
	if starts != maxReviewerStarts {
		t.Errorf("%d starts, want %d: the failures, then one reviewer and never a second", starts, maxReviewerStarts)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v; failures followed by a start do not go to Ben", open)
	}
}

func TestAReviewerTurnIsNotHeldForARoundItWasNotSent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	rev := h.inAgentReview()
	h.reviewerTurn(rev)
	h.feedback(rev, "Rename x to y.")
	if _, err := h.flow.Ready(h.ctx, h.sess.ID, "Renamed it."); err != nil {
		t.Fatalf("ready: %v", err)
	}
	h.coderTurn()
	if l := h.loop(); l.WaitingOn != store.WaitingOnReviewer || len(h.pending(store.SessionRoleReview)) != 1 {
		t.Fatalf("loop = %+v; want round 2 queued for the reviewer still in its turn", l)
	}

	if block := h.reviewerTurnEnds(rev); block != "" {
		t.Errorf("the turn that gave round 1's verdict was held for round 2: %q", block)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v, want nothing for Ben", open)
	}
	h.reviewerTurn(rev)
	if len(h.pending(store.SessionRoleReview)) != 0 {
		t.Fatal("the re-review was not delivered")
	}
	h.reviewerTurnEnds(rev)
	if open := h.open(); len(open) != 1 || payloadOf[request.Question](t, open[0]).Action != request.ActionReviewerSilent {
		t.Errorf("open = %+v; the turn that got round 2 ended without a verdict, want Ben asked", open)
	}
}

func TestAReviewerTurnStartedByARoundAsksBenBeforeItsDeliveryIsRecorded(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	rev := h.inAgentReview()
	h.reviewerTurn(rev)
	h.feedback(rev, "Rename x to y.")
	h.reviewerTurnEnds(rev)
	if _, err := h.flow.Ready(h.ctx, h.sess.ID, "Renamed it."); err != nil {
		t.Fatalf("ready: %v", err)
	}
	h.coderTurn()

	// The reviewer takes the re-review, works and stops before the outbox
	// records the delivery.
	h.duringSend = func() {
		h.duringSend = nil
		h.startTurn(rev.ID)
		h.reviewerTurnEnds(rev)
	}
	if err := h.deliver(); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if open := h.open(); len(open) != 1 || payloadOf[request.Question](t, open[0]).Action != request.ActionReviewerSilent {
		t.Errorf("open = %+v, want Ben asked about the turn the re-review started", open)
	}
}

func TestAReviewerWhoseLaunchWasNotRecordedIsAdopted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.inAgentReview()
	h.clearReviewers()
	orphan := h.newSession(store.SessionRoleReview)
	running := map[string]bool{orphan.ID: true}
	var adopted []string
	h.flow.adoptSession = func(_ context.Context, id string) (bool, error) {
		if !running[id] {
			return false, nil
		}
		adopted = append(adopted, id)
		_, err := h.store.UpdateSession(h.ctx, id, store.EventSessionLaunched, func(s *store.Session) error {
			s.TmuxName = "tmux-" + id
			return nil
		})
		return true, err
	}
	starts := 0
	h.flow.startReviewer = func(ctx context.Context, taskID string) (*store.Session, error) {
		starts++
		sess, err := h.store.CreateSession(ctx, store.Session{TaskID: taskID, Role: store.SessionRoleReview, Harness: "fake"})
		if err != nil {
			return nil, err
		}
		running[sess.ID] = true
		return nil, errors.New("record the launch: disk full")
	}

	for range 2 {
		if err := h.flow.PollReviewers(h.ctx); err != nil {
			t.Fatalf("poll: %v", err)
		}
	}
	if starts != 0 || !slices.Equal(adopted, []string{orphan.ID}) {
		t.Fatalf("starts = %d, adopted = %v; want the running reviewer adopted and none started", starts, adopted)
	}

	// A start that launches and then fails is adopted, not started again.
	h.clearReviewers()
	running = map[string]bool{}
	adopted = nil
	for range 2 {
		if err := h.flow.PollReviewers(h.ctx); err != nil {
			t.Fatalf("poll: %v", err)
		}
	}
	if starts != 1 || len(adopted) != 1 || len(h.open()) != 0 {
		t.Errorf("starts = %d, adopted = %v, open = %+v; want one start, its launch adopted, nothing for Ben", starts, adopted, h.open())
	}
}

func TestAReviewerWhoseSessionEndedSendsTheWorkToBen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	rev := h.inAgentReview()
	h.flow.startReviewer = func(context.Context, string) (*store.Session, error) {
		t.Error("a second reviewer was started without the rounds so far")
		return nil, errors.New("not here")
	}
	if err := h.flow.PollReviewers(h.ctx); err != nil || len(h.open()) != 0 {
		t.Fatalf("poll with the reviewer live: %v, open %+v; want nothing", err, h.open())
	}
	if _, err := h.store.UpdateSession(h.ctx, rev.ID, store.EventSessionEnded, func(s *store.Session) error {
		s.EndedAt = h.flow.now()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := h.flow.PollReviewers(h.ctx); err != nil {
			t.Fatalf("poll: %v", err)
		}
	}
	open := h.open()
	if len(open) != 1 || open[0].SessionID != h.sess.ID ||
		payloadOf[request.Review](t, open[0]).Summary != "Sent to you: the reviewer agent's session ended during round 1." {
		t.Fatalf("open = %+v, want one review card for Ben on the coder's session", open)
	}
	if l := h.loop(); l.Phase != store.LoopPhaseBen {
		t.Errorf("loop = %+v, want Ben's", l)
	}
}

func TestAReviewerThatNeverStartsSendsTheWorkToBen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.inAgentReview()
	h.clearReviewers()
	h.flow.startReviewer = func(context.Context, string) (*store.Session, error) { return nil, errors.New("tmux: no server") }
	for range maxReviewerStarts {
		_ = h.flow.PollReviewers(h.ctx)
	}
	open := h.open()
	if len(open) != 1 || payloadOf[request.Review](t, open[0]).Summary != "Sent to you: the reviewer agent did not start. tmux: no server" {
		t.Fatalf("open = %+v, want Ben's review card after %d failed starts", open, maxReviewerStarts)
	}
	if l := h.loop(); l.Phase != store.LoopPhaseBen {
		t.Errorf("loop = %+v, want Ben's", l)
	}
}

// clearReviewers removes the launch of every reviewer session, as if none
// had started.
func (h *harness) clearReviewers() {
	h.t.Helper()
	sessions, err := h.store.ListSessions(h.ctx, store.SessionFilter{TaskID: h.task.ID, IncludeEnded: true})
	if err != nil {
		h.t.Fatal(err)
	}
	for _, sess := range sessions {
		if sess.Role != store.SessionRoleReview {
			continue
		}
		if _, err := h.store.UpdateSession(h.ctx, sess.ID, store.EventSessionEnded, func(s *store.Session) error {
			s.TmuxName = ""
			return nil
		}); err != nil {
			h.t.Fatal(err)
		}
	}
}

func TestSwitchingTheReviewerMidReviewDoesNotSendTheWorkToBen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	rev := h.inAgentReview()
	h.flow.startReviewer = func(context.Context, string) (*store.Session, error) {
		t.Error("the poll started a reviewer while one was being switched in")
		return nil, errors.New("not here")
	}
	var midway []store.Request
	h.flow.restart = func(ctx context.Context, taskID string, role store.SessionRole, _ string) (*store.Session, error) {
		if _, err := h.store.UpdateSession(ctx, rev.ID, store.EventSessionEnded, func(s *store.Session) error {
			s.EndedAt = h.flow.now()
			return nil
		}); err != nil {
			return nil, err
		}
		if err := h.flow.PollReviewers(ctx); err != nil {
			return nil, err
		}
		midway = h.open()
		return h.store.CreateSession(ctx, store.Session{TaskID: taskID, Role: role, Harness: "claude", TmuxName: "hopper-new"})
	}
	if _, err := h.flow.SwitchAgent(h.ctx, AgentSwitch{TaskID: h.task.ID, Role: store.SessionRoleReview, Harness: "claude"}); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if err := h.flow.PollReviewers(h.ctx); err != nil {
		t.Fatal(err)
	}
	if len(midway) != 0 || len(h.open()) != 0 {
		t.Errorf("open midway %+v, after %+v; want no card for Ben", midway, h.open())
	}
	if l := h.loop(); l.Phase != store.LoopPhaseAgent {
		t.Errorf("loop = %+v, want the agent review going on", l)
	}
}

// A message queued for the coder as its turn ends is delivered first; the
// review starts only once the turn that follows ends with nothing queued.
func TestTheReviewWaitsForTheCoderToBeIdleWithNothingQueued(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.change(h.inWorktree())
	h.ready(h.sess.ID)
	h.startTurn(h.sess.ID)
	h.setTurn(h.sess.ID, store.TurnIdle)
	h.queue(store.SessionRoleMain, "one more thing")
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if stage := h.stage(); stage != store.StageCoding || len(h.pending(store.SessionRoleReview)) != 0 {
		t.Fatalf("stage %s with %d reviewer messages; want coding and none while a message waits", stage, len(h.pending(store.SessionRoleReview)))
	}

	// The message is sent and starts the next turn before this turn's steps
	// run again: a turn is running, so still no review.
	if err := h.deliver(); err != nil {
		t.Fatal(err)
	}
	if len(h.sent) != 1 || !strings.HasSuffix(h.sent[0], "one more thing") {
		t.Fatalf("sent %q, want the queued message", h.sent)
	}
	h.startTurn(h.sess.ID)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if stage := h.stage(); stage != store.StageCoding {
		t.Fatalf("stage %s while the coder's turn runs, want coding", stage)
	}

	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if stage := h.stage(); stage != store.StageReview {
		t.Errorf("stage %s after an idle turn end, want review", stage)
	}
	if p := h.pending(store.SessionRoleReview); len(p) != 1 || p[0].Kind != MessageReviewKickoff {
		t.Errorf("reviewer messages %+v, want the kickoff", p)
	}
}

// A message queued after deliverNext looked, but before the hand-off is
// written, still holds the review.
func TestAMessageQueuedDuringTheHandOffHoldsTheReview(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.change(h.inWorktree())
	h.ready(h.sess.ID)
	h.queue(store.SessionRoleMain, "Ben says wait")
	sess, err := h.store.GetSession(h.ctx, h.sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	handled, err := h.flow.startReview(h.ctx, sess)
	if err != nil || !handled {
		t.Fatalf("startReview = %t, %v; want handled with nothing done", handled, err)
	}
	if stage := h.stage(); stage != store.StageCoding || len(h.open()) != 0 {
		t.Errorf("stage %s, open %+v; want coding with nothing raised", stage, h.open())
	}
}

// The hand-back to the reviewer after a round waits the same way.
func TestTheReReviewWaitsForTheCoderToBeIdle(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	rev := h.inAgentReview()
	h.feedback(rev, "Rename x to y.")
	if _, err := h.flow.Ready(h.ctx, h.sess.ID, "Renamed it."); err != nil {
		t.Fatal(err)
	}
	if err := h.deliver(); err != nil {
		t.Fatal(err)
	}
	h.startTurn(h.sess.ID)
	h.setTurn(h.sess.ID, store.TurnIdle)
	h.startTurn(h.sess.ID)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if l := h.loop(); l.WaitingOn != store.WaitingOnCoder || len(h.pending(store.SessionRoleReview)) != 0 {
		t.Fatalf("loop %+v with reviewer messages; want it with the coder while its turn runs", l)
	}
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if l := h.loop(); l.WaitingOn != store.WaitingOnReviewer {
		t.Errorf("loop %+v, want it back with the reviewer", l)
	}
}

// A coder turn can end before the send that started it returns. The message
// that started it does not hold the hand-off: nothing else would revisit it.
func TestAShortTurnHandsOffBeforeItsSendIsRecorded(t *testing.T) {
	t.Parallel()
	t.Run("review", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.change(h.inWorktree())
		h.ready(h.sess.ID)
		h.queue(store.SessionRoleMain, "finish up")
		h.duringSend = func() {
			h.duringSend = nil
			h.startTurn(h.sess.ID)
			h.setTurn(h.sess.ID, store.TurnIdle)
			if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
				t.Errorf("after the turn: %v", err)
			}
		}
		if err := h.deliver(); err != nil {
			t.Fatal(err)
		}
		if stage := h.stage(); stage != store.StageReview {
			t.Errorf("stage %s, want review", stage)
		}
	})
	t.Run("re-review", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		rev := h.inAgentReview()
		h.feedback(rev, "Rename x to y.")
		h.duringSend = func() {
			h.duringSend = nil
			h.startTurn(h.sess.ID)
			if _, err := h.flow.Ready(h.ctx, h.sess.ID, "Renamed it."); err != nil {
				t.Errorf("ready: %v", err)
			}
			h.setTurn(h.sess.ID, store.TurnIdle)
			if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
				t.Errorf("after the turn: %v", err)
			}
		}
		if err := h.deliver(); err != nil {
			t.Fatal(err)
		}
		if l := h.loop(); l.WaitingOn != store.WaitingOnReviewer {
			t.Errorf("loop %+v, want it back with the reviewer", l)
		}
	})
}
