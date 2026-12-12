package approve

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/column/hopper/internal/pci"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/runlog"
	"github.com/column/hopper/internal/site"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/tailnet"
	"github.com/column/hopper/internal/workflow"
)

const (
	interruptedNote = "hopper up stopped while this step ran, so whether it took effect is unknown. hopper never runs it again by itself."
	unstartedNote   = "hopper up stopped before this step started, so it did not run. Raise a new run for it if it is still needed."
	omittedNote     = "Ben left this step out, so it did not run."
)

type stepJob struct {
	view   workflow.RunView
	index  int
	runID  string
	digest string
	// approved are the indexes of the steps from index on that are approved
	// to run, past any left out between them.
	approved []int
	// allowlisted is a step hopper started with no card, which never
	// switches the tailnet.
	allowlisted bool
	// planRead is a step hopper started with no card as a plan's read.
	planRead bool
}

// matches reports whether the run composes and resolves to what was
// approved. A plan read was approved as composed, unresolved.
func (job stepJob) matches(
	commands []run.Command,
	resolved []run.Resolved,
) bool {
	if job.planRead {
		return planReadDigest(job.view.Run, commands) == job.digest
	}
	return Digest(job.view.Run, commands, resolved) == job.digest
}

// start runs the request's approved steps in the background unless they are
// already running. s.mu is held.
func (s *Service) start(id string) {
	if s.active[id] || s.quiesced {
		return
	}
	s.active[id] = true
	ctx := s.base
	s.executions.Go(func() { s.execute(ctx, id) })
}

// execute runs approved steps in order until it reaches one that is not
// approved or a step that did not succeed. A step that reaches a cluster on
// a tailnet waits for the laptop to be on it, and the run then holds that
// tailnet to its last step, so its steps share one switch. A step that needs
// no tailnet runs on whichever the laptop is on, never across a switch.
// Approve adds steps under the same lock that ends this loop, so a step
// approved as it finishes is not missed, and the run lets go of its tailnet
// under that lock too, so it never lets go of the next execution's.
func (s *Service) execute(ctx context.Context, id string) {
	var held tailnet.Name
	for {
		job, ok := s.nextJob(ctx, id, held != "")
		if !ok {
			return
		}
		need, hosts := s.tailnetFor(ctx, job)
		if need != "" && held == need && !s.switcher.on(ctx, need) {
			slog.Warn("the tailnet changed before the step started; holding it until the laptop is back on its tailnet", "request", id, "step", job.index+1, "tailnet", need)
			held = ""
		}
		if need != "" && held != need {
			onHeld := func() { s.markHeld(ctx, *job) }
			if err := s.switcher.acquire(ctx, id, need, hosts, len(job.approved), job.allowlisted, onHeld); err != nil {
				s.mu.Lock()
				s.endLocked(id, false)
				s.mu.Unlock()
				return
			}
			held = need
			continue
		}
		s.runStep(ctx, *job, held == "")
	}
}

// markHeld tells the daemon an allowlisted step waits on the laptop for
// the PCI tailnet, so `hopper run --wait` returns at once.
func (s *Service) markHeld(ctx context.Context, job stepJob) {
	s.update(context.WithoutCancel(ctx), job.runID, func(e *runlog.Entry) {
		if e.State == store.RunApproved {
			e.Summary = workflow.HeldSummary
		}
	})
}

// tripwire scans a pci step's stdout and stderr, each as its own stream, so
// one never splits a secret in the other.
type tripwire struct {
	stdout, stderr pci.Scanner
}

// watch runs exec with each output stream also written to its scanner.
func (t *tripwire) watch(exec run.ExecFunc) run.ExecFunc {
	return func(ctx context.Context, cmd run.Command, out run.Output) (run.ExecResult, error) {
		out.Stdout, out.Stderr = io.MultiWriter(out.Stdout, &t.stdout), io.MultiWriter(out.Stderr, &t.stderr)
		return exec(ctx, cmd, out)
	}
}

func (t *tripwire) close() {
	_ = t.stdout.Close()
	_ = t.stderr.Close()
}

func (t *tripwire) Found() (string, bool) {
	if what, hit := t.stdout.Found(); hit {
		return what, true
	}
	return t.stderr.Found()
}

