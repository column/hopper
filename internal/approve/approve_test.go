package approve

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/column/hopper/internal/client"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/runlog"
	"github.com/column/hopper/internal/site"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/tailnet"
	"github.com/column/hopper/internal/workflow"
)

type scripted struct {
	stdout, stderr string
	code           int
	// block holds the command until it is cancelled.
	block bool
	// hold holds the command until it is closed.
	hold chan struct{}
	err  error
}

type fakeSite struct {
	name    run.Site
	tailnet tailnet.Name
	// suffix is the MagicDNS suffix of the tailnet its clusters are on.
	suffix string
	ts     *fakeTailscale

	mu       sync.Mutex
	execs    [][]string
	commands []run.Command
	ranOn    []tailnet.Name
	script   []scripted
	account  string
	started  chan struct{}
	// notReady, when set, is why Tailscale cannot serve the site.
	notReady string
	// await, when set, is the site not being up yet.
	await   chan error
	warning string
	// drift, when set, makes every resolve of a kubectl step land on a
	// different server, as if the kubeconfig changed between reads.
	drift    bool
	resolves int
	// unresolvable, when set, is why no step resolves on the site.
	unresolvable string
	// unknownTargets is the bastion before hopper first read its targets:
	// no aws or kubectl step resolves.
	unknownTargets bool
}

func (f *fakeSite) KnowsTargets() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.unknownTargets
}

func (f *fakeSite) Name() run.Site { return f.name }

func (f *fakeSite) Tailnet() tailnet.Name { return f.tailnet }

func (f *fakeSite) Resolve(
	_ context.Context,
	step run.Step,
	cmd run.Command,
) (run.Resolved, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.unresolvable != "" {
		return run.Resolved{}, errors.New(f.unresolvable)
	}
	switch step.Tool {
	case run.ToolScript, run.ToolTerraform:
		return run.Resolved{}, nil
	case run.ToolAWS, run.ToolKubectl:
		if f.unknownTargets {
			return run.Resolved{}, errors.New("hopper has not read the bastion's accounts and contexts yet")
		}
	case run.ToolHTTP:
		return run.Resolved{URL: "https://internalappsproxy-service-live." + f.suffix + cmd.HTTP.ProxyPath()}, nil
	}
	if step.Tool == run.ToolAWS {
		return run.Resolved{AccountID: f.account, AccountName: step.Target.Profile, Role: "ReadOnly", Region: step.Target.Region}, nil
	}
	server := "https://" + step.Target.Context + "." + f.suffix
	if f.drift {
		f.resolves++
		server += fmt.Sprintf(":%d", 6443+f.resolves)
	}
	return run.Resolved{Context: step.Target.Context, Cluster: step.Target.Context, Server: server, Namespace: "default"}, nil
}

func (f *fakeSite) Ready(context.Context) (site.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.notReady != "" {
		return site.Status{Detail: f.notReady, Tailnet: f.tailnet}, nil
	}
	return site.Status{Ready: true}, nil
}

func (f *fakeSite) Await(ctx context.Context) error {
	if f.await == nil {
		return nil
	}
	select {
	case err := <-f.await:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *fakeSite) Warning([]run.Command) string { return f.warning }

func (f *fakeSite) Exec(
	ctx context.Context,
	cmd run.Command,
	out run.Output,
) (run.ExecResult, error) {
	on := f.ts.on()
	f.mu.Lock()
	f.execs = append(f.execs, cmd.Argv)
	f.commands = append(f.commands, cmd)
	f.ranOn = append(f.ranOn, on)
	next := scripted{}
	if len(f.script) > 0 {
		next, f.script = f.script[0], f.script[1:]
	}
	f.mu.Unlock()
	start := time.Now()
	if _, err := fmt.Fprint(out.Stdout, next.stdout); err != nil {
		return run.ExecResult{}, err
	}
	if _, err := fmt.Fprint(out.Stderr, next.stderr); err != nil {
		return run.ExecResult{}, err
	}
	if next.block {
		f.started <- struct{}{}
		<-ctx.Done()
		return run.ExecResult{StartedAt: start, EndedAt: time.Now()}, ctx.Err()
	}
	if next.hold != nil {
		f.started <- struct{}{}
		select {
		case <-next.hold:
		case <-ctx.Done():
			return run.ExecResult{StartedAt: start, EndedAt: time.Now()}, ctx.Err()
		}
	}
	return run.ExecResult{ExitCode: next.code, StartedAt: start, EndedAt: time.Now()}, next.err
}

func (f *fakeSite) ran() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.execs)
}

func (f *fakeSite) tailnets() []tailnet.Name {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ranOn)
}

