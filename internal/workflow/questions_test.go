package workflow

import (
	"errors"
	"strings"
	"testing"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

func (h *harness) ask(text string) QuestionView {
	h.t.Helper()
	before := len(h.questions())
	if _, err := h.flow.AskCoder(h.ctx, h.task.ID, text); err != nil {
		h.t.Fatalf("ask %q: %v", text, err)
	}
	qs := h.questions()
	if len(qs) != before+1 {
		h.t.Fatalf("questions = %+v after asking %q", qs, text)
	}
	return qs[len(qs)-1]
}

func (h *harness) questions() []QuestionView {
	h.t.Helper()
	qs, err := h.flow.Questions(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatalf("questions: %v", err)
	}
	return qs
}

// turnEnds runs a coder turn that writes the brief, so only the question
// step can keep it going, and returns the reason it was kept going.
func (h *harness) turnEnds() string {
	h.t.Helper()
	h.startTurn(h.sess.ID)
	h.setBrief(brief.Fields{Goal: "g", Status: "s"})
	return h.beforeTurnEnd()
}

func TestAQuestionIsQueuedForTheCoderAndAnsweredInMarkdown(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	q := h.ask("  Why is the cache keyed by tenant?\n")
	if q.Text != "Why is the cache keyed by tenant?" || q.State != QuestionQueued || q.Answer != "" {
		t.Fatalf("asked = %+v, want the trimmed question, queued", q)
	}
	m := h.messages()
	if len(m) != 1 || m[0].Role != store.SessionRoleMain || m[0].Kind != MessageQuestion {
		t.Fatalf("messages = %+v, want one question for the coder", m)
	}
	for _, want := range []string{"Ben asks (question " + q.ID + ")", "Why is the cache keyed by tenant?", "hopper answer " + q.ID + " --body-file"} {
		if !strings.Contains(m[0].Body, want) {
			t.Errorf("message does not say %q:\n%s", want, m[0].Body)
		}
	}

	if err := h.deliver(); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if got := h.questions()[0].State; got != QuestionAsked {
		t.Errorf("state once delivered = %q, want asked", got)
	}

	answer := "- Tenants share nothing.\n- See `cache.go`."
	if _, err := h.flow.AnswerQuestion(h.ctx, h.sess.ID, q.ID, answer); err != nil {
		t.Fatalf("answer: %v", err)
	}
	got := h.questions()[0]
	if got.State != QuestionAnswered || got.Answer != answer || got.AnsweredAt.IsZero() {
		t.Errorf("answered = %+v", got)
	}
	if _, err := h.flow.AnswerQuestion(h.ctx, h.sess.ID, q.ID, "Tenants share nothing."); err != nil {
		t.Fatalf("answer again: %v", err)
	}
	if got := h.questions()[0].Answer; got != "Tenants share nothing." {
		t.Errorf("answer after a second one = %q, want the later answer", got)
	}
}

func TestAskAndAnswerRefuseWhatTheyCannotRecord(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for name, err := range map[string]error{
		"empty question": func() error { _, err := h.flow.AskCoder(h.ctx, h.task.ID, " \n"); return err }(),
		"long question": func() error {
			_, err := h.flow.AskCoder(h.ctx, h.task.ID, strings.Repeat("x", QuestionLimit+1))
			return err
		}(),
		"unknown question": func() error { _, err := h.flow.AnswerQuestion(h.ctx, h.sess.ID, "q-nope", "x"); return err }(),
		"empty answer":     func() error { _, err := h.flow.AnswerQuestion(h.ctx, h.sess.ID, "q-nope", " "); return err }(),
		"long answer": func() error {
			_, err := h.flow.AnswerQuestion(h.ctx, h.sess.ID, "q-nope", strings.Repeat("x", AnswerLimit+1))
			return err
		}(),
	} {
		if !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("%s: err = %v, want invalid input", name, err)
		}
	}
	if _, err := h.flow.AskCoder(h.ctx, "t-missing", "why?"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ask on a missing task: err = %v, want not found", err)
	}

	other, err := h.store.CreateTask(h.ctx, store.Task{Title: "other", Stage: store.StageCoding})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.AskCoder(h.ctx, other.ID, "Whose question?"); err != nil {
		t.Fatal(err)
	}
	qs, err := h.flow.Questions(h.ctx, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.AnswerQuestion(h.ctx, h.sess.ID, qs[0].ID, "Mine"); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("answering another task's question: err = %v, want invalid input", err)
	}
}

func TestAnUnansweredQuestionKeepsTheCodersTurnGoingOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	h.startTurn(h.sess.ID)
	q := h.ask("Which region is the bucket in?")

	// The coder is mid-turn: the question has not reached it, so that turn
	// ends freely and the question goes out after it.
	h.setBrief(brief.Fields{Goal: "g", Status: "s"})
	if block := h.beforeTurnEnd(); block != "" {
		t.Errorf("a turn the question never reached was kept going: %q", block)
	}
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.deliver(); err != nil {
		t.Fatalf("deliver: %v", err)
	}

	block := h.turnEnds()
	for _, want := range []string{"answer Ben's question", q.ID + ": Which region is the bucket in?", "hopper answer <question> --body-file"} {
		if !strings.Contains(block, want) {
			t.Errorf("reminder does not say %q:\n%s", want, block)
		}
	}
	if block := h.beforeTurnEnd(); block != "" {
		t.Errorf("reminded twice: %q", block)
	}
	if block := h.turnEnds(); block != "" {
		t.Errorf("a later turn was reminded again: %q", block)
	}
	if got := h.questions()[0].State; got != QuestionAsked {
		t.Errorf("state after the reminder = %q, want still asked", got)
	}

	answered := h.ask("And its retention?")
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.deliver(); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	h.startTurn(h.sess.ID)
	if _, err := h.flow.AnswerQuestion(h.ctx, h.sess.ID, answered.ID, "30 days"); err != nil {
		t.Fatal(err)
	}
	h.setBrief(brief.Fields{Goal: "g", Status: "s"})
	if block := h.beforeTurnEnd(); block != "" {
		t.Errorf("an answered question kept the turn going: %q", block)
	}
}

func TestTheReviewerIsNeverRemindedOfBensQuestions(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	h.ask("Is the reviewer asked?")
	if err := h.deliver(); err != nil {
		t.Fatal(err)
	}
	rev := h.newSession(store.SessionRoleReview)
	h.startTurn(rev.ID)
	block, err := h.flow.questionsAnswered(h.ctx, rev)
	if err != nil || block != "" {
		t.Errorf("reviewer: block %q, err %v; want neither", block, err)
	}
}
