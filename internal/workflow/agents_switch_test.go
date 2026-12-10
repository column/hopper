package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

type replaced struct {
	role   store.SessionRole
	reason string
}

// withAgents gives the harness's task a coder and a reviewer and records
// the session replacements the workflow asks for.
func (h *harness) withAgents() *[]replaced {
	h.t.Helper()
	if _, err := h.store.SetAgentsIfAbsent(h.ctx, agentsFor(h.task.ID, h.flow.cfg.Agents)); err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.Worktree = h.t.TempDir()
		return nil
	}); err != nil {
		h.t.Fatal(err)
	}
	var calls []replaced
	h.flow.restart = func(_ context.Context, taskID string, role store.SessionRole, reason string) (*store.Session, error) {
		if taskID != h.task.ID {
			h.t.Errorf("replaced a session of %s, want %s", taskID, h.task.ID)
		}
		calls = append(calls, replaced{role, reason})
		return &store.Session{ID: "s-new", TaskID: taskID, Role: role}, nil
	}
	return &calls
}

func (h *harness) agent(role store.SessionRole) *store.Agent {
	h.t.Helper()
	a, err := h.store.GetAgent(h.ctx, h.task.ID, role)
	if err != nil {
		h.t.Fatal(err)
	}
	return a
}

func (h *harness) fail(role store.SessionRole) bool {
	h.t.Helper()
	gaveUp, err := h.flow.SessionFailed(h.ctx, h.task.ID, role, "The coder's session s-1 (claude) ended 3s after it started.", "hopper restarted claude.")
	if err != nil {
		h.t.Fatal(err)
	}
	return gaveUp
}

func TestTheThirdFailureRaisesOneError(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withAgents()

	for i, want := range []bool{false, false, true, false} {
		if got := h.fail(store.SessionRoleMain); got != want {
			t.Errorf("failure %d gave up = %t, want %t", i+1, got, want)
		}
	}
	if n := h.agent(store.SessionRoleMain).FailCount; n != 3 {
		t.Errorf("fail_count = %d, want 3: a failure after giving up is not counted", n)
	}
	open := h.open()
	if len(open) != 1 || open[0].Type != store.RequestError || open[0].RaisedBy != store.RaisedByDaemon {
		t.Fatalf("open requests = %+v, want one daemon error", open)
	}
	var e request.Error
	if err := json.Unmarshal(open[0].Payload, &e); err != nil {
		t.Fatal(err)
	}
	if e.Role != store.SessionRoleMain || !strings.HasPrefix(e.What, "The coder's session") || !strings.Contains(e.Tried, "3 times in a row") {
		t.Errorf("error = %+v", e)
	}
	if v := h.view(); v.State != "needs you" || v.Reason != e.What {
		t.Errorf("task view = %s: %s, want needs you with what failed", v.State, v.Reason)
	}
}

func TestABlockedSessionRaisesOneErrorAtOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withAgents()
	what := "The coder's session s-1 (claude) opened on Claude Code's folder trust dialog for /w and is waiting there."
	for i, want := range []bool{true, false} {
		got, err := h.flow.SessionBlocked(h.ctx, h.task.ID, store.SessionRoleMain, what, "hopper stopped the session; Retry starts it again.")
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("call %d raised = %t, want %t", i+1, got, want)
		}
	}
	if n := h.agent(store.SessionRoleMain).FailCount; n != 3 {
		t.Errorf("fail_count = %d, want 3, so the supervisor leaves the role for Ben", n)
	}
	open := h.open()
	if len(open) != 1 || open[0].Type != store.RequestError {
		t.Fatalf("open requests = %+v, want one error", open)
	}
	if v := h.view(); v.State != "needs you" || v.Reason != what {
		t.Errorf("task view = %s: %s, want needs you with the dialog", v.State, v.Reason)
	}
}

