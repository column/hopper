package approve

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
	"github.com/column/hopper/internal/workflow"
)

type fakeClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

// newGrantHarness is a harness whose service reads the time from a clock
// the test moves.
func newGrantHarness(t *testing.T) (*harness, *fakeClock) {
	t.Helper()
	h := newHarness(t)
	h.shutdown()
	clock := &fakeClock{at: time.Now()}
	h.svc = h.newService()
	h.svc.now = clock.now
	h.clock = clock
	h.start()
	return h, clock
}

func laptopGrant(duration string, maxRuns int) run.Grant {
	return run.Grant{
		Scope: run.Scope{
			Site: run.SiteLaptop, Tool: run.ToolKubectl, Context: "eks-staging", Namespace: "api",
			Verbs: []string{"rollout", "scale"}, Kinds: []string{"deployment"},
		},
		Duration: duration,
		MaxRuns:  maxRuns,
		Reason:   "Blue-green switch of api in staging",
	}
}

// raiseGrant has the daemon hold a grant request awaiting Ben.
func (h *harness) raiseGrant(g run.Grant) string {
	h.t.Helper()
	h.daemon.mu.Lock()
	defer h.daemon.mu.Unlock()
	id := "g-" + string(rune('0'+len(h.daemon.grants)+1))
	h.daemon.grants = append(h.daemon.grants, workflow.GrantView{
		ID: id, TaskID: "t-1", SessionID: "s-1", State: store.RequestOpen, CreatedAt: time.Now(), Grant: g,
	})
	return id
}