// screened is a step's summary, or the withheld note once the tripwire has
// caught anything in its output, even what has scrolled out of the summary.
func screened(summary string, scan *tripwire) string {
	if scan == nil {
		return summary
	}
	if _, hit := scan.Found(); hit {
		return pci.Withheld
	}
	return summary
}

// endLocked marks the run's execution over, letting go of its tailnet
// first. s.mu is held, so no new execution of the run starts in between.
func (s *Service) endLocked(id string, holding bool) {
	if holding {
		s.switcher.release(id)
	}
	delete(s.active, id)
}

// nextJob is the next approved step, or false once there is none and the
// run is no longer active.
func (s *Service) nextJob(
	ctx context.Context,
	id string,
	holding bool,
) (*stepJob, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		s.endLocked(id, holding)
		return nil, false
	}
	job, err := s.nextApproved(context.WithoutCancel(ctx), id)
	if err != nil || job == nil {
		s.endLocked(id, holding)
		if err != nil {
			slog.Error("find the next approved step", "request", id, "err", err)
		}
		return nil, false
	}
	return job, true
}

// tailnetFor is the tailnet the step's cluster is on, if any, and the API
// hosts of the run's approved kubectl steps on it, which must resolve before
// they run on a tailnet hopper switched to.
//
// A run that no longer composes or resolves to what Ben approved needs
// none: the step goes straight to prepare, which fails it, rather than
// waiting for a tailnet or a host that changed.
func (s *Service) tailnetFor(ctx context.Context, job *stepJob) (tailnet.Name, []string) {
	commands, resolved, problem := s.compose(ctx, job.view)
	if problem != "" || !job.matches(commands, resolved) {
		return "", nil
	}
	needs := stepTailnets(s.sites[job.view.Run.Site], job.view.Run.Steps, resolved)
	if job.index >= len(needs) || needs[job.index] == "" {
		return "", nil
	}
	need := needs[job.index]
	var hosts []string
	for _, i := range job.approved {
		if i < len(needs) && needs[i] == need {
			hosts = append(hosts, tailnet.Host(endpoint(resolved[i])))
		}
	}
	slices.Sort(hosts)
	return need, slices.Compact(hosts)
}

// stepTailnets is, for each step, the tailnet its cluster or URL is on. aws
// and script steps, public endpoints and sites that do not run on the
// laptop's tailnet need none.
func stepTailnets(
	on site.Site,
	steps []run.Step,
	resolved []run.Resolved,
) []tailnet.Name {
	needs := make([]tailnet.Name, len(resolved))
	if on == nil || on.Tailnet() == "" {
		return needs
	}
	for i := range resolved {
		if i < len(steps) && (steps[i].Tool == run.ToolKubectl || steps[i].Tool == run.ToolHTTP) {
			needs[i], _ = tailnet.ForServer(endpoint(resolved[i]))
		}
	}
	return needs
}

// endpoint is the server a kubectl step or the URL an http step reaches.
func endpoint(r run.Resolved) string {
	return cmp.Or(r.URL, r.Server)
}

// approvedFrom is the indexes of the steps from i on that are approved to
// run, through the decided steps, past the ones left out between them.
func approvedFrom(entries []runlog.Entry, i int) []int {
	var approved []int
	for j, e := range entries[i:] {
		if e.Step != i+j+1 || (e.State != store.RunApproved && e.State != store.RunOmitted) {
			break
		}
		if e.State == store.RunApproved {
			approved = append(approved, i+j)
		}
	}
	return approved
}

// nextApproved is the first approved step, provided every step before it
// succeeded or was left out.
func (s *Service) nextApproved(ctx context.Context, id string) (*stepJob, error) {
	entries, err := s.log.ListRequest(ctx, id)
	if err != nil {
		return nil, err
	}
	for i, e := range entries {
		switch {
		case e.Step != i+1:
			return nil, nil
		case e.State.Passed():
		case e.State == store.RunApproved:
			return &stepJob{
				view: s.held[id], index: i, runID: e.RunID, digest: e.Digest, approved: approvedFrom(entries, i),
				allowlisted: e.Decision == string(Allowlisted), planRead: e.Decision == string(PlanRead),
			}, nil
		default:
			return nil, nil
		}
	}
	return nil, nil
}