func TestAnsweringAnErrorRetriesOrAbandons(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		option int
		want   int
	}{
		{"retry", request.ErrorRetry, 0},
		{"abandon", request.ErrorAbandon, 3},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.withAgents()
			for range 3 {
				h.fail(store.SessionRoleMain)
			}
			id := h.open()[0].ID

			if _, _, err := h.flow.Answer(h.ctx, id, request.Answer{Text: "try harder"}); !errors.Is(err, validate.ErrInvalid) {
				t.Errorf("a text answer: %v, want invalid", err)
			}
			answered, attempts, err := h.flow.Answer(h.ctx, id, request.Answer{Option: tt.option})
			if err != nil {
				t.Fatal(err)
			}
			if answered.State != store.RequestAnswered || attempts != 0 || len(h.sent) != 0 {
				t.Errorf("answered %+v after %d sends %q; want it recorded and nothing pasted", answered, attempts, h.sent)
			}
			if n := h.agent(store.SessionRoleMain).FailCount; n != tt.want {
				t.Errorf("fail_count = %d, want %d", n, tt.want)
			}
		})
	}
}

func TestACompletedTurnClearsTheFailures(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withAgents()
	h.setBrief(brief.Fields{Goal: "g", Status: "s"})
	h.fail(store.SessionRoleMain)
	h.fail(store.SessionRoleMain)

	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if n := h.agent(store.SessionRoleMain).FailCount; n != 0 {
		t.Errorf("fail_count = %d after a completed turn, want 0", n)
	}
}

func TestReplacingQueuesTheBriefOrTheInterruption(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withAgents()
	h.setBrief(brief.Fields{Goal: "Ship the supervisor", Status: "Tests pass", Todo: []string{"Run the proof"}})

	if err := h.flow.Replacing(h.ctx, h.task.ID, store.SessionRoleMain, false, false); err != nil {
		t.Fatal(err)
	}
	if got := h.messages(); len(got) != 0 {
		t.Errorf("a resume that was not mid-turn queued %+v", got)
	}

	if err := h.flow.Replacing(h.ctx, h.task.ID, store.SessionRoleMain, false, true); err != nil {
		t.Fatal(err)
	}
	if err := h.flow.Replacing(h.ctx, h.task.ID, store.SessionRoleMain, false, true); err != nil {
		t.Fatal(err)
	}
	if err := h.flow.Replacing(h.ctx, h.task.ID, store.SessionRoleReview, true, false); err != nil {
		t.Fatal(err)
	}
	got := h.messages()
	if len(got) != 2 {
		t.Fatalf("messages = %+v, want one interruption and one handoff", got)
	}
	if got[0].Kind != MessageInterrupted || got[0].Role != store.SessionRoleMain || !strings.HasPrefix(got[0].Body, "You were interrupted") {
		t.Errorf("first = %+v, want the interruption for the coder", got[0])
	}
	handoff := got[1]
	if handoff.Kind != MessageHandoff || handoff.Role != store.SessionRoleReview {
		t.Errorf("second = %+v, want the handoff for the reviewer", handoff)
	}
	for _, want := range []string{"taking over as the reviewer", "Goal: Ship the supervisor", "Status: Tests pass", "- Run the proof"} {
		if !strings.Contains(handoff.Body, want) {
			t.Errorf("handoff %q lacks %q", handoff.Body, want)
		}
	}
}