func (h *harness) approveGrant(requestID, duration string, maxRuns int) GrantStatus {
	h.t.Helper()
	v, err := h.svc.Grants(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	i := slices.IndexFunc(v.Requests, func(r GrantRequestStatus) bool { return r.ID == requestID })
	if i < 0 {
		h.t.Fatalf("grant request %s is not held: %+v", requestID, v.Requests)
	}
	g, err := h.svc.ApproveGrant(h.ctx, requestID, v.Requests[i].Digest, duration, maxRuns)
	if err != nil {
		h.t.Fatalf("approve %s: %v", requestID, err)
	}
	h.clock.advance(time.Second)
	return g
}

func kubeRun(namespace, context string, args ...string) run.Request {
	return run.Request{
		Site:    run.SiteLaptop,
		Summary: "Switch api to green. Green is healthy.",
		Steps:   []run.Step{{Title: "A step", Tool: run.ToolKubectl, Target: run.Target{Context: context, Namespace: namespace}, Args: args}},
	}
}

func (h *harness) grantFor(id string) Grant {
	h.t.Helper()
	g, err := h.svc.getGrant(h.ctx, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return *g
}

// asks checks the run is left for Ben: nothing approved, nothing ran.
func (h *harness) asks(id string) {
	h.t.Helper()
	st := h.status(id)
	if st.Next != 1 || slices.ContainsFunc(st.Steps, func(ss StepStatus) bool { return ss.State != StepAwaiting || ss.RunGrantID != "" }) {
		h.t.Errorf("%s: next %d, steps %+v; want it awaiting Ben", id, st.Next, st.Steps)
	}
}

func TestThreeRunsInsideAGrantRunWithoutAskingAndCarryItsID(t *testing.T) {
	h, _ := newGrantHarness(t)
	req := h.raiseGrant(laptopGrant("30m", 0))
	g := h.approveGrant(req, "", 0)
	if g.MaxRuns != 50 || g.Used != 0 {
		t.Fatalf("grant = %+v; want the default cap of 50", g.Grant)
	}

	runs := []run.Request{
		kubeRun("api", "eks-staging", "scale", "deploy/api-green", "--replicas", "3"),
		kubeRun("api", "eks-staging", "rollout", "status", "deploy/api-green"),
		kubeRun("api", "eks-staging", "scale", "deploy/api-blue", "--replicas", "0"),
	}
	for i, r := range runs {
		v := h.offer(r)
		st := h.settle(v.ID)
		if st.Steps[0].State != StepSucceeded || st.Steps[0].RunGrantID != g.ID {
			t.Fatalf("run %d: %+v; want it run under %s with no approval", i+1, st.Steps[0], g.ID)
		}
		e, err := h.log.Get(h.ctx, st.Steps[0].RunID)
		if err != nil || e.RunGrantID != g.ID || e.Report().RunGrantID != g.ID {
			t.Errorf("run %d log entry: %+v, %v; want grant %s", i+1, e, err, g.ID)
		}
	}
	if used := h.grantFor(g.ID).Used; used != 3 {
		t.Errorf("used = %d, want 3", used)
	}
	past, err := h.svc.History(h.ctx, "t-1")
	if err != nil || len(past) != 3 {
		t.Fatalf("History = %d runs, %v; want 3", len(past), err)
	}
	for _, st := range past {
		if st.Steps[0].RunGrantID != g.ID {
			t.Errorf("history of %s: step %+v; want grant %s", st.ID, st.Steps[0], g.ID)
		}
	}
	if got := len(h.site.ran()); got != 3 {
		t.Errorf("ran %d commands, want 3", got)
	}
}

func TestRunsOutsideTheGrantStillAsk(t *testing.T) {
	h, _ := newGrantHarness(t)
	g := h.approveGrant(h.raiseGrant(laptopGrant("30m", 0)), "", 0)
	outside := map[string]run.Request{
		"another namespace":     kubeRun("web", "eks-staging", "scale", "deploy/api", "--replicas", "3"),
		"another context":       kubeRun("api", "eks-prod", "scale", "deploy/api", "--replicas", "3"),
		"a delete":              kubeRun("api", "eks-staging", "delete", "deploy/api-blue"),
		"the default namespace": kubeRun("", "eks-staging", "rollout", "restart", "deploy/api"),
	}
	mixed := kubeRun("api", "eks-staging", "rollout", "restart", "deploy/api")
	mixed.Steps = append(mixed.Steps, run.Step{Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging", Namespace: "api"}, Args: run.Args{"delete", "pod", "api-0"}})
	outside["one step in, one out"] = mixed
	pci := run.Request{Site: run.SitePCI, Summary: "r", Steps: []run.Step{
		{Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging", Namespace: "api"}, Args: run.Args{"scale", "deploy/api", "--replicas", "1"}},
	}}
	outside["pci"] = pci

	for name, r := range outside {
		v := h.offer(r)
		t.Run(name, func(*testing.T) { h.asks(v.ID) })
	}
	if used := h.grantFor(g.ID).Used; used != 0 || len(h.site.ran()) != 0 {
		t.Errorf("used = %d, ran %v; want nothing", used, h.site.ran())
	}
}

func TestAGrantCoversOnlyItsOwnTask(t *testing.T) {
	h, _ := newGrantHarness(t)
	g := h.approveGrant(h.raiseGrant(laptopGrant("30m", 0)), "", 0)
	other := h.offer(kubeRun("api", "eks-staging", "rollout", "restart", "deploy/api"))
	h.daemon.mu.Lock()
	h.daemon.runs[len(h.daemon.runs)-1].TaskID = "t-2"
	h.daemon.mu.Unlock()
	mine := h.offer(kubeRun("api", "eks-staging", "rollout", "restart", "deploy/api"))
	if st := h.settle(mine.ID); st.Steps[0].RunGrantID != g.ID {
		t.Fatalf("the grant's own task: %+v; want it run under %s", st.Steps[0], g.ID)
	}
	h.asks(other.ID)
	if used := h.grantFor(g.ID).Used; used != 1 {
		t.Errorf("used = %d, want 1", used)
	}
}

func TestAGrantDoesNotTakeARunAlreadyWaitingForBen(t *testing.T) {
	h, clock := newGrantHarness(t)
	req := h.raiseGrant(laptopGrant("30m", 0))
	waiting := h.offer(kubeRun("api", "eks-staging", "rollout", "restart", "deploy/api"))
	h.asks(waiting.ID)
	clock.advance(time.Second)
	g := h.approveGrant(req, "", 0)
	later := h.offer(kubeRun("api", "eks-staging", "rollout", "restart", "deploy/api"))
	if st := h.settle(later.ID); st.Steps[0].RunGrantID != g.ID {
		t.Fatalf("a run raised after the grant: %+v; want it run under %s", st.Steps[0], g.ID)
	}
	h.asks(waiting.ID)
	h.shutdown()
	h.svc = h.newService()
	h.svc.now = clock.now
	h.start()
	h.asks(waiting.ID)
	if used := h.grantFor(g.ID).Used; used != 1 {
		t.Errorf("used = %d, want only the later run", used)
	}
}

func TestTheCapStopsFurtherRuns(t *testing.T) {
	h, _ := newGrantHarness(t)
	g := h.approveGrant(h.raiseGrant(laptopGrant("30m", 10)), "", 2)
	for range 2 {
		v := h.offer(kubeRun("api", "eks-staging", "rollout", "restart", "deploy/api"))
		if st := h.settle(v.ID); st.Steps[0].State != StepSucceeded {
			t.Fatalf("a run under the cap: %+v", st.Steps[0])
		}
	}
	h.asks(h.offer(kubeRun("api", "eks-staging", "rollout", "restart", "deploy/api")).ID)
	if used := h.grantFor(g.ID).Used; used != 2 {
		t.Errorf("used = %d, want 2", used)
	}
}

func TestExpiryStopsFurtherRuns(t *testing.T) {
	h, clock := newGrantHarness(t)
	h.approveGrant(h.raiseGrant(laptopGrant("30m", 0)), "10m", 0)
	clock.advance(9 * time.Minute)
	if st := h.settle(h.offer(kubeRun("api", "eks-staging", "scale", "deploy/api", "--replicas", "2")).ID); st.Steps[0].State != StepSucceeded {
		t.Fatalf("a run a minute before expiry: %+v", st.Steps[0])
	}
	clock.advance(time.Minute)
	h.asks(h.offer(kubeRun("api", "eks-staging", "scale", "deploy/api", "--replicas", "2")).ID)
	if v, err := h.svc.Grants(h.ctx); err != nil || len(v.Live) != 0 {
		t.Errorf("live grants after expiry: %+v, %v", v.Live, err)
	}
}

func TestARevokeTakesEffectOnTheNextRun(t *testing.T) {
	h, _ := newGrantHarness(t)
	g := h.approveGrant(h.raiseGrant(laptopGrant("30m", 0)), "", 0)
	if st := h.settle(h.offer(kubeRun("api", "eks-staging", "scale", "deploy/api", "--replicas", "2")).ID); st.Steps[0].RunGrantID != g.ID {
		t.Fatalf("before the revoke: %+v", st.Steps[0])
	}
	revoked, err := h.svc.RevokeGrant(h.ctx, g.ID)
	if err != nil || revoked.RevokedAt.IsZero() || revoked.Used != 1 {
		t.Fatalf("revoke: %+v, %v", revoked, err)
	}
	h.asks(h.offer(kubeRun("api", "eks-staging", "scale", "deploy/api", "--replicas", "2")).ID)
	if _, err := h.svc.RevokeGrant(h.ctx, g.ID); !errors.Is(err, ErrRefused) {
		t.Errorf("revoking again: %v, want refused", err)
	}
	if v, err := h.svc.Grants(h.ctx); err != nil || len(v.Live) != 0 {
		t.Errorf("live grants after the revoke: %+v, %v", v.Live, err)
	}
}

func TestTheCardCanShortenAndLowerButNotRaise(t *testing.T) {
	h, clock := newGrantHarness(t)
	req := h.raiseGrant(laptopGrant("30m", 20))
	v, err := h.svc.Grants(h.ctx)
	if err != nil || len(v.Requests) != 1 {
		t.Fatalf("grants: %+v, %v", v, err)
	}
	st := v.Requests[0]
	if st.Words != "kubectl rollout or scale on deployment by name in namespace api of context eks-staging, on the laptop" || st.Minutes != 30 || st.Digest == "" || st.Problem != "" {
		t.Fatalf("request = %+v", st)
	}
	refusals := []struct {
		digest, duration string
		maxRuns          int
		want             string
	}{
		{st.Digest, "31m", 0, "duration 31m0s is longer than the 30m0s asked for"},
		{st.Digest, "5h", 0, "it must be 1m0s to 4 hours"},
		{st.Digest, "", 21, "max_runs 21 is more than the 20 asked for"},
		{st.Digest, "", -1, "max_runs -1 must be at least 1"},
		{"stale", "", 0, "the digest does not match"},
	}
	for _, r := range refusals {
		_, err := h.svc.ApproveGrant(h.ctx, req, r.digest, r.duration, r.maxRuns)
		if err == nil || !strings.Contains(err.Error(), r.want) {
			t.Errorf("approve %+v: %v, want %q", r, err, r.want)
		}
	}
	g, err := h.svc.ApproveGrant(h.ctx, req, st.Digest, "10m", 5)
	if err != nil {
		t.Fatal(err)
	}
	if g.MaxRuns != 5 || !g.ExpiresAt.Equal(clock.now().Add(10*time.Minute)) {
		t.Errorf("grant = %+v; want 5 runs for 10 minutes", g.Grant)
	}
	if _, err := h.svc.ApproveGrant(h.ctx, req, st.Digest, "", 0); !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrRefused) {
		t.Errorf("approving twice: %v", err)
	}
	if v, _ := h.svc.Grants(h.ctx); len(v.Requests) != 0 || len(v.Live) != 1 {
		t.Errorf("after approval: %+v", v)
	}
}

func TestAGrantTheLaptopRefusesCanOnlyBeDenied(t *testing.T) {
	h, _ := newGrantHarness(t)
	pci := laptopGrant("30m", 0)
	pci.Scope.Site = run.SitePCI
	req := h.raiseGrant(pci)
	v, err := h.svc.Grants(h.ctx)
	if err != nil || len(v.Requests) != 1 || !strings.Contains(v.Requests[0].Problem, "a grant for site pci is refused") || v.Requests[0].Digest != "" {
		t.Fatalf("grants: %+v, %v", v, err)
	}
	if _, err := h.svc.ApproveGrant(h.ctx, req, "", "", 0); !errors.Is(err, ErrRefused) {
		t.Errorf("approve a pci grant: %v, want refused", err)
	}
	if err := h.svc.DenyGrant(h.ctx, req, ""); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("deny with no reason: %v", err)
	}
	if err := h.svc.DenyGrant(h.ctx, req, "PCI writes are never granted"); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ReportGrants(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.daemon.mu.Lock()
	d := h.daemon.decisions[req]
	h.daemon.mu.Unlock()
	if d.Decision != workflow.GrantDenied || d.Reason != "PCI writes are never granted" {
		t.Errorf("reported %+v", d)
	}
}

func TestDecisionsReachTheDaemonOnceItAnswers(t *testing.T) {
	h, clock := newGrantHarness(t)
	h.daemon.mu.Lock()
	h.daemon.decideErr = errors.New("reach the daemon: connection refused")
	h.daemon.mu.Unlock()
	req := h.raiseGrant(laptopGrant("30m", 0))
	g := h.approveGrant(req, "20m", 7)
	if err := h.svc.ReportGrants(h.ctx); err == nil {
		t.Fatal("a report to an unreachable daemon succeeded")
	}
	h.daemon.mu.Lock()
	h.daemon.decideErr = nil
	h.daemon.mu.Unlock()
	if err := h.svc.ReportGrants(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.daemon.mu.Lock()
	d := h.daemon.decisions[req]
	h.daemon.decideErr = &api.Error{Code: api.CodeInvalidParams, Message: "g-1 is already answered"}
	h.daemon.mu.Unlock()
	want := workflow.GrantDecision{Decision: workflow.GrantApproved, RunGrantID: g.ID, ExpiresAt: clock.now().Add(20*time.Minute - time.Second), MaxRuns: 7}
	if d.Decision != want.Decision || d.RunGrantID != want.RunGrantID || !d.ExpiresAt.Equal(want.ExpiresAt) || d.MaxRuns != want.MaxRuns {
		t.Errorf("reported %+v, want %+v", d, want)
	}
	if !h.grantFor(g.ID).Reported {
		t.Error("the grant is not marked reported")
	}
	if err := h.svc.ReportGrants(h.ctx); err != nil {
		t.Errorf("nothing left to report: %v", err)
	}
}

func TestABusyAgentHoldsUpNoOtherGrantDecision(t *testing.T) {
	h, _ := newGrantHarness(t)
	busy := h.raiseGrant(laptopGrant("30m", 0))
	idle := h.raiseGrant(laptopGrant("1h", 0))
	release := make(chan struct{})
	h.daemon.mu.Lock()
	h.daemon.decideBlocks = map[string]chan struct{}{busy: release}
	h.daemon.mu.Unlock()
	h.approveGrant(busy, "", 0)
	h.approveGrant(idle, "", 0)

	decided := func(id string) bool {
		h.daemon.mu.Lock()
		defer h.daemon.mu.Unlock()
		_, ok := h.daemon.decisions[id]
		return ok
	}
	h.waitFor("the idle agent's decision while the busy one waits", func() bool { return decided(idle) })
	again := make(chan error, 1)
	go func() { again <- h.svc.ReportGrants(h.ctx) }()
	close(release)
	if err := <-again; err != nil {
		t.Fatal(err)
	}
	if !decided(busy) {
		t.Error("ReportGrants returned before the busy agent's decision was delivered")
	}
	h.daemon.mu.Lock()
	calls := h.daemon.decideCalls[busy]
	h.daemon.mu.Unlock()
	if calls != 1 {
		t.Errorf("the busy agent's decision was sent %d times; want once", calls)
	}
}

func TestTheBackgroundPassSkipsADecisionBeingSent(t *testing.T) {
	h, _ := newGrantHarness(t)
	busy := h.raiseGrant(laptopGrant("30m", 0))
	release := make(chan struct{})
	defer close(release)
	h.daemon.mu.Lock()
	h.daemon.decideBlocks = map[string]chan struct{}{busy: release}
	h.daemon.mu.Unlock()
	h.approveGrant(busy, "", 0)
	h.waitFor("the busy agent's decision to be in flight", func() bool {
		h.daemon.mu.Lock()
		defer h.daemon.mu.Unlock()
		return h.daemon.decideCalls[busy] == 1
	})
	done := make(chan error, 1)
	go func() { done <- h.svc.reportDecisions(h.ctx, false) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the background pass waited on a decision already being sent")
	}
	h.daemon.mu.Lock()
	calls := h.daemon.decideCalls[busy]
	h.daemon.mu.Unlock()
	if calls != 1 {
		t.Errorf("the decision was sent %d times; want once", calls)
	}
}

func TestADecisionReportedSinceItWasListedIsNotSentAgain(t *testing.T) {
	h, _ := newGrantHarness(t)
	req := h.raiseGrant(laptopGrant("30m", 0))
	g := h.approveGrant(req, "", 0)
	h.waitFor("the decision to be reported", func() bool { return h.grantFor(g.ID).Reported })
	listed := h.grantFor(g.ID)
	listed.Reported = false
	if err := h.svc.reportUnlessReported(h.ctx, listed); err != nil {
		t.Fatal(err)
	}
	h.daemon.mu.Lock()
	calls := h.daemon.decideCalls[req]
	h.daemon.mu.Unlock()
	if calls != 1 {
		t.Errorf("the decision was sent %d times; want once", calls)
	}
}

func TestAGrantSurvivesARestart(t *testing.T) {
	h, clock := newGrantHarness(t)
	g := h.approveGrant(h.raiseGrant(laptopGrant("30m", 0)), "", 0)
	h.shutdown()
	h.svc = h.newService()
	h.svc.now = clock.now
	h.start()
	st := h.settle(h.offer(kubeRun("api", "eks-staging", "rollout", "restart", "deploy/api")).ID)
	if st.Steps[0].State != StepSucceeded || st.Steps[0].RunGrantID != g.ID {
		t.Errorf("after a restart: %+v", st.Steps[0])
	}
	if !h.svc.LiveGrant(run.SiteLaptop) || h.svc.LiveGrant(run.SiteBastion) {
		t.Error("LiveGrant does not see the laptop grant alone")
	}
}

func TestAStepBenLeftOutIsNotTakenOverByAGrant(t *testing.T) {
	h, _ := newGrantHarness(t)
	r := kubeRun("api", "eks-staging", "rollout", "restart", "deploy/api")
	r.Steps = append(r.Steps, r.Steps[0])
	v := h.offer(r)
	st := h.status(v.ID)
	if _, err := h.svc.Approve(h.ctx, v.ID, st.Digest, []int{1}); err != nil {
		t.Fatal(err)
	}
	h.settle(v.ID)
	h.approveGrant(h.raiseGrant(laptopGrant("30m", 0)), "", 0)
	if err := h.svc.Refresh(h.ctx); err != nil {
		t.Fatal(err)
	}
	st = h.status(v.ID)
	if st.Steps[1].State != StepState(store.RunOmitted) || st.Steps[1].RunGrantID != "" {
		t.Errorf("steps %+v; want step 2 left out, as Ben chose", st.Steps)
	}
}

// A grant is checked against the step as composed and resolved once; if the
// target resolves differently by the time the approval is recorded, the
// run waits for Ben rather than recording what the grant never saw.
func TestARunThatResolvesDifferentlyIsNotGranted(t *testing.T) {
	h, _ := newGrantHarness(t)
	g := h.approveGrant(h.raiseGrant(laptopGrant("30m", 0)), "", 0)
	h.site.mu.Lock()
	h.site.drift = true
	h.site.mu.Unlock()
	v := h.offer(kubeRun("api", "eks-staging", "scale", "deploy/api", "--replicas", "2"))
	for range 3 {
		if err := h.svc.Refresh(h.ctx); err != nil {
			t.Fatal(err)
		}
	}
	h.asks(v.ID)
	if used := h.grantFor(g.ID).Used; used != 0 || len(h.site.ran()) != 0 {
		t.Errorf("used = %d, ran %v; want nothing", used, h.site.ran())
	}
}

// A captured value is known only when its step runs, after the grant would
// have matched, so a run that uses one asks Ben.
func TestARunUsingACaptureIsNotGranted(t *testing.T) {
	h, _ := newGrantHarness(t)
	g := h.approveGrant(h.raiseGrant(laptopGrant("30m", 0)), "", 0)
	r := kubeRun("api", "eks-staging", "rollout", "status", "deploy/api")
	r.Steps[0].Capture = map[string]string{"name": ".metadata.name"}
	r.Steps = append(r.Steps, run.Step{
		Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging", Namespace: "api"},
		Args: run.Args{"scale", "deploy/{{name}}", "--replicas", "0"},
	})
	v := h.offer(r)
	h.asks(v.ID)
	if used := h.grantFor(g.ID).Used; used != 0 || len(h.site.ran()) != 0 {
		t.Errorf("used = %d, ran %v; want nothing", used, h.site.ran())
	}
}