// runStep records the step as running before it starts, so a crash leaves
// it running in the log and it is marked unknown, never run again.
// A step that holds no tailnet keeps the laptop on whichever it is on while
// it runs, once its site is up.
func (s *Service) runStep(
	ctx context.Context,
	job stepJob,
	steady bool,
) {
	v, i := job.view, job.index
	step := v.Run.Steps[i]
	record := context.WithoutCancel(ctx)
	site := s.sites[v.Run.Site]
	if err := site.Await(ctx); err != nil {
		if ctx.Err() == nil {
			s.fail(record, job, "hopper: "+err.Error())
		}
		return
	}
	if steady {
		if err := s.switcher.stay(ctx, v.ID); err != nil {
			return
		}
		defer s.switcher.release(v.ID)
	}
	cmd, target, files, err := s.prepare(ctx, job)
	if err != nil {
		s.fail(record, job, "hopper: "+err.Error())
		return
	}
	var plan io.WriteCloser
	if step.TerraformMode() == run.TerraformPlan {
		if plan, err = run.CreatePlanFile(files.Plan); err != nil {
			s.fail(record, job, "hopper: "+err.Error())
			return
		}
		defer plan.Close()
	}
	started := s.update(record, job.runID, func(e *runlog.Entry) {
		e.State, e.StartedAt, e.Summary = store.RunRunning, s.now(), ""
		e.Argv, e.Target, e.StdoutPath, e.StderrPath = cmd.Argv, target, files.Stdout, files.Stderr
	})
	if !started {
		return
	}
	slog.Info("step started", "request", v.ID, "step", i+1, "argv", run.FormatArgv(cmd.Argv))

	exec, scan := site.Exec, (*tripwire)(nil)
	if v.Run.Site == run.SitePCI {
		scan = &tripwire{}
		exec = scan.watch(site.Exec)
	}
	if plan != nil {
		exec = run.SavePlan(exec, plan)
	}
	exe := run.Execute(ctx, exec, cmd, files, s.progress, func(tail string) {
		s.update(record, job.runID, func(e *runlog.Entry) { e.Summary = screened(tail, scan) })
	})
	if scan != nil {
		scan.close()
	}
	state, code, summary := stepOutcome(ctx, exe, step, files)
	s.update(record, job.runID, func(e *runlog.Entry) {
		e.State, e.ExitCode, e.Summary = state, code, screened(summary, scan)
		if info, err := os.Stat(files.Output); err == nil {
			e.Bytes = info.Size()
		}
		if !exe.Result.StartedAt.IsZero() {
			e.StartedAt = exe.Result.StartedAt
		}
		e.EndedAt = exe.Result.EndedAt
		if e.EndedAt.IsZero() {
			e.EndedAt = s.now()
		}
	})
	if scan != nil {
		if what, hit := scan.Found(); hit {
			slog.Warn("pci output tripwire: the summary stays on the laptop", "request", v.ID, "step", i+1, "looks_like", what)
		}
	}
	if code != nil {
		slog.Info("step ended", "request", v.ID, "step", i+1, "state", state, "exit_code", *code)
	} else {
		slog.Info("step ended", "request", v.ID, "step", i+1, "state", state)
	}
	if state != store.RunSucceeded {
		s.skipLater(record, v.ID, i+1, state)
	}
}

// fail fails a step that could not start.
func (s *Service) fail(
	ctx context.Context,
	job stepJob,
	summary string,
) {
	s.update(ctx, job.runID, func(e *runlog.Entry) {
		e.State, e.EndedAt, e.Summary = store.RunFailed, s.now(), summary
	})
	slog.Warn("step failed before it started", "request", job.view.ID, "step", job.index+1, "summary", summary)
	s.skipLater(ctx, job.view.ID, job.index+1, store.RunFailed)
}