func TestReplacingHandsAStuckMessageToTheReplacement(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withAgents()
	h.queue(store.SessionRoleMain, "the answer")
	m := h.messages()[0]
	for range maxSendAttempts {
		if _, err := h.store.UpdateMessage(h.ctx, m.ID, store.EventMessageSendFailed, func(m *store.Message) error {
			m.Attempts++
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	stuck, err := h.flow.Stuck(h.ctx, h.task.ID, store.SessionRoleMain)
	if err != nil || !stuck {
		t.Fatalf("Stuck = %t, %v; want true after %d unconfirmed sends", stuck, err, maxSendAttempts)
	}

	if err := h.flow.Replacing(h.ctx, h.task.ID, store.SessionRoleMain, false, false); err != nil {
		t.Fatal(err)
	}
	got := h.messages()[0]
	if got.State != store.MessagePending || got.Attempts != 0 {
		t.Errorf("message = %+v, want pending with its attempts cleared", got)
	}
	if stuck, _ := h.flow.Stuck(h.ctx, h.task.ID, store.SessionRoleMain); stuck {
		t.Error("still stuck after the replacement took it")
	}
}

func TestSwitchAgentRecordsTheHarnessAndStartsFromTheBrief(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	calls := h.withAgents()
	for range 3 {
		h.fail(store.SessionRoleMain)
	}

	sess, err := h.flow.SwitchAgent(h.ctx, AgentSwitch{TaskID: h.task.ID, Role: store.SessionRoleMain, Harness: "codex", Model: "gpt-5"})
	if err != nil {
		t.Fatal(err)
	}
	if sess == nil || sess.ID != "s-new" {
		t.Errorf("session = %+v, want the replacement", sess)
	}
	a := h.agent(store.SessionRoleMain)
	if a.Harness != "codex" || a.Model != "gpt-5" || a.FailCount != 0 {
		t.Errorf("coder = %+v, want codex gpt-5 with no failures", a)
	}
	if len(*calls) != 1 || (*calls)[0] != (replaced{store.SessionRoleMain, "switched to codex"}) {
		t.Errorf("replacements = %+v", *calls)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("the switch left %+v open", open)
	}

	for _, bad := range []AgentSwitch{
		{TaskID: h.task.ID, Role: store.SessionRoleMain, Harness: "gemini"},
		{TaskID: h.task.ID, Role: "pair", Harness: "claude"},
	} {
		if _, err := h.flow.SwitchAgent(h.ctx, bad); !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("SwitchAgent(%+v) = %v, want invalid", bad, err)
		}
	}
	if _, err := h.flow.SwitchAgent(h.ctx, AgentSwitch{TaskID: "t-missing", Role: store.SessionRoleMain, Harness: "claude"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a missing task: %v, want not found", err)
	}
}

func TestRestartClearsFailuresAndRestartsEachRole(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	calls := h.withAgents()
	for range 3 {
		h.fail(store.SessionRoleMain)
	}

	started, err := h.flow.RestartTask(h.ctx, h.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(started) != 2 || len(*calls) != 2 {
		t.Errorf("started %+v via %+v, want both roles asked", started, *calls)
	}
	if a := h.agent(store.SessionRoleMain); a.FailCount != 0 || a.Harness != "claude" {
		t.Errorf("coder = %+v, want claude with no failures", a)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("the restart left %+v open", open)
	}
}

func TestAgentsShowEachRolesSessionState(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withAgents()
	for range 3 {
		h.fail(store.SessionRoleReview)
	}
	h.started(h.sess.ID)
	h.startTurn(h.sess.ID)

	views, err := h.flow.Agents(h.ctx, h.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 2 {
		t.Fatalf("views = %+v", views)
	}
	if v := views[0]; v.Role != store.SessionRoleMain || v.State != AgentWorking || v.Session == nil || v.Session.ID != h.sess.ID {
		t.Errorf("coder = %+v, want working in %s", v, h.sess.ID)
	}
	if v := views[1]; v.Role != store.SessionRoleReview || v.State != AgentGaveUp || v.Session != nil {
		t.Errorf("reviewer = %+v, want gave_up with no session", v)
	}
}

func TestARestartKeepsTheHarnessARoleRanOn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.flow.cfg.Agents.Coder = config.Agent{Harness: config.HarnessCodex, Model: "gpt-5"}
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.Worktree = h.t.TempDir()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h.flow.restart = func(context.Context, string, store.SessionRole, string) (*store.Session, error) { return nil, nil }

	if _, err := h.flow.RestartTask(h.ctx, h.task.ID); err != nil {
		t.Fatal(err)
	}
	if a := h.agent(store.SessionRoleMain); a.Harness != h.sess.Harness || a.Model != "" {
		t.Errorf("coder = %+v, want the %s its session ran, not the config's codex", a, h.sess.Harness)
	}
	if a := h.agent(store.SessionRoleReview); a.Harness != config.HarnessClaude {
		t.Errorf("reviewer = %+v, want the config's default", a)
	}
}

func TestAnAnswerGoesToTheSessionThatReplacedTheAsker(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	asked, err := h.flow.Ask(h.ctx, h.sess.ID, request.Question{Text: "Tabs or spaces?", Options: []string{"Tabs", "Spaces"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.UpdateSession(h.ctx, h.sess.ID, store.EventSessionEnded, func(s *store.Session) error {
		s.EndedAt = time.Now()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h.newSession(store.SessionRoleReview)
	replacement := h.newSession(store.SessionRoleMain)

	if _, _, err := h.flow.Answer(h.ctx, asked.ID, request.Answer{Option: 1}); err != nil {
		t.Fatal(err)
	}
	if len(h.sent) != 1 || !strings.HasPrefix(h.sent[0], replacement.ID+": Ben answered your question") {
		t.Errorf("sent %q, want the answer in the coder's replacement %s", h.sent, replacement.ID)
	}
}
