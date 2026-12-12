// Package approve holds the runs the daemon asks the laptop to run, binds
// Ben's approval to exactly the commands he was shown, and runs the approved
// steps. The devbox can propose a run; only this package, on the laptop,
// decides one.
package approve

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/runlog"
	"github.com/column/hopper/internal/site"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/tailnet"
	"github.com/column/hopper/internal/validate"
	"github.com/column/hopper/internal/workflow"
)

const (
	progressInterval = 3 * time.Second
	refreshInterval  = time.Minute
)

var (
	ErrNotFound = errors.New("no such run on this laptop")
	ErrRefused  = errors.New("refused")
	// ErrDigestMismatch means what the caller showed Ben is not what would
	// run now: the request, a config it resolves against, or the code that
	// composes it changed.
	ErrDigestMismatch = &refusal{"the digest does not match the run as composed and resolved now; show it again before approving"}
)

type refusal struct{ msg string }

func (r *refusal) Error() string { return r.msg }

func (r *refusal) Is(target error) bool { return target == ErrRefused }

func refused(format string, args ...any) error {
	return &refusal{fmt.Sprintf(format, args...)}
}

type Daemon interface {
	UnfinishedRuns(ctx context.Context) ([]workflow.RunView, error)
	PlanFile(ctx context.Context, requestID string, step int) ([]byte, error)
	RunOutput(ctx context.Context, requestID string, step int) ([]byte, error)
	OpenGrants(ctx context.Context) ([]workflow.GrantView, error)
	DecideGrant(ctx context.Context, requestID string, d workflow.GrantDecision) error
}

type Config struct {
	DB      *sql.DB
	Log     *runlog.Log
	Daemon  Daemon
	Sites   []site.Site
	RunsDir string
	// Changed is called whenever the run log changes, to report it.
	Changed   func()
	Tailscale Tailscale
	// SwitchRecord is the file that remembers a tailnet switch hopper made,
	// and Settings the file that keeps whether it asks first.
	SwitchRecord string
	Settings     string
	// TailnetChanged is called with the tailnet view whenever it changes.
	TailnetChanged func(TailnetView)
	// PCIAllowlist starts a pci run whose every step is on the allow table
	// without a card.
	PCIAllowlist bool
	// GrantsChanged is called whenever a grant or grant request changes.
	GrantsChanged func()
	// Plans seals terraform plan files for the devbox to keep, and opens
	// them for an apply.
	Plans *run.PlanSealer
}

type StepState string

const (
	StepAwaiting  StepState = "awaiting approval"
	StepApproved            = StepState(store.RunApproved)
	StepRunning             = StepState(store.RunRunning)
	StepSucceeded           = StepState(store.RunSucceeded)
)