// skipLater marks the approved steps after one that did not succeed as
// skipped; they never run.
func (s *Service) skipLater(
	ctx context.Context,
	requestID string,
	step int,
	state store.RunState,
) {
	entries, err := s.log.ListRequest(ctx, requestID)
	if err != nil {
		slog.Error("read the run log to skip later steps", "request", requestID, "err", err)
		return
	}
	for _, later := range entries {
		if later.Step > step && later.State == store.RunApproved {
			s.update(ctx, later.RunID, func(e *runlog.Entry) {
				e.State, e.EndedAt, e.Summary = store.RunSkipped, s.now(), fmt.Sprintf("not run: step %d %s", step, state)
			})
		}
	}
}

// prepare checks the run still composes and resolves to the digest Ben
// approved, fills in the values earlier steps captured, composes and checks
// the step again, resolves it and makes its output files' directory.
func (s *Service) prepare(
	ctx context.Context,
	job stepJob,
) (run.Command, json.RawMessage, run.StepFiles, error) {
	v, i := job.view, job.index
	commands, resolved, problem := s.compose(ctx, v)
	if problem != "" {
		return run.Command{}, nil, run.StepFiles{}, fmt.Errorf("the run no longer composes and resolves as it did when approved, so this step did not run: %s", problem)
	}
	if !job.matches(commands, resolved) {
		return run.Command{}, nil, run.StepFiles{}, errors.New("the run no longer resolves to what was approved (a profile, context or kubeconfig changed), so this step did not run")
	}
	captured, err := s.captured(ctx, v, i)
	if err != nil {
		return run.Command{}, nil, run.StepFiles{}, fmt.Errorf("read the values earlier steps captured: %w", err)
	}
	cmd, err := v.Run.ComposeStep(i, captured)
	if err != nil {
		return run.Command{}, nil, run.StepFiles{}, fmt.Errorf("compose the step with its captured values: %w", err)
	}
	if v := v.Run.Steps[i].Classify(cmd); job.allowlisted && v.Class != pci.Allow {
		return run.Command{}, nil, run.StepFiles{}, fmt.Errorf("the step started with no card but is no longer on the allow table: %s", v)
	}
	if err := run.PlanRead(v.Run.Site, v.Run.Steps[i], cmd); job.planRead && err != nil {
		return run.Command{}, nil, run.StepFiles{}, fmt.Errorf("the step started with no card but no longer only reads: %w", err)
	}
	if cmd, err = s.attachPlan(ctx, v.Run.Steps[i], cmd); err != nil {
		return run.Command{}, nil, run.StepFiles{}, err
	}
	target, err := s.sites[v.Run.Site].Resolve(ctx, v.Run.Steps[i], cmd)
	if err != nil {
		return run.Command{}, nil, run.StepFiles{}, fmt.Errorf("resolve the step: %w", err)
	}
	dir := s.runDir(v.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return run.Command{}, nil, run.StepFiles{}, fmt.Errorf("create %s: %w", dir, err)
	}
	files := stepFiles(dir, i+1)
	return cmd, resolvedJSON(&target), files, nil
}

// captured reads, from earlier steps' output files, the values they capture.
func (s *Service) captured(
	ctx context.Context,
	v workflow.RunView,
	upTo int,
) (map[string]string, error) {
	values := map[string]string{}
	for j := range upTo {
		capture := v.Run.Steps[j].Capture
		if len(capture) == 0 {
			continue
		}
		e, err := s.stepEntry(ctx, v.ID, j+1)
		if err != nil {
			return nil, err
		}
		if e.State == store.RunOmitted {
			continue
		}
		got, err := run.CaptureFromFile(e.StdoutPath, capture)
		if err != nil {
			return nil, fmt.Errorf("step %d: %w", j+1, err)
		}
		maps.Copy(values, got)
	}
	return values, nil
}