// fakeTailscale is the laptop's Tailscale: the tailnet it is on, and every
// switch and readiness wait hopper asked for.
type fakeTailscale struct {
	mu       sync.Mutex
	current  tailnet.Name
	state    string
	switches []tailnet.Name
	waited   [][]string
	fail     error
	// failAfter is an error the CLI returns after the switch took effect.
	failAfter  error
	unresolved map[string]bool
	// needsLogin is a tailnet whose profile needs a login, so Tailscale
	// does not run there.
	needsLogin tailnet.Name
	// pauseAt, once set, pauses the next switch to it: the switch closes
	// paused and waits for resume.
	pauseAt        tailnet.Name
	paused, resume chan struct{}
}

func (f *fakeTailscale) Current(context.Context) (tailnet.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return tailnet.Status{Tailnet: f.current, State: f.state}, nil
}

func (f *fakeTailscale) Switch(_ context.Context, name tailnet.Name) error {
	f.mu.Lock()
	if name == f.pauseAt {
		f.pauseAt = ""
		paused, resume := f.paused, f.resume
		f.mu.Unlock()
		close(paused)
		<-resume
		f.mu.Lock()
	}
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	f.switches = append(f.switches, name)
	f.current, f.state = name, "Running"
	if name == f.needsLogin {
		f.state = "NeedsLogin"
	}
	return f.failAfter
}

func (f *fakeTailscale) WaitReady(ctx context.Context, _ tailnet.Name, hosts []string) error {
	f.mu.Lock()
	f.waited = append(f.waited, hosts)
	f.mu.Unlock()
	return f.Resolve(ctx, hosts)
}

func (f *fakeTailscale) Resolve(_ context.Context, hosts []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, host := range hosts {
		if f.unresolved[host] {
			return errors.New(host + " does not resolve yet")
		}
	}
	return nil
}

func (f *fakeTailscale) setResolves(host string, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.unresolved == nil {
		f.unresolved = map[string]bool{}
	}
	f.unresolved[host] = !ok
}

// set is Ben switching the tailnet himself.
func (f *fakeTailscale) set(name tailnet.Name) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.current = name
}

func (f *fakeTailscale) on() tailnet.Name {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.current
}

func (f *fakeTailscale) switched() []tailnet.Name {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.switches)
}

type fakeDaemon struct {
	mu        sync.Mutex
	runs      []workflow.RunView
	grants    []workflow.GrantView
	decisions map[string]workflow.GrantDecision
	decideErr error
	// decideBlocks holds a request's delivery until its channel closes, as an
	// agent that is mid-turn does.
	decideBlocks map[string]chan struct{}
	decideCalls  map[string]int
	// plans are the sealed plan files the devbox keeps, and outputs the
	// outputs, by request ID.
	plans   map[string][]byte
	outputs map[string][]byte
}

func (d *fakeDaemon) PlanFile(_ context.Context, requestID string, _ int) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	data, ok := d.plans[requestID]
	if !ok {
		return nil, fmt.Errorf("plan of %s: %w", requestID, store.ErrNotFound)
	}
	return data, nil
}

func (d *fakeDaemon) RunOutput(_ context.Context, requestID string, _ int) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	data, ok := d.outputs[requestID]
	if !ok {
		return nil, fmt.Errorf("output of %s: %w", requestID, store.ErrNotFound)
	}
	return data, nil
}

func (d *fakeDaemon) UnfinishedRuns(context.Context) ([]workflow.RunView, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.runs), nil
}

func (d *fakeDaemon) OpenGrants(context.Context) ([]workflow.GrantView, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var open []workflow.GrantView
	for _, g := range d.grants {
		if _, decided := d.decisions[g.ID]; !decided {
			open = append(open, g)
		}
	}
	return open, nil
}

func (d *fakeDaemon) DecideGrant(_ context.Context, requestID string, decision workflow.GrantDecision) error {
	d.mu.Lock()
	if d.decideCalls == nil {
		d.decideCalls = map[string]int{}
	}
	d.decideCalls[requestID]++
	block := d.decideBlocks[requestID]
	d.mu.Unlock()
	if block != nil {
		<-block
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.decideErr != nil {
		return d.decideErr
	}
	if d.decisions == nil {
		d.decisions = map[string]workflow.GrantDecision{}
	}
	d.decisions[requestID] = decision
	return nil
}

type harness struct {
	t     *testing.T
	ctx   context.Context
	db    *sql.DB
	log   *runlog.Log
	site  *fakeSite
	pci   *fakeSite
	proxy *fakeSite
	// bastion is on no tailnet of the laptop's, as the real one.
	bastion *fakeSite
	ts      *fakeTailscale
	daemon  *fakeDaemon
	svc     *Service
	dir     string
	stop    context.CancelFunc
	done    chan struct{}
	// clock is the time a grant test moves, if it uses one.
	clock *fakeClock
}

func newHarness(t *testing.T, script ...scripted) *harness {
	t.Helper()
	dir := t.TempDir()
	cursors, err := client.OpenCursors(context.Background(), filepath.Join(dir, "client.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cursors.Close(); err != nil {
			t.Errorf("close cursors: %v", err)
		}
	})
	db := cursors.DB()
	ts := &fakeTailscale{current: tailnet.Main, state: "Running"}
	h := &harness{
		t:       t,
		ctx:     context.Background(),
		db:      db,
		ts:      ts,
		site:    &fakeSite{name: run.SiteLaptop, tailnet: tailnet.Main, suffix: "tail3d4e4.ts.net", ts: ts, script: script, account: "111111111111", started: make(chan struct{}, 1)},
		pci:     &fakeSite{name: run.SitePCI, tailnet: tailnet.PCI, suffix: "tail95b85b.ts.net", ts: ts, account: "767828725818", started: make(chan struct{}, 1)},
		proxy:   &fakeSite{name: run.SiteProxy, tailnet: tailnet.Main, suffix: "tail3d4e4.ts.net", ts: ts, started: make(chan struct{}, 1)},
		bastion: &fakeSite{name: run.SiteBastion, ts: ts, script: script, started: make(chan struct{}, 1)},
		daemon:  &fakeDaemon{},
		dir:     dir,
		log:     runlog.New(db),
	}
	h.svc = h.newService()
	h.start()
	return h
}