// RunStatus is a run as this laptop sees it: composed and resolved here, with
// the digest an approval must carry, and each step's decision and outcome.
type RunStatus struct {
	ID        string    `json:"id"`
	TaskID    string    `json:"task_id"`
	SessionID string    `json:"session_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// DecidedAt is set on a past run: when Ben first decided it.
	DecidedAt time.Time `json:"decided_at,omitzero"`
	Site      run.Site  `json:"site"`
	// Tailnet is the tailnet the site needs.
	Tailnet tailnet.Name `json:"tailnet,omitempty"`
	// Waiting says why approved steps have not started: the tailnet they
	// need, and what hopper is waiting for to reach it.
	Waiting string `json:"waiting,omitempty"`
	// Switch is the tailnet switch this run waits for, if Ben must confirm it.
	Switch  *PendingSwitch `json:"switch,omitempty"`
	Summary string         `json:"summary"`
	Digest  string         `json:"digest,omitempty"`
	// Problem is why this laptop cannot run it, such as a profile missing
	// from its AWS config. Such a run can only be denied.
	Problem string `json:"problem,omitempty"`
	// Warning is what Ben should know before approving the steps left, such
	// as the bastion's hour ending.
	Warning string `json:"warning,omitempty"`
	// Next is the step awaiting Ben's decision, or 0 if none is.
	Next  int          `json:"next"`
	Steps []StepStatus `json:"steps"`
}

type StepStatus struct {
	Step     int               `json:"step"`
	Title    string            `json:"title,omitempty"`
	RunID    string            `json:"run_id"`
	Tool     run.Tool          `json:"tool"`
	Action   string            `json:"action,omitempty"`
	Argv     []string          `json:"argv,omitempty"`
	Resolved *run.Resolved     `json:"resolved,omitempty"`
	Capture  map[string]string `json:"capture,omitempty"`
	// Uses are the names this step reads from earlier steps' captures.
	Uses      []string  `json:"uses,omitempty"`
	State     StepState `json:"state"`
	ExitCode  *int      `json:"exit_code,omitempty"`
	StartedAt time.Time `json:"started_at,omitzero"`
	EndedAt   time.Time `json:"ended_at,omitzero"`
	Summary   string    `json:"summary,omitempty"`
	OutputDir string    `json:"output_dir,omitempty"`
	// Reported is whether the daemon has this step's latest state.
	Reported bool `json:"reported"`
	// Decision is how the step was decided: approved, denied, omitted or
	// allowlisted.
	Decision string `json:"decision,omitempty"`
	// Script and HTTP show a script step in full and an http step's call.
	Script *run.ScriptView `json:"script,omitempty"`
	HTTP   *run.HTTPView   `json:"http,omitempty"`
	// NeverGrantable is a step no grant can cover, so Ben approves it each
	// time.
	NeverGrantable bool `json:"never_grantable,omitempty"`
	// Withheld is a pci step whose summary looked like it held a card
	// number or a credential, so the daemon was not sent it.
	Withheld bool `json:"withheld,omitempty"`
	// RunGrantID is the grant that approved the step, if one did.
	RunGrantID string `json:"run_grant_id,omitempty"`
	// Plan is the saved plan a terraform apply applies, with the end of
	// the plan's output.
	Plan *PlanView `json:"plan,omitempty"`
}

type PlanView struct {
	Run    string `json:"run"`
	Step   int    `json:"step"`
	SHA256 string `json:"sha256"`
	// Output is what the plan printed, as the devbox keeps it. Cut is
	// whether its start is gone, the output being over the devbox's limit.
	Output string `json:"output"`
	Cut    bool   `json:"cut,omitempty"`
}

type Service struct {
	db       *sql.DB
	log      *runlog.Log
	daemon   Daemon
	sites    map[run.Site]site.Site
	runsDir  string
	changed  func()
	now      func() time.Time
	progress time.Duration
	refresh  chan struct{}
	switcher *switcher
	// pciAllowlist is Ben's setting that lets allow-table pci runs start
	// without a card.
	pciAllowlist bool

	grantsChanged func()
	grantReports  chan struct{}

	executions sync.WaitGroup
	refreshMu  sync.Mutex

	plans       *run.PlanSealer
	pmu         sync.Mutex
	planOutputs map[run.PlanRef]string
	planErrors  map[run.PlanRef]string

	gmu           sync.Mutex
	grantRequests map[string]workflow.GrantView
	// reporting is the grant requests whose decision is being delivered.
	reporting map[string]*grantReport

	mu sync.Mutex
	// base is the lifetime of Run, which executions run under.
	base   context.Context
	held   map[string]workflow.RunView
	active map[string]bool
	// quiesced stops runs from starting while hopper up restarts.
	quiesced bool
}

func New(cfg Config) *Service {
	sites := map[run.Site]site.Site{}
	for _, st := range cfg.Sites {
		sites[st.Name()] = st
	}
	return &Service{
		db:       cfg.DB,
		log:      cfg.Log,
		daemon:   cfg.Daemon,
		sites:    sites,
		runsDir:  cfg.RunsDir,
		changed:  cfg.Changed,
		now:      time.Now,
		progress: progressInterval,
		refresh:  make(chan struct{}, 1),
		switcher: newSwitcher(cfg.Tailscale, cfg.SwitchRecord, cfg.Settings, cfg.TailnetChanged, cfg.Changed),
		held:     map[string]workflow.RunView{},
		active:   map[string]bool{},

		pciAllowlist:  cfg.PCIAllowlist,
		grantsChanged: orNothing(cfg.GrantsChanged),
		grantReports:  make(chan struct{}, 1),
		grantRequests: map[string]workflow.GrantView{},
		reporting:     map[string]*grantReport{},
		plans:         cfg.Plans,
		planOutputs:   map[run.PlanRef]string{},
		planErrors:    map[run.PlanRef]string{},
	}
}

func orNothing(f func()) func() {
	if f == nil {
		return func() {}
	}
	return f
}

// Wake asks for the held runs to be read from the daemon again.
// Quiesce is for a restart of hopper up: when no run is executing (a run
// holds its tailnet only while it executes), it stops any more from starting
// and reports true. Otherwise it changes nothing.
func (s *Service) Quiesce() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.active) > 0 {
		return false
	}
	s.quiesced = true
	return true
}

func (s *Service) Wake() {
	select {
	case s.refresh <- struct{}{}:
	default:
	}
}

// Run keeps the held runs current, switches tailnets for them, and is the
// lifetime of every execution: when ctx ends, running commands are killed,
// their steps end unknown, and a tailnet switch hopper made is undone.
func (s *Service) Run(ctx context.Context) error {
	s.mu.Lock()
	s.base = ctx
	s.mu.Unlock()
	var switching, reporting sync.WaitGroup
	switching.Go(func() { s.switcher.run(ctx) })
	reporting.Go(func() { s.reportGrants(ctx) })
	defer func() {
		s.executions.Wait()
		switching.Wait()
		reporting.Wait()
		s.switcher.undo(context.WithoutCancel(ctx))
	}()
	ticker := time.NewTicker(refreshInterval)
	defer ticker.Stop()
	for {
		if err := s.refreshGrantRequests(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("read run grant requests from the daemon", "err", err)
		}
		if err := s.Refresh(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("read runs from the daemon", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.refresh:
		case <-ticker.C:
		}
	}
}

// Refresh holds every run the daemon still has unfinished. A run the daemon
// has finished stays held if this laptop decided any of it, so its outcome
// can still be read here. Once Ben decides any step of a run, it is held as
// he was shown it, whatever the daemon sends later. A run a live grant
// covers is approved and started here.
func (s *Service) Refresh(ctx context.Context) error {
	// One refresh at a time, so an older read of the daemon's runs never
	// replaces a newer one.
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	runs, err := s.daemon.UnfinishedRuns(ctx)
	if err != nil {
		return err
	}
	s.fetchPlanOutputs(ctx, runs)
	s.mu.Lock()
	defer s.mu.Unlock()
	candidates := maps.Clone(s.held)
	offered := map[string]bool{}
	for _, v := range runs {
		candidates[v.ID] = v
		offered[v.ID] = true
	}
	held := map[string]workflow.RunView{}
	var undecided []string
	for id, v := range candidates {
		decided, err := s.approvals(ctx, id)
		if err != nil {
			return err
		}
		switch {
		case len(decided) > 0:
			held[id] = pin(v, decided)
		case offered[id]:
			held[id] = v
			undecided = append(undecided, id)
		}
	}
	if err := s.noteSeen(ctx, undecided); err != nil {
		return err
	}
	s.held = held
	for _, id := range undecided {
		if err := s.allowlist(ctx, id); err != nil {
			slog.Error("start an allowlisted pci run", "request", id, "err", err)
		}
	}
	if err := s.startPlanReads(ctx); err != nil {
		return err
	}
	return s.grantRuns(ctx)
}

// pin puts back the run as Ben was shown it when he made his first
// decision, and the step IDs he decided, in place of what the daemon sent.
func pin(v workflow.RunView, decided map[int]approval) workflow.RunView {
	first := slices.Min(slices.Collect(maps.Keys(decided)))
	v.Run = decided[first].Run
	v.Steps = slices.Clone(v.Steps)
	for step, a := range decided {
		if step-1 < len(v.Steps) {
			v.Steps[step-1].ID = a.RunID
		}
	}
	return v
}

// List returns the held runs, oldest first.
func (s *Service) List(ctx context.Context) ([]RunStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	statuses := make([]RunStatus, 0, len(s.held))
	for _, v := range s.held {
		st, err := s.status(ctx, v)
		if err != nil {
			return nil, err
		}
		statuses = append(statuses, st)
	}
	slices.SortFunc(statuses, func(a, b RunStatus) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return statuses, nil
}

func (s *Service) Get(ctx context.Context, id string) (RunStatus, error) {
	if err := s.holdOrRefresh(ctx, id); err != nil {
		return RunStatus{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status(ctx, s.held[id])
}

// Approve decides every step left: it runs the steps Ben selected and leaves
// out the rest, which never run. No selection selects them all. digest is
// the one the caller showed Ben; the run is composed and resolved again here
// and refused if it no longer matches.
func (s *Service) Approve(
	ctx context.Context,
	id, digest string,
	selected []int,
) (RunStatus, error) {
	// A run its agent withdrew since the last read must not start, so read
	// the daemon's runs again first. Unreachable, the held run is approved
	// as before.
	if err := s.Refresh(ctx); err != nil {
		slog.Warn("read runs from the daemon before an approval", "request", id, "err", err)
	}
	if err := s.holdOrRefresh(ctx, id); err != nil {
		return RunStatus{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.base == nil {
		return RunStatus{}, errors.New("runs cannot start until hopper up is running")
	}
	if s.quiesced {
		return RunStatus{}, errors.New("hopper up is restarting into an update; approve again in a few seconds")
	}
	v := s.held[id]
	st, err := s.status(ctx, v)
	if err != nil {
		return RunStatus{}, err
	}
	if st.Problem != "" {
		return RunStatus{}, refused("%s cannot run on this laptop: %s", id, st.Problem)
	}
	if st.Next == 0 {
		return RunStatus{}, refused("%s has no step awaiting approval", id)
	}
	if digest != st.Digest {
		return RunStatus{}, fmt.Errorf("%w (given %.12s, now %.12s)", ErrDigestMismatch, digest, st.Digest)
	}
	chosen, err := selection(v.Run, st, selected)
	if err != nil {
		return RunStatus{}, err
	}
	if err := s.checkReady(ctx, v, st, chosen); err != nil {
		return RunStatus{}, err
	}
	var (
		decisions []approval
		entries   []runlog.Entry
	)
	for step := st.Next; step <= len(st.Steps); step++ {
		decision := Omitted
		if chosen[step] {
			decision = Approved
		}
		d := s.decision(v, st, step, decision, "")
		decisions = append(decisions, d)
		entries = append(entries, decisionEntry(v, st, d))
	}
	if err := s.record(ctx, decisions, entries, nil); err != nil {
		return RunStatus{}, err
	}
	slog.Info("run approved", "request", id, "steps", slices.Sorted(maps.Keys(chosen)), "from_step", st.Next, "digest", st.Digest)
	s.changed()
	if err := s.refreshPinned(ctx, id); err != nil {
		return RunStatus{}, err
	}
	s.start(id)
	return s.status(ctx, s.held[id])
}

// ReleaseHeld is Ben's key on his page: the reads with no card held for the
// PCI tailnet join the next PCI batch and the switch to it is confirmed.
// Only the page's server calls it; the daemon has no way to.
func (s *Service) ReleaseHeld() (TailnetView, error) {
	n, err := s.switcher.releaseHeld()
	if err != nil {
		return TailnetView{}, err
	}
	slog.Info("Ben released the reads held for the PCI tailnet", "runs", n)
	return s.switcher.view(), nil
}

// Tailnet is the laptop's tailnet and the runs waiting for one.
func (s *Service) Tailnet() TailnetView {
	return s.switcher.view()
}

// ConfirmSwitch is Ben's click to switch to the tailnet runs wait for.
func (s *Service) ConfirmSwitch(to tailnet.Name) (TailnetView, error) {
	if err := s.switcher.confirm(to); err != nil {
		return TailnetView{}, err
	}
	return s.switcher.view(), nil
}

// SetSwitchMode sets whether hopper asks before it switches away from the
// main tailnet.
func (s *Service) SetSwitchMode(mode tailnet.Mode) (TailnetView, error) {
	if mode != tailnet.ModeAsk && mode != tailnet.ModeAuto {
		return TailnetView{}, validate.Errorf("mode %q: use %s or %s", mode, tailnet.ModeAsk, tailnet.ModeAuto)
	}
	if err := s.switcher.setMode(mode); err != nil {
		return TailnetView{}, err
	}
	return s.switcher.view(), nil
}

// Deny decides against the next step awaiting a decision; the daemon skips
// the steps after it and tells the agent the reason.
func (s *Service) Deny(
	ctx context.Context,
	id, reason string,
) (RunStatus, error) {
	if err := validate.Text("reason", reason, run.ReasonLimit); err != nil {
		return RunStatus{}, err
	}
	if err := s.holdOrRefresh(ctx, id); err != nil {
		return RunStatus{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.held[id]
	st, err := s.status(ctx, v)
	if err != nil {
		return RunStatus{}, err
	}
	if st.Next == 0 {
		return RunStatus{}, refused("%s has no step awaiting a decision", id)
	}
	d := s.decision(v, st, st.Next, Denied, reason)
	if err := s.record(ctx, []approval{d}, []runlog.Entry{decisionEntry(v, st, d)}, nil); err != nil {
		return RunStatus{}, err
	}
	slog.Info("run denied", "request", id, "step", st.Next)
	s.changed()
	if err := s.refreshPinned(ctx, id); err != nil {
		return RunStatus{}, err
	}
	return s.status(ctx, s.held[id])
}

// selection is the steps Ben chose to run: all those left if he chose none.
// It refuses a step already decided, and a chosen step that uses a value
// only a step left out would capture.
func selection(r run.Request, st RunStatus, selected []int) (map[int]bool, error) {
	chosen := map[int]bool{}
	if selected != nil && len(selected) == 0 {
		return nil, refused("select at least one step to run, or deny the run")
	}
	if selected == nil {
		for step := st.Next; step <= len(st.Steps); step++ {
			chosen[step] = true
		}
		return chosen, nil
	}
	for _, step := range selected {
		if step < st.Next || step > len(st.Steps) {
			return nil, refused("step %d is not one awaiting approval; steps %d to %d are", step, st.Next, len(st.Steps))
		}
		chosen[step] = true
	}
	lost := map[string]int{}
	for i, step := range r.Steps {
		n := i + 1
		for _, name := range step.Uses() {
			if from, ok := lost[name]; ok && chosen[n] {
				return nil, refused("step %d uses {{%s}}, which step %d captures, so step %d cannot be left out", n, name, from, from)
			}
		}
		for name := range step.Capture {
			if leftOut(st, chosen, n) {
				lost[name] = n
			} else {
				delete(lost, name)
			}
		}
	}
	return chosen, nil
}

// leftOut is whether step n does not run: Ben leaves it out now, or did
// before.
func leftOut(st RunStatus, chosen map[int]bool, n int) bool {
	if n >= st.Next {
		return !chosen[n]
	}
	return st.Steps[n-1].State == StepState(store.RunOmitted)
}

// refreshPinned pins a run Ben has just decided. s.mu is held.
func (s *Service) refreshPinned(ctx context.Context, id string) error {
	decided, err := s.approvals(ctx, id)
	if err != nil {
		return err
	}
	s.held[id] = pin(s.held[id], decided)
	return nil
}

// decisionEntry is the run log entry a decision starts: approved, waiting
// to run, or denied, with the reason as its summary.
func decisionEntry(
	v workflow.RunView,
	st RunStatus,
	d approval,
) runlog.Entry {
	step := st.Steps[d.Step-1]
	e := runlog.Entry{
		RunID:     d.RunID,
		RequestID: v.ID,
		TaskID:    v.TaskID,
		Step:      d.Step,
		Site:      string(v.Run.Site),
		Argv:      step.Argv,
		Target:    resolvedJSON(step.Resolved),
		Digest:    d.Digest,
		State:     store.RunApproved,
		Decision:  string(d.Decision),
	}
	switch d.Decision {
	case Denied:
		e.State, e.EndedAt, e.Summary = store.RunDenied, d.At, d.Reason
	case Omitted:
		e.State, e.EndedAt, e.Summary = store.RunOmitted, d.At, omittedNote
	}
	return e
}

func (s *Service) decision(
	v workflow.RunView,
	st RunStatus,
	step int,
	decision Decision,
	reason string,
) approval {
	return approval{
		RequestID: v.ID,
		TaskID:    v.TaskID,
		Site:      string(v.Run.Site),
		Step:      step,
		RunID:     st.Steps[step-1].RunID,
		Digest:    st.Digest,
		Decision:  decision,
		Reason:    reason,
		Run:       v.Run,
		At:        s.now(),
	}
}

func (s *Service) holdOrRefresh(ctx context.Context, id string) error {
	s.mu.Lock()
	_, ok := s.held[id]
	s.mu.Unlock()
	if ok {
		return nil
	}
	if err := s.Refresh(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.held[id]; !ok {
		return fmt.Errorf("%s: %w", id, ErrNotFound)
	}
	return nil
}

// checkReady refuses an approval the site cannot take. A site on the
// laptop's tailnets checks only for chosen steps that need a tailnet, since
// the rest run whatever state Tailscale is in.
func (s *Service) checkReady(
	ctx context.Context,
	v workflow.RunView,
	st RunStatus,
	chosen map[int]bool,
) error {
	on := s.sites[st.Site]
	if on.Tailnet() != "" && !s.needTailnet(on, v, st, chosen) {
		return nil
	}
	ready, err := on.Ready(ctx)
	if err != nil {
		return err
	}
	if !ready.Ready && !ready.OnlyWrongTailnet() {
		return refused("site %s is not ready: %s", st.Site, ready.Detail)
	}
	return nil
}

func (s *Service) needTailnet(
	on site.Site,
	v workflow.RunView,
	st RunStatus,
	chosen map[int]bool,
) bool {
	resolved := make([]run.Resolved, len(st.Steps))
	for i, ss := range st.Steps {
		if ss.Resolved != nil {
			resolved[i] = *ss.Resolved
		}
	}
	needs := stepTailnets(on, v.Run.Steps, resolved)
	for i, need := range needs {
		if chosen[i+1] && need != "" {
			return true
		}
	}
	return false
}

// status composes and resolves the run now and merges in this laptop's
// decisions and run log with the daemon's step states.
func (s *Service) status(ctx context.Context, v workflow.RunView) (RunStatus, error) {
	entries, err := s.log.ListRequest(ctx, v.ID)
	if err != nil {
		return RunStatus{}, err
	}
	logged := map[int]runlog.Entry{}
	for _, e := range entries {
		logged[e.Step] = e
	}
	st := RunStatus{
		ID:        v.ID,
		TaskID:    v.TaskID,
		SessionID: v.SessionID,
		CreatedAt: v.CreatedAt,
		Site:      v.Run.Site,
		Summary:   v.Run.Overview(),
		Waiting:   s.switcher.reason(v.ID),
		Switch:    s.switcher.pendingFor(v.ID),
	}
	commands, resolved, problem := s.compose(ctx, v)
	st.Problem = problem
	for _, need := range stepTailnets(s.sites[v.Run.Site], v.Run.Steps, resolved) {
		st.Tailnet = cmp.Or(st.Tailnet, need)
	}
	if problem == "" {
		st.Digest = Digest(v.Run, commands, resolved)
	}
	for i, step := range v.Run.Steps {
		ss := newStepStatus(i, step, StepAwaiting)
		if i < len(v.Steps) {
			ss.RunID = v.Steps[i].ID
		}
		if i < len(resolved) && resolved[i] != (run.Resolved{}) {
			ss.Resolved = &resolved[i]
		}
		if i < len(commands) {
			ss.describe(commands[i])
		}
		ss.Plan = s.planView(step)
		e, ran := logged[i+1]
		stoppedBy := firstUnsucceeded(st.Steps)
		switch {
		case !ran && stoppedBy != nil:
			ss.State, ss.Summary = StepState(store.RunSkipped), fmt.Sprintf("not run: step %d %s", stoppedBy.Step, stoppedBy.State)
		case ran:
			ss.State, ss.Argv, ss.ExitCode, ss.Summary = StepState(e.State), e.Argv, e.ExitCode, e.Summary
			ss.StartedAt, ss.EndedAt, ss.Reported = e.StartedAt, e.EndedAt, e.ReportedVersion == e.Version
			ss.Decision, ss.Withheld, ss.RunGrantID = e.Decision, e.Withheld(), e.RunGrantID
			if e.StdoutPath != "" {
				ss.OutputDir = s.runDir(v.ID)
			}
		case i < len(v.Steps) && v.Steps[i].State != store.RunPending:
			ss.State, ss.Summary = StepState(v.Steps[i].State), v.Steps[i].Summary
		}
		st.Steps = append(st.Steps, ss)
	}
	st.Next = nextDecision(st.Steps)
	if st.Next > 1 && problem == "" {
		s.fillCaptured(ctx, v, &st.Steps[st.Next-1])
	}
	if st.Next > 0 && problem == "" {
		st.Warning = s.sites[v.Run.Site].Warning(commands[st.Next-1:])
	}
	return st, nil
}

func newStepStatus(i int, step run.Step, state StepState) StepStatus {
	return StepStatus{
		Step:           i + 1,
		Title:          step.Title,
		Tool:           step.Tool,
		Capture:        step.Capture,
		Uses:           step.Uses(),
		NeverGrantable: !step.Grantable(),
		State:          state,
	}
}

// describe fills in what the card shows of the composed command. Resolved
// must be set first, for an http step's URL.
func (ss *StepStatus) describe(cmd run.Command) {
	ss.Action, ss.Argv, ss.Script = cmd.Action.String(), cmd.Argv, cmd.ScriptView()
	if ss.Resolved != nil {
		ss.HTTP = cmd.HTTPView(*ss.Resolved)
	}
}

// fillCaptured shows the next step's arguments with the values earlier steps
// captured, as they will run. If they cannot be read, the step shows its
// {{name}} placeholders, and running it fails the same way.
func (s *Service) fillCaptured(
	ctx context.Context,
	v workflow.RunView,
	ss *StepStatus,
) {
	captured, err := s.captured(ctx, v, ss.Step-1)
	if err != nil {
		return
	}
	if cmd, err := v.Run.ComposeStep(ss.Step-1, captured); err == nil {
		ss.Argv = cmd.Argv
	}
}

// compose returns as much as it could compose and resolve, and why it could
// not do the rest.
func (s *Service) compose(ctx context.Context, v workflow.RunView) ([]run.Command, []run.Resolved, string) {
	if len(v.Steps) != len(v.Run.Steps) {
		return nil, nil, fmt.Sprintf("the daemon has %d steps for a run of %d", len(v.Steps), len(v.Run.Steps))
	}
	commands, err := v.Run.Compose()
	if err != nil {
		return nil, nil, err.Error()
	}
	for i, step := range v.Run.Steps {
		if step.TerraformMode() != run.TerraformApply {
			continue
		}
		if step.Plan == nil {
			return commands, nil, fmt.Sprintf("step %d: the daemon gave this apply no plan file", i+1)
		}
		if _, ok := s.planOutput(*step.Plan); !ok {
			return commands, nil, fmt.Sprintf("step %d: there is no verified output of plan %s to read of what it applies: %s",
				i+1, step.Plan.Run, s.planProblem(*step.Plan))
		}
	}
	st, ok := s.sites[v.Run.Site]
	if !ok {
		return commands, nil, fmt.Sprintf("site %s cannot run on this laptop yet", v.Run.Site)
	}
	resolved := make([]run.Resolved, 0, len(commands))
	for i, c := range commands {
		r, err := st.Resolve(ctx, v.Run.Steps[i], c)
		if err != nil {
			return commands, resolved, fmt.Sprintf("step %d: %s", i+1, err)
		}
		resolved = append(resolved, r)
	}
	return commands, resolved, ""
}

// firstUnsucceeded is the first step that ended any way but succeeded or
// left out, which stops the steps after it.
func firstUnsucceeded(steps []StepStatus) *StepStatus {
	for i, ss := range steps {
		if state := store.RunState(ss.State); state.Final() && !state.Passed() {
			return &steps[i]
		}
	}
	return nil
}

// nextDecision is the first step with no decision, provided every step
// before it succeeded or was left out.
func nextDecision(steps []StepStatus) int {
	for _, ss := range steps {
		switch ss.State {
		case StepSucceeded, StepState(store.RunOmitted):
		case StepAwaiting:
			return ss.Step
		default:
			return 0
		}
	}
	return 0
}

// planView shows the plan an apply step applies, with what the plan
// printed as the devbox keeps it.
func (s *Service) planView(step run.Step) *PlanView {
	if step.TerraformMode() != run.TerraformApply || step.Plan == nil {
		return nil
	}
	p := step.Plan
	output, _ := s.planOutput(*p)
	return &PlanView{Run: p.Run, Step: p.Step, SHA256: p.SHA256, Output: output, Cut: run.OutputWasCut([]byte(output))}
}

func (s *Service) planOutput(p run.PlanRef) (string, bool) {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	output, ok := s.planOutputs[p]
	return output, ok
}

// planProblem is why the card of an apply of p has no plan output to show.
func (s *Service) planProblem(p run.PlanRef) string {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	return cmp.Or(s.planErrors[p], "hopper has not fetched it from the devbox yet")
}

// fetchPlanOutputs reads from the devbox the output of each plan an apply
// in runs applies, outside s.mu, and keeps it once the sealed plan Ben
// would approve vouches for it: a card shows it, and cannot be approved
// without it.
func (s *Service) fetchPlanOutputs(ctx context.Context, runs []workflow.RunView) {
	for _, v := range runs {
		for _, step := range v.Run.Steps {
			if step.TerraformMode() != run.TerraformApply || step.Plan == nil {
				continue
			}
			p := *step.Plan
			if _, ok := s.planOutput(p); ok {
				continue
			}
			output, err := s.verifiedPlanOutput(ctx, p)
			s.pmu.Lock()
			if err != nil {
				s.planErrors[p] = err.Error()
			} else {
				s.planOutputs[p] = string(output)
				delete(s.planErrors, p)
			}
			s.pmu.Unlock()
			if err != nil {
				slog.Warn("no verified plan output for an apply's card; will retry", "request", v.ID, "plan", p.Run, "err", err)
			}
		}
	}
}

func (s *Service) verifiedPlanOutput(ctx context.Context, p run.PlanRef) ([]byte, error) {
	sealed, err := s.openPlan(ctx, p)
	if err != nil {
		return nil, err
	}
	output, err := s.daemon.RunOutput(ctx, p.Run, p.Step)
	if err != nil {
		return nil, fmt.Errorf("fetch the plan's output from the devbox: %w", err)
	}
	if err := sealed.CheckOutput(output); err != nil {
		return nil, err
	}
	return output, nil
}

// openPlan fetches the sealed plan file p names from the devbox, checks it
// is the one p pins, and opens it with this laptop's key.
func (s *Service) openPlan(ctx context.Context, p run.PlanRef) (run.SealedPlan, error) {
	data, err := s.daemon.PlanFile(ctx, p.Run, p.Step)
	if err != nil {
		return run.SealedPlan{}, fmt.Errorf("fetch the plan file of %s from the devbox: %w", p.Run, err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != p.SHA256 {
		return run.SealedPlan{}, fmt.Errorf("the devbox's plan file of %s has sha256 %s, not %s, which Ben approved", p.Run, got, p.SHA256)
	}
	if s.plans == nil {
		return run.SealedPlan{}, errors.New("this laptop has no plan key to open the plan file")
	}
	return s.plans.Open(p.Run, p.Step, data)
}