func stepOutcome(
	ctx context.Context,
	exe run.Execution,
	step run.Step,
	files run.StepFiles,
) (store.RunState, *int, string) {
	switch {
	case exe.Err != nil && ctx.Err() != nil:
		return store.RunUnknown, nil, withNote(exe.Tail, interruptedNote)
	case errors.Is(exe.Err, run.ErrOutcomeUnknown):
		return store.RunUnknown, nil, withNote(exe.Tail, exe.Err.Error()+". hopper never runs it again by itself.")
	case exe.Err != nil:
		return store.RunFailed, nil, withNote(exe.Tail, exe.Err.Error())
	}
	code := exe.Result.ExitCode
	if code != 0 {
		return store.RunFailed, &code, exe.Tail
	}
	if _, err := run.CaptureFromFile(files.Stdout, step.Capture); err != nil {
		return store.RunFailed, &code, withNote(exe.Tail, "the command succeeded, but "+err.Error())
	}
	return store.RunSucceeded, &code, exe.Tail
}

// Recover runs before Run, when nothing executes: a step the log shows
// running was interrupted, and an approved step that never started will not
// start now. Both are recorded so the agent is told; neither runs again.
// It also reads the tailnet switch an earlier hopper up left in place.
func (s *Service) Recover(ctx context.Context) error {
	if err := s.switcher.load(); err != nil {
		return err
	}
	running, err := s.log.ListInState(ctx, store.RunRunning)
	if err != nil {
		return err
	}
	for _, e := range running {
		_, err := s.log.Update(ctx, e.RunID, func(e *runlog.Entry) {
			e.State, e.EndedAt, e.Summary = store.RunUnknown, s.now(), withNote(e.Summary, interruptedNote)
		})
		if err != nil {
			return err
		}
		slog.Warn("a step was running when hopper up stopped; marked unknown", "request", e.RequestID, "step", e.Step)
	}
	approved, err := s.log.ListInState(ctx, store.RunApproved)
	if err != nil {
		return err
	}
	for _, e := range approved {
		_, err := s.log.Update(ctx, e.RunID, func(e *runlog.Entry) {
			e.State, e.EndedAt, e.Summary = store.RunSkipped, s.now(), unstartedNote
		})
		if err != nil {
			return err
		}
		slog.Warn("an approved step had not started when hopper up stopped; it will not run", "request", e.RequestID, "step", e.Step)
	}
	if len(running)+len(approved) > 0 {
		s.changed()
	}
	return nil
}

func (s *Service) stepEntry(
	ctx context.Context,
	requestID string,
	step int,
) (*runlog.Entry, error) {
	entries, err := s.log.ListRequest(ctx, requestID)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Step == step {
			return &e, nil
		}
	}
	return nil, fmt.Errorf("%s step %d: %w", requestID, step, runlog.ErrNotFound)
}

func (s *Service) update(
	ctx context.Context,
	runID string,
	change func(*runlog.Entry),
) bool {
	if _, err := s.log.Update(ctx, runID, change); err != nil {
		slog.Error("update the run log", "run", runID, "err", err)
		return false
	}
	s.changed()
	return true
}

func stepFiles(dir string, step int) run.StepFiles {
	name := filepath.Join(dir, fmt.Sprintf("step-%d", step))
	return run.StepFiles{Stdout: name + ".stdout", Stderr: name + ".stderr", Output: name + ".output", Plan: name + ".tfplan"}
}

func (s *Service) runDir(requestID string) string {
	return filepath.Join(s.runsDir, requestID)
}

func withNote(tail, note string) string {
	return strings.TrimSpace(tail + "\nhopper: " + note)
}

func resolvedJSON(r *run.Resolved) json.RawMessage {
	if r == nil {
		return json.RawMessage("{}")
	}
	data, err := json.Marshal(r)
	if err != nil {
		return json.RawMessage("{}")
	}
	return data
}

// attachPlan sends a terraform apply step the plan file Ben approved: the
// sealed file from the devbox, whose sha256 is in the step's arguments,
// opened with this laptop's key.
func (s *Service) attachPlan(
	ctx context.Context,
	step run.Step,
	cmd run.Command,
) (run.Command, error) {
	if step.TerraformMode() != run.TerraformApply {
		return cmd, nil
	}
	if step.Plan == nil {
		return run.Command{}, errors.New("the daemon gave this apply no plan file")
	}
	sealed, err := s.openPlan(ctx, *step.Plan)
	if err != nil {
		return run.Command{}, err
	}
	files := maps.Clone(cmd.Files)
	files[run.PlanFile] = sealed.Plan
	cmd.Files = files
	return cmd, nil
}
