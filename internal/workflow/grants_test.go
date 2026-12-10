package workflow

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
)

func stagingGrant() run.Grant {
	return run.Grant{
		Scope: run.Scope{
			Site: run.SiteBastion, Tool: run.ToolKubectl, Context: "eks-staging", Namespace: "api",
			Verbs: []string{"rollout", "scale"}, Kinds: []string{"deployment"},
		},
		Duration: "30m",
		Reason:   "Blue-green switch of api in staging",
	}
}

func (h *harness) raiseGrant(g run.Grant) *store.Request {
	h.t.Helper()
	req, err := h.flow.RaiseGrant(h.ctx, h.sess.ID, g)
	if err != nil {
		h.t.Fatalf("raise grant: %v", err)
	}
	return req
}

func TestAGrantRequestNeedsBenAndIsOpenToTheLaptop(t *testing.T) {
	h := newHarness(t)
	req := h.raiseGrant(stagingGrant())
	v := h.view()
	if v.State != task.NeedsYou || !strings.Contains(v.Reason, "Blue-green switch") {
		t.Errorf("task %s: %s", v.State, v.Reason)
	}
	open, err := h.flow.OpenGrants(h.ctx)
	if err != nil || len(open) != 1 || open[0].ID != req.ID || open[0].Grant.MaxRuns != run.DefaultGrantRuns {
		t.Fatalf("open grants: %+v, %v; want the request with the default cap filled in", open, err)
	}
	if _, _, err := h.flow.Answer(h.ctx, req.ID, request.Answer{Option: 1}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("answering a grant on the daemon: %v", err)
	}
	pci := stagingGrant()
	pci.Scope.Site = run.SitePCI
	if _, err := h.flow.RaiseGrant(h.ctx, h.sess.ID, pci); err == nil || !strings.Contains(err.Error(), "a grant for site pci is refused") {
		t.Errorf("a pci grant: %v", err)
	}
}

func TestAnApprovedGrantTellsTheAgentHowToUseIt(t *testing.T) {
	h := newHarness(t)
	req := h.raiseGrant(stagingGrant())
	expires := h.flow.now().Add(10 * time.Minute)
	d := GrantDecision{Decision: GrantApproved, RunGrantID: "grant-abc", ExpiresAt: expires, MaxRuns: 5}
	answered, err := h.flow.DecideGrant(h.ctx, req.ID, d)
	if err != nil {
		t.Fatal(err)
	}
	if answered.State != store.RequestAnswered {
		t.Errorf("state = %s", answered.State)
	}
	var got GrantDecision
	if err := json.Unmarshal(answered.Answer, &got); err != nil || got.RunGrantID != "grant-abc" || got.MaxRuns != 5 {
		t.Errorf("answer %s: %v", answered.Answer, err)
	}
	if len(h.sent) != 1 {
		t.Fatalf("sent %q", h.sent)
	}
	for _, want := range []string{
		"approved your grant request " + req.ID + " as grant grant-abc",
		"kubectl rollout or scale on deployment by name in namespace api of context eks-staging, on the bastion",
		"10m0s from now", "up to 5 runs", "less than you asked for", "now runs without asking",
	} {
		if !strings.Contains(h.sent[0], want) {
			t.Errorf("message %q lacks %q", h.sent[0], want)
		}
	}
	if _, err := h.flow.DecideGrant(h.ctx, req.ID, d); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("deciding twice: %v", err)
	}
	if open, _ := h.flow.OpenGrants(h.ctx); len(open) != 0 {
		t.Errorf("still open: %+v", open)
	}
}

func TestADeniedGrantGivesBensReason(t *testing.T) {
	h := newHarness(t)
	req := h.raiseGrant(stagingGrant())
	if _, err := h.flow.DecideGrant(h.ctx, req.ID, GrantDecision{Decision: GrantDenied}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a denial with no reason: %v", err)
	}
	if _, err := h.flow.DecideGrant(h.ctx, req.ID, GrantDecision{Decision: GrantApproved}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("an approval with no grant: %v", err)
	}
	if _, err := h.flow.DecideGrant(h.ctx, req.ID, GrantDecision{Decision: GrantDenied, Reason: "do it one run at a time"}); err != nil {
		t.Fatal(err)
	}
	if len(h.sent) != 1 || !strings.Contains(h.sent[0], "denied your run grant request "+req.ID+". His reason: do it one run at a time") {
		t.Errorf("sent %q", h.sent)
	}
}

func TestAFailedDeliveryLeavesTheGrantRequestOpen(t *testing.T) {
	h := newHarness(t)
	req := h.raiseGrant(stagingGrant())
	h.sendErr = errors.New("session is gone")
	d := GrantDecision{Decision: GrantApproved, RunGrantID: "grant-abc", ExpiresAt: h.flow.now().Add(time.Hour), MaxRuns: 5}
	if _, err := h.flow.DecideGrant(h.ctx, req.ID, d); err == nil {
		t.Fatal("decided with a failed delivery")
	}
	if got := h.request(req.ID); got.State != store.RequestOpen {
		t.Errorf("state = %s, want open", got.State)
	}
}

func TestAGrantedStepKeepsItsGrant(t *testing.T) {
	h := newHarness(t)
	_, steps := h.raiseTwoStepRun()
	h.report(steps[0].ID, StepReport{State: store.RunApproved, RunGrantID: "grant-abc"})
	st := h.report(steps[0].ID, StepReport{State: store.RunSucceeded, ExitCode: exit(0), StartedAt: h.flow.now(), EndedAt: h.flow.now()})
	if st.RunGrantID != "grant-abc" {
		t.Errorf("grant = %q", st.RunGrantID)
	}
	if line := stepLine(*st); !strings.HasSuffix(line, "Approved by run grant grant-abc.") {
		t.Errorf("step line %q", line)
	}
}

func TestAGrantDecisionInFlightIsRetriedNotRefused(t *testing.T) {
	h := newHarness(t)
	req := h.raiseGrant(stagingGrant())
	if !h.flow.claim(req.ID) {
		t.Fatal("claim")
	}
	_, err := h.flow.DecideGrant(h.ctx, req.ID, GrantDecision{Decision: GrantDenied, Reason: "not now"})
	h.flow.release(req.ID)
	if err == nil || errors.Is(err, validate.ErrInvalid) {
		t.Errorf("decide while another is in flight: %v; want an error the laptop retries", err)
	}
}