func testPlans(t *testing.T) *run.PlanSealer {
	t.Helper()
	plans, err := run.NewPlanSealer([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	return plans
}

func (h *harness) newService() *Service {
	h.t.Helper()
	svc := New(Config{
		DB:             h.db,
		Log:            h.log,
		Daemon:         h.daemon,
		Sites:          []site.Site{h.site, h.pci, h.proxy, h.bastion},
		RunsDir:        filepath.Join(h.dir, "runs"),
		Changed:        func() {},
		Tailscale:      h.ts,
		SwitchRecord:   h.recordPath(),
		Settings:       filepath.Join(h.dir, "settings.json"),
		TailnetChanged: func(TailnetView) {},
		Plans:          testPlans(h.t),
	})
	svc.progress = 10 * time.Millisecond
	svc.switcher.poll = 5 * time.Millisecond
	if err := svc.switcher.load(); err != nil {
		h.t.Fatal(err)
	}
	return svc
}

func (h *harness) start() {
	ctx, cancel := context.WithCancel(h.ctx)
	h.stop, h.done = cancel, make(chan struct{})
	go func() {
		defer close(h.done)
		if err := h.svc.Run(ctx); err != nil {
			h.t.Errorf("run: %v", err)
		}
	}()
	h.t.Cleanup(h.shutdown)
	for {
		h.svc.mu.Lock()
		started := h.svc.base != nil
		h.svc.mu.Unlock()
		if started {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func (h *harness) recordPath() string {
	return filepath.Join(h.dir, "tailnet-switch.json")
}

func (h *harness) shutdown() {
	h.stop()
	<-h.done
}

// offer has the daemon hold a run awaiting approval.
func (h *harness) offer(r run.Request) workflow.RunView {
	h.t.Helper()
	v := workflow.RunView{
		ID:        fmt.Sprintf("r-%d", len(h.daemon.runs)+1),
		TaskID:    "t-1",
		SessionID: "s-1",
		State:     store.RequestOpen,
		CreatedAt: time.Now(),
		Run:       r,
		Outcome:   store.RunPending,
	}
	for i := range r.Steps {
		v.Steps = append(v.Steps, store.Run{ID: fmt.Sprintf("run-%s-%d", v.ID, i+1), RequestID: v.ID, Step: i + 1, State: store.RunPending})
	}
	h.daemon.mu.Lock()
	h.daemon.runs = append(h.daemon.runs, v)
	h.daemon.mu.Unlock()
	return v
}

func (h *harness) status(id string) RunStatus {
	h.t.Helper()
	st, err := h.svc.Get(h.ctx, id)
	if err != nil {
		h.t.Fatalf("get %s: %v", id, err)
	}
	return st
}

// settle waits for the run's approved steps to finish.
func (h *harness) settle(id string) RunStatus {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := h.status(id)
		busy := slices.ContainsFunc(st.Steps, func(ss StepStatus) bool { return ss.State == StepApproved || ss.State == StepRunning })
		if !busy {
			return st
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("run %s did not settle: %+v", id, st.Steps)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (h *harness) states(st RunStatus) []StepState {
	var states []StepState
	for _, ss := range st.Steps {
		states = append(states, ss.State)
	}
	return states
}

func clustersThenNodes() run.Request {
	return run.Request{
		Site:    run.SiteLaptop,
		Summary: "List the staging cluster's nodes",
		Steps: []run.Step{
			{Tool: run.ToolAWS, Target: run.Target{Profile: "staging", Region: "us-west-2"}, Args: run.Args{"eks", "list-clusters"}, Capture: map[string]string{"cluster": ".clusters[0]"}},
			{Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging"}, Args: run.Args{"get", "nodes", "-l", "alpha.eksctl.io/cluster-name={{cluster}}"}},
		},
	}
}

func TestOneApprovalRunsBothStepsWithTheCapturedValue(t *testing.T) {
	h := newHarness(t,
		scripted{stdout: `{"clusters": ["staging-main", "staging-old"]}`},
		scripted{stdout: "NAME          STATUS\nip-10-0-0-1   Ready\n"},
	)
	v := h.offer(clustersThenNodes())

	shown := h.status(v.ID)
	if shown.Next != 1 || shown.Digest == "" || shown.Problem != "" {
		t.Fatalf("shown = next %d, digest %q, problem %q", shown.Next, shown.Digest, shown.Problem)
	}
	if got := shown.Steps[0].Resolved; got == nil || got.AccountID != "111111111111" || got.Role != "ReadOnly" {
		t.Errorf("step 1 resolves to %+v", got)
	}
	if _, err := h.svc.Approve(h.ctx, v.ID, shown.Digest, nil); err != nil {
		t.Fatalf("approve: %v", err)
	}
	st := h.settle(v.ID)

	if want := []StepState{StepSucceeded, StepSucceeded}; !slices.Equal(h.states(st), want) {
		t.Fatalf("states = %v, want %v", h.states(st), want)
	}
	ran := h.site.ran()
	if len(ran) != 2 {
		t.Fatalf("ran %d commands, want 2", len(ran))
	}
	wantSecond := []string{"kubectl", "--context", "eks-staging", "get", "nodes", "-l", "alpha.eksctl.io/cluster-name=staging-main"}
	if !slices.Equal(ran[1], wantSecond) {
		t.Errorf("second command = %q, want %q", ran[1], wantSecond)
	}
	if st.Steps[1].Summary != "NAME          STATUS\nip-10-0-0-1   Ready" || *st.Steps[1].ExitCode != 0 {
		t.Errorf("step 2 = exit %v, summary %q", st.Steps[1].ExitCode, st.Steps[1].Summary)
	}
	stdout, err := os.ReadFile(filepath.Join(h.dir, "runs", v.ID, "step-1.stdout"))
	if err != nil || !strings.Contains(string(stdout), "staging-main") {
		t.Errorf("step 1 stdout file = %q, %v", stdout, err)
	}
	entries, err := h.log.ListRequest(h.ctx, v.ID)
	if err != nil || len(entries) != 2 || entries[0].Digest != shown.Digest || !slices.Equal(entries[1].Argv, wantSecond) {
		t.Errorf("run log = %+v, %v", entries, err)
	}
	if _, err := h.svc.Approve(h.ctx, v.ID, shown.Digest, nil); !errors.Is(err, ErrRefused) {
		t.Errorf("approve again: %v; want it refused", err)
	}
}

func TestADigestThatDoesNotMatchIsRefused(t *testing.T) {
	h := newHarness(t)
	v := h.offer(clustersThenNodes())
	shown := h.status(v.ID)

	_, err := h.svc.Approve(h.ctx, v.ID, strings.Repeat("0", 64), nil)
	if !errors.Is(err, ErrDigestMismatch) || !errors.Is(err, ErrRefused) {
		t.Errorf("approve with another digest: %v; want ErrDigestMismatch", err)
	}

	h.site.mu.Lock()
	h.site.account = "222222222222"
	h.site.mu.Unlock()
	if _, err := h.svc.Approve(h.ctx, v.ID, shown.Digest, nil); !errors.Is(err, ErrDigestMismatch) {
		t.Errorf("approve after the profile moved to another account: %v; want ErrDigestMismatch", err)
	}
	if ran := h.site.ran(); len(ran) != 0 {
		t.Errorf("ran %q after refusals", ran)
	}
	decided, err := h.svc.approvals(h.ctx, v.ID)
	if err != nil || len(decided) != 0 {
		t.Errorf("approvals = %+v, %v; want none recorded", decided, err)
	}
	if st := h.status(v.ID); st.Next != 1 {
		t.Errorf("next = %d; want the run still awaiting approval", st.Next)
	}
}

func TestAFailingFirstStepSkipsTheSecond(t *testing.T) {
	h := newHarness(t, scripted{stderr: "An error occurred (ExpiredToken)\n", code: 254})
	v := h.offer(clustersThenNodes())

	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, nil); err != nil {
		t.Fatal(err)
	}
	st := h.settle(v.ID)
	if st.Steps[0].State != StepState(store.RunFailed) || *st.Steps[0].ExitCode != 254 || !strings.Contains(st.Steps[0].Summary, "ExpiredToken") {
		t.Errorf("step 1 = %+v", st.Steps[0])
	}
	if len(h.site.ran()) != 1 || st.Next != 0 || st.Steps[1].State != StepState(store.RunSkipped) {
		t.Errorf("ran %q, next %d, step 2 %s; want step 2 never run", h.site.ran(), st.Next, st.Steps[1].State)
	}
}

func TestACaptureThatIsNotInTheOutputFailsTheStep(t *testing.T) {
	h := newHarness(t, scripted{stdout: `{"clusters": []}`})
	v := h.offer(clustersThenNodes())

	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, nil); err != nil {
		t.Fatal(err)
	}
	st := h.settle(v.ID)
	if st.Steps[0].State != StepState(store.RunFailed) || !strings.Contains(st.Steps[0].Summary, "hopper: the command succeeded, but capture cluster: .clusters[0] is not in the output") {
		t.Errorf("step 1 = %s %q", st.Steps[0].State, st.Steps[0].Summary)
	}
	if len(h.site.ran()) != 1 {
		t.Errorf("ran %q; want only step 1", h.site.ran())
	}
}

func TestACapturedValueCannotSetTheTarget(t *testing.T) {
	h := newHarness(t, scripted{stdout: `{"clusters": ["--context=eks-prod"]}`})
	r := clustersThenNodes()
	r.Steps[1].Args = run.Args{"get", "nodes", "{{cluster}}"}
	v := h.offer(r)

	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, nil); err != nil {
		t.Fatal(err)
	}
	st := h.settle(v.ID)
	if st.Steps[1].State != StepState(store.RunFailed) || !strings.Contains(st.Steps[1].Summary, "sets --context") {
		t.Errorf("step 2 = %s %q; want it failed before running", st.Steps[1].State, st.Steps[1].Summary)
	}
	if len(h.site.ran()) != 1 {
		t.Errorf("ran %q; want the smuggled step never run", h.site.ran())
	}
}

// TestACapturedDepotRunIDIsCheckedBeforeTheRetry: the run ID depot ci retry
// reads comes from Depot's JSON, so once filled in it goes through the same
// check as an ID the agent wrote, and a flag or a split value never runs.
func TestACapturedDepotRunIDIsCheckedBeforeTheRetry(t *testing.T) {
	for _, bad := range []string{"--token=x", "abc def", "--org", "kc6x4dhxrn --org=other", "{{run_id}}", ""} {
		t.Run(bad, func(t *testing.T) {
			out, _ := json.Marshal(map[string]any{"run": map[string]any{"run_id": bad}})
			h := newHarness(t, scripted{stdout: string(out)}, scripted{stdout: "retried"})
			org := run.Target{Org: "zplb3wf156"}
			v := h.offer(run.Request{
				Site:    run.SiteLaptop,
				Summary: "Rerun the failed checks on PR #1",
				Steps: []run.Step{
					{Title: "Find the Depot run", Tool: run.ToolDepot, Target: org, Args: run.Args{"ci", "workflow", "show", "k1d8btm9gw", "--output", "json"},
						Capture: map[string]string{"run_id": ".run.run_id"}},
					{Title: "Rerun the failed Depot jobs", Tool: run.ToolDepot, Target: org,
						Args: run.Args{"ci", "retry", "{{run_id}}", "--failed", "--workflow", "k1d8btm9gw"}},
				},
			})
			if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, nil); err != nil {
				t.Fatal(err)
			}
			st := h.settle(v.ID)
			if st.Steps[1].State != StepState(store.RunFailed) || !strings.Contains(st.Steps[1].Summary, "compose the step with its captured values") {
				t.Errorf("step 2 = %s %q; want it failed before running", st.Steps[1].State, st.Steps[1].Summary)
			}
			if ran := h.site.ran(); len(ran) != 1 {
				t.Errorf("ran %q; want only the workflow show", ran)
			}
		})
	}
}

// threeSteps is three steps with no captures between them.
func threeSteps() run.Request {
	r := clustersThenNodes()
	r.Steps[0].Capture = nil
	r.Steps[1] = run.Step{Title: "List the pods", Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging"}, Args: run.Args{"get", "pods"}}
	r.Steps = append(r.Steps, run.Step{Title: "List the services", Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging"}, Args: run.Args{"get", "services"}})
	return r
}

func TestALeftOutStepNeverRuns(t *testing.T) {
	h := newHarness(t, scripted{stdout: "{}"}, scripted{stdout: "services"})
	v := h.offer(threeSteps())

	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, []int{1, 3}); err != nil {
		t.Fatal(err)
	}
	st := h.settle(v.ID)
	if want := []StepState{StepSucceeded, StepState(store.RunOmitted), StepSucceeded}; !slices.Equal(h.states(st), want) {
		t.Fatalf("states = %v, want %v", h.states(st), want)
	}
	ran := h.site.ran()
	if len(ran) != 2 || slices.Contains(ran[0], "pods") || slices.Contains(ran[1], "pods") || !slices.Contains(ran[1], "services") {
		t.Errorf("ran %q; want steps 1 and 3, never step 2", ran)
	}
	if st.Steps[1].Summary != omittedNote || st.Next != 0 {
		t.Errorf("step 2 = %+v, next %d; want it left out with nothing left to decide", st.Steps[1], st.Next)
	}
	if _, err := h.svc.Approve(h.ctx, v.ID, st.Digest, []int{2}); !errors.Is(err, ErrRefused) {
		t.Errorf("approving the left-out step afterwards: %v; want it refused", err)
	}
	entries, err := h.log.ListRequest(h.ctx, v.ID)
	if err != nil || len(entries) != 3 || entries[1].State != store.RunOmitted || !entries[1].StartedAt.IsZero() {
		t.Errorf("run log = %+v, %v; want step 2 left out, never started", entries, err)
	}
}

func TestApprovingRefusesASelectionThatCannotRun(t *testing.T) {
	h := newHarness(t)
	v := h.offer(clustersThenNodes())
	digest := h.status(v.ID).Digest
	tests := []struct {
		name  string
		steps []int
		want  string
	}{
		{"a step that uses a value only a left-out step captures", []int{2}, "step 2 uses {{cluster}}, which step 1 captures"},
		{"a step the run does not have", []int{1, 3}, "step 3 is not one awaiting approval"},
		{"step 0", []int{0}, "step 0 is not one awaiting approval"},
		{"an empty selection", []int{}, "select at least one step"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := h.svc.Approve(h.ctx, v.ID, digest, tt.steps)
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v; want refused with %q", err, tt.want)
			}
		})
	}
	if st := h.status(v.ID); st.Next != 1 || len(h.site.ran()) != 0 {
		t.Errorf("after refusals: next %d, ran %q; want nothing decided or run", st.Next, h.site.ran())
	}
}

func TestALaterCaptureStandsInForALeftOutOne(t *testing.T) {
	h := newHarness(t, scripted{stdout: `{"clusters": ["staging-main"]}`}, scripted{stdout: "ok"})
	r := clustersThenNodes()
	r.Steps = append([]run.Step{r.Steps[0]}, r.Steps...)
	v := h.offer(r)
	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, []int{2, 3}); err != nil {
		t.Fatalf("approve steps 2 and 3, where step 2 captures what step 3 uses: %v", err)
	}
	st := h.settle(v.ID)
	if want := []StepState{StepState(store.RunOmitted), StepSucceeded, StepSucceeded}; !slices.Equal(h.states(st), want) {
		t.Errorf("states = %v, want %v", h.states(st), want)
	}
}

func TestAConfigChangeStopsASelectedStepAfterALeftOutOne(t *testing.T) {
	hold := make(chan struct{})
	h := newHarness(t, scripted{stdout: "{}", hold: hold}, scripted{stdout: "ok"})
	r := threeSteps()
	r.Steps[2] = r.Steps[0]
	v := h.offer(r)
	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, []int{1, 3}); err != nil {
		t.Fatal(err)
	}
	<-h.site.started
	h.site.mu.Lock()
	h.site.account = "222222222222"
	h.site.mu.Unlock()
	close(hold)

	st := h.settle(v.ID)
	if st.Steps[2].State != StepState(store.RunFailed) || !strings.Contains(st.Steps[2].Summary, "no longer resolves to what was approved") {
		t.Errorf("step 3 = %s %q; want it failed before running", st.Steps[2].State, st.Steps[2].Summary)
	}
	if len(h.site.ran()) != 1 {
		t.Errorf("ran %q; want only step 1", h.site.ran())
	}
}

func TestDenyRecordsTheReasonAndRunsNothing(t *testing.T) {
	h := newHarness(t)
	v := h.offer(clustersThenNodes())

	if _, err := h.svc.Deny(h.ctx, v.ID, ""); err == nil {
		t.Error("denied with no reason")
	}
	st, err := h.svc.Deny(h.ctx, v.ID, "Use the read-only profile")
	if err != nil {
		t.Fatal(err)
	}
	if st.Steps[0].State != StepState(store.RunDenied) || st.Steps[0].Summary != "Use the read-only profile" || st.Next != 0 {
		t.Errorf("after deny = %+v", st)
	}
	if _, err := h.svc.Approve(h.ctx, v.ID, st.Digest, nil); !errors.Is(err, ErrRefused) {
		t.Errorf("approve after deny: %v; want it refused", err)
	}
	unreported, err := h.log.ListUnreported(h.ctx)
	if err != nil || len(unreported) != 1 || unreported[0].Report().State != store.RunDenied {
		t.Errorf("unreported = %+v, %v; want the denial to report", unreported, err)
	}
	if len(h.site.ran()) != 0 {
		t.Errorf("ran %q", h.site.ran())
	}
}

func TestARunThisLaptopCannotResolveCanOnlyBeDenied(t *testing.T) {
	h := newHarness(t)
	h.bastion.mu.Lock()
	h.bastion.unresolvable = "hopper has not read the bastion's accounts and contexts yet"
	h.bastion.mu.Unlock()
	r := clustersThenNodes()
	r.Site = run.SiteBastion
	v := h.offer(r)

	st := h.status(v.ID)
	if st.Problem == "" || st.Digest != "" || st.Next != 1 {
		t.Fatalf("status = problem %q, digest %q, next %d", st.Problem, st.Digest, st.Next)
	}
	if _, err := h.svc.Approve(h.ctx, v.ID, "", nil); !errors.Is(err, ErrRefused) {
		t.Errorf("approve: %v; want it refused", err)
	}
	if _, err := h.svc.Deny(h.ctx, v.ID, "No bastion yet"); err != nil {
		t.Errorf("deny: %v", err)
	}
}

func TestStoppingMidStepMarksItUnknown(t *testing.T) {
	h := newHarness(t, scripted{stdout: "half", block: true})
	v := h.offer(clustersThenNodes())

	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, nil); err != nil {
		t.Fatal(err)
	}
	<-h.site.started
	h.shutdown()

	e, err := h.log.Get(h.ctx, v.Steps[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if e.State != store.RunUnknown || e.ExitCode != nil || !strings.Contains(e.Summary, "whether it took effect is unknown") {
		t.Errorf("entry = %s exit %v %q; want unknown", e.State, e.ExitCode, e.Summary)
	}
	if len(h.site.ran()) != 1 {
		t.Errorf("ran %q; want step 2 never run", h.site.ran())
	}
}

func TestRecoverMarksACrashedStepUnknownAndNeverRunsAgain(t *testing.T) {
	h := newHarness(t)
	crashed := h.offer(clustersThenNodes())
	between := h.offer(clustersThenNodes())
	h.shutdown()

	// One run crashed mid-step 1; the other between its approved steps.
	approve := func(v workflow.RunView, states ...store.RunState) {
		var (
			decisions []approval
			entries   []runlog.Entry
		)
		for i, state := range states {
			decisions = append(decisions, approval{RequestID: v.ID, TaskID: "t-1", Site: "laptop", Step: i + 1, RunID: v.Steps[i].ID, Digest: "d", Decision: Approved, Run: v.Run, At: time.Now()})
			entries = append(entries, runlog.Entry{RunID: v.Steps[i].ID, RequestID: v.ID, TaskID: "t-1", Step: i + 1, Site: "laptop", Digest: "d", State: state, Summary: "partial"})
		}
		if err := h.svc.record(h.ctx, decisions, entries, nil); err != nil {
			t.Fatal(err)
		}
	}
	approve(crashed, store.RunRunning, store.RunApproved)
	approve(between, store.RunSucceeded, store.RunApproved)

	h.svc = h.newService()
	if err := h.svc.Recover(h.ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	h.start()

	first := h.status(crashed.ID)
	if want := []StepState{StepState(store.RunUnknown), StepState(store.RunSkipped)}; !slices.Equal(h.states(first), want) || first.Next != 0 {
		t.Errorf("crashed run = %v next %d, want %v and nothing to approve", h.states(first), first.Next, want)
	}
	if !strings.Contains(first.Steps[0].Summary, "partial\nhopper: hopper up stopped while this step ran") {
		t.Errorf("crashed step summary = %q", first.Steps[0].Summary)
	}
	second := h.status(between.ID)
	if want := []StepState{StepSucceeded, StepState(store.RunSkipped)}; !slices.Equal(h.states(second), want) || second.Next != 0 {
		t.Errorf("run stopped between steps = %v next %d, want %v", h.states(second), second.Next, want)
	}
	time.Sleep(50 * time.Millisecond)
	if ran := h.site.ran(); len(ran) != 0 {
		t.Errorf("ran %q after a restart; want nothing", ran)
	}
	unreported, err := h.log.ListUnreported(h.ctx)
	if err != nil || len(unreported) != 4 {
		t.Errorf("unreported = %d entries, %v; want every step's latest state", len(unreported), err)
	}
}

func TestTheDaemonCannotChangeAnApprovedRun(t *testing.T) {
	hold := make(chan struct{})
	h := newHarness(t, scripted{stdout: `{"clusters": ["staging-main"]}`, hold: hold}, scripted{stdout: "ok"})
	v := h.offer(clustersThenNodes())
	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, nil); err != nil {
		t.Fatal(err)
	}
	<-h.site.started

	h.daemon.mu.Lock()
	swapped := clustersThenNodes()
	swapped.Steps[1].Args = run.Args{"delete", "nodes", "--all"}
	h.daemon.runs[0].Run = swapped
	h.daemon.mu.Unlock()
	if err := h.svc.Refresh(h.ctx); err != nil {
		t.Fatal(err)
	}
	close(hold)

	st := h.settle(v.ID)
	if want := []StepState{StepSucceeded, StepSucceeded}; !slices.Equal(h.states(st), want) {
		t.Fatalf("states = %v, want %v", h.states(st), want)
	}
	if got := h.site.ran()[1]; !slices.Contains(got, "get") || slices.Contains(got, "delete") {
		t.Errorf("step 2 ran %q; want the approved command", got)
	}
}

func TestAConfigChangeBetweenStepsStopsTheRun(t *testing.T) {
	hold := make(chan struct{})
	h := newHarness(t, scripted{stdout: `{"clusters": ["staging-main"]}`, hold: hold}, scripted{stdout: "ok"})
	r := clustersThenNodes()
	r.Steps[1] = r.Steps[0]
	r.Steps[1].Capture = nil
	v := h.offer(r)
	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, nil); err != nil {
		t.Fatal(err)
	}
	<-h.site.started
	h.site.mu.Lock()
	h.site.account = "222222222222"
	h.site.mu.Unlock()
	close(hold)

	st := h.settle(v.ID)
	if st.Steps[1].State != StepState(store.RunFailed) || !strings.Contains(st.Steps[1].Summary, "no longer resolves to what was approved") {
		t.Errorf("step 2 = %s %q; want it failed before running", st.Steps[1].State, st.Steps[1].Summary)
	}
	if len(h.site.ran()) != 1 {
		t.Errorf("ran %q; want only step 1", h.site.ran())
	}
}

func TestADecisionIsNotKeptWithoutItsRunLogEntry(t *testing.T) {
	h := newHarness(t)
	v := h.offer(clustersThenNodes())
	if err := h.log.Create(h.ctx, runlog.Entry{RunID: v.Steps[0].ID, RequestID: "r-other", TaskID: "t-1", Step: 1, Site: "laptop", State: store.RunSucceeded}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Deny(h.ctx, v.ID, "no"); err == nil {
		t.Fatal("deny succeeded though its run log entry could not be written")
	}
	decided, err := h.svc.approvals(h.ctx, v.ID)
	if err != nil || len(decided) != 0 {
		t.Errorf("approvals = %+v, %v; want the denial rolled back with its entry", decided, err)
	}
}

func TestAnApprovedStepWaitsForItsSiteAndFailsIfBenDeclinesToStartIt(t *testing.T) {
	h := newHarness(t)
	h.site.await = make(chan error)
	v := h.offer(clustersThenNodes())
	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if st := h.status(v.ID); st.Steps[0].State != StepApproved || len(h.site.ran()) != 0 {
		t.Fatalf("while the site is down: step 1 %s, ran %q; want it approved and waiting", st.Steps[0].State, h.site.ran())
	}
	h.site.await <- site.ErrBastionDeclined
	st := h.settle(v.ID)
	if want := []StepState{StepState(store.RunFailed), StepState(store.RunSkipped)}; !slices.Equal(h.states(st), want) {
		t.Errorf("states = %v, want %v", h.states(st), want)
	}
	if !strings.Contains(st.Steps[0].Summary, "the bastion was not started") || len(h.site.ran()) != 0 {
		t.Errorf("summary %q, ran %q", st.Steps[0].Summary, h.site.ran())
	}
}

func TestAStepWhoseOutcomeTheSiteLostEndsUnknown(t *testing.T) {
	h := newHarness(t, scripted{stdout: "half", err: fmt.Errorf("%w: the bastion it ran on has stopped", run.ErrOutcomeUnknown)})
	v := h.offer(clustersThenNodes())
	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, nil); err != nil {
		t.Fatal(err)
	}
	st := h.settle(v.ID)
	if st.Steps[0].State != StepState(store.RunUnknown) || st.Steps[0].ExitCode != nil {
		t.Fatalf("step 1 = %s exit %v; want unknown", st.Steps[0].State, st.Steps[0].ExitCode)
	}
	if !strings.Contains(st.Steps[0].Summary, "half") || !strings.Contains(st.Steps[0].Summary, "never runs it again") {
		t.Errorf("summary = %q", st.Steps[0].Summary)
	}
}

func TestTheSitesWarningIsShownBeforeApproval(t *testing.T) {
	h := newHarness(t)
	h.site.warning = "The bastion stops for good in 4 minutes"
	v := h.offer(clustersThenNodes())
	if st := h.status(v.ID); st.Warning != h.site.warning {
		t.Errorf("warning = %q", st.Warning)
	}
}

func TestQuiesceWaitsForARunAndThenRefusesNewOnes(t *testing.T) {
	h := newHarness(t)
	if !h.svc.Quiesce() {
		t.Fatal("quiesce with nothing running = false")
	}
	v := h.offer(clustersThenNodes())
	if _, err := h.svc.Approve(h.ctx, v.ID, h.status(v.ID).Digest, nil); err == nil || !strings.Contains(err.Error(), "restarting") {
		t.Errorf("approve while quiesced: %v; want it refused until hopper up restarts", err)
	}
	if ran := h.site.ran(); len(ran) != 0 {
		t.Errorf("ran %q while quiesced", ran)
	}
	h.svc.mu.Lock()
	h.svc.quiesced = false
	h.svc.active[v.ID] = true
	h.svc.mu.Unlock()
	if h.svc.Quiesce() {
		t.Error("quiesce with a run executing = true")
	}
}
