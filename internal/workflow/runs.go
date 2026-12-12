package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/column/hopper/internal/ids"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const (
	// SummaryLimit bounds what the daemon keeps of a step's output; the
	// laptop keeps all of it.
	SummaryLimit  = 4096
	deliveryRetry = time.Minute
	// ackGrace is how long a result handed to `hopper run --wait` waits for
	// its acknowledgement before it is pasted into the session instead.
	ackGrace = 30 * time.Second
	// HeldSummary is the summary of an approved pci step that waits on the
	// laptop for the PCI tailnet, which it never switches to by itself.
	HeldSummary = "held on Ben's laptop: this read has no card, so it waits for the PCI tailnet and never switches to it. " +
		"It runs when Ben releases it, when a switch he approved happens, or once he is on PCI."
)

// RunView is a run request with its steps, as `hopper runs` and the laptop
// read it. Outcome is pending until Ben decides, running until every step
// is final, then the state of the first step that did not succeed, or
// succeeded.
type RunView struct {
	ID        string             `json:"id"`
	TaskID    string             `json:"task_id"`
	SessionID string             `json:"session_id,omitempty"`
	State     store.RequestState `json:"state"`
	Answer    json.RawMessage    `json:"answer,omitempty"`
	CreatedAt time.Time          `json:"created_at"`
	Run       run.Request        `json:"run"`
	Outcome   store.RunState     `json:"outcome"`
	Steps     []store.Run        `json:"steps"`
	// PlanID, PlanStage and PlanAuto are the open plan the run's task is a
	// ticket of, if any. hopper up starts a plan read with no card only
	// while the plan is implementing; it never trusts the daemon on what a
	// step does.
	PlanID    string      `json:"plan_id,omitempty"`
	PlanStage store.Stage `json:"plan_stage,omitempty"`
	PlanAuto  bool        `json:"plan_auto,omitempty"`
}

// StepReport is what the laptop reports about one step: that it is running,
// with the output so far, or how it ended. Summary is the end of its output
// with any note from hopper, or Ben's reason for a denial.
type StepReport struct {
	State     store.RunState `json:"state"`
	StartedAt time.Time      `json:"started_at,omitzero"`
	EndedAt   time.Time      `json:"ended_at,omitzero"`
	ExitCode  *int           `json:"exit_code,omitempty"`
	Summary   string         `json:"summary,omitempty"`
	OutputRef string         `json:"output_ref,omitempty"`
	// RunGrantID is the grant that approved the step, if one did.
	RunGrantID string `json:"run_grant_id,omitempty"`
	// By is AnswerByAuto on an approval hopper up made with no card, the
	// step being a read of a plan's ticket.
	By string `json:"by,omitempty"`
}

type runAnswer struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
	// By is AnswerByAuto when hopper up started the run as its plan's
	// reads, with no card.
	By string `json:"by,omitempty"`
}

func (r StepReport) validate() error {
	if r.By != "" && r.By != AnswerByAuto {
		return validate.Errorf("by %q is not one; it is %q or left out", r.By, AnswerByAuto)
	}
	switch r.State {
	case store.RunApproved, store.RunRunning, store.RunSucceeded, store.RunFailed, store.RunDenied, store.RunSkipped, store.RunUnknown,
		store.RunOmitted:
		return nil
	case "":
		return validate.Errorf("state is required")
	}
	return validate.Errorf("state %q is not one a step can be reported in", r.State)
}

// withdrawnSummary is what a withdrawn run's steps say instead of a result.
const withdrawnSummary = "withdrawn by the agent before Ben decided it"

// WithdrawRun takes back a run the session's task raised that the work no
// longer needs, while Ben has decided none of it: its card closes and none of
// its steps runs. A run he approved any step of is his to finish or deny.
func (s *Service) WithdrawRun(ctx context.Context, sessionID, requestID string) (*store.Request, error) {
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	rec, err := s.store.UpdateRunRequest(ctx, requestID, func(rec *store.RunRecord) error {
		if rec.Request.TaskID != sess.TaskID {
			return fmt.Errorf("run %s of task %s: %w", requestID, sess.TaskID, store.ErrNotFound)
		}
		if rec.Request.State != store.RequestOpen {
			return validate.Errorf("run %s is already %s", requestID, rec.Request.State)
		}
		for _, st := range rec.Steps {
			if st.State != store.RunPending {
				return validate.Errorf("step %d of %s is already %s; Ben decides the rest of it", st.Step, requestID, st.State)
			}
		}
		for i := range rec.Steps {
			rec.Steps[i].State = store.RunSkipped
			rec.Steps[i].Summary = withdrawnSummary
		}
		rec.Request.State = store.RequestCancelled
		rec.Wait = nil
		return nil
	})
	if err != nil {
		return nil, err
	}
	slog.Info("run withdrawn", "task", sess.TaskID, "session", sess.ID, "request", requestID)
	return &rec.Request, nil
}

// ReportRunStep records the laptop's report on one step. The request stays
// open, needing Ben, until every step has his decision or will never run;
// then it is answered, approved or denied. From the first report the task
// waits on the run until its result reaches the agent. A step that ends any
// way but succeeded skips the steps after it. Reporting a final state again
// is a no-op, so the laptop can retry.
func (s *Service) ReportRunStep(
	ctx context.Context,
	runID string,
	rep StepReport,
) (*store.Run, error) {
	if err := rep.validate(); err != nil {
		return nil, err
	}
	step, err := s.store.GetRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	rec, err := s.store.UpdateRunRequest(ctx, step.RequestID, func(rec *store.RunRecord) error {
		return applyReport(rec, runID, rep, now)
	})
	if err != nil {
		return nil, err
	}
	if rec.Wait != nil && finished(rec.Steps) {
		s.wakeDeliveries()
	}
	if held(rec.Steps) {
		s.tellWaiterHeld(step.RequestID)
	}
	for _, st := range rec.Steps {
		if st.ID == runID {
			return &st, nil
		}
	}
	return nil, fmt.Errorf("run %s is missing from request %s", runID, step.RequestID)
}

func applyReport(
	rec *store.RunRecord,
	runID string,
	rep StepReport,
	now time.Time,
) error {
	i := stepIndex(rec.Steps, runID)
	if i < 0 {
		return fmt.Errorf("run %s is not a step of %s", runID, rec.Request.ID)
	}
	step := &rec.Steps[i]
	if step.RunGrantID == "" {
		step.RunGrantID = rep.RunGrantID
	}
	if step.State.Final() {
		if step.State == rep.State {
			return nil
		}
		return validate.Errorf("step %d of %s is already %s", step.Step, rec.Request.ID, step.State)
	}
	if rep.State == store.RunApproved && step.State == store.RunApproved {
		step.Summary = run.Tail(rep.Summary, SummaryLimit)
		return nil
	}
	if rep.State == store.RunApproved && step.State != store.RunPending {
		return nil
	}
	if err := checkEarlierSteps(rec.Steps[:i], rep.State); err != nil {
		return err
	}
	step.State = rep.State
	if !rep.StartedAt.IsZero() {
		step.StartedAt = rep.StartedAt
	}
	step.EndedAt = rep.EndedAt
	step.ExitCode = rep.ExitCode
	step.Summary = run.Tail(rep.Summary, SummaryLimit)
	step.OutputRef = rep.OutputRef
	if rep.State.Final() && !rep.State.Passed() {
		for j := i + 1; j < len(rec.Steps); j++ {
			if later := rec.Steps[j].State; later == store.RunPending || later == store.RunApproved {
				rec.Steps[j].State = store.RunSkipped
				rec.Steps[j].Summary = fmt.Sprintf("not run: step %d %s", step.Step, rep.State)
			}
		}
	}
	if rec.Request.State == store.RequestOpen && decided(rec.Steps) {
		if err := answerRun(&rec.Request, rec.Steps, rep.By, now); err != nil {
			return err
		}
	}
	if rec.Wait == nil {
		reason, err := runWaitReason(rec.Request)
		if err != nil {
			return err
		}
		rec.Wait = &store.Wait{Reason: reason}
	}
	return nil
}

func checkEarlierSteps(earlier []store.Run, state store.RunState) error {
	if state == store.RunOmitted {
		return nil
	}
	for _, e := range earlier {
		switch state {
		case store.RunDenied, store.RunSkipped:
			if !e.State.Final() {
				return validate.Errorf("step %d is still %s", e.Step, e.State)
			}
		case store.RunApproved:
			if e.State == store.RunPending || (e.State.Final() && !e.State.Passed()) {
				return validate.Errorf("step %d is %s, so a later step cannot be approved", e.Step, e.State)
			}
		default:
			if !e.State.Passed() {
				return validate.Errorf("step %d is %s, so a later step cannot run", e.Step, e.State)
			}
		}
	}
	return nil
}

// decided reports whether no step still waits on Ben's decision.
func decided(steps []store.Run) bool {
	for _, st := range steps {
		if st.State == store.RunPending {
			return false
		}
	}
	return true
}

func answerRun(
	req *store.Request,
	steps []store.Run,
	by string,
	now time.Time,
) error {
	a := runAnswer{Decision: "approved", By: by}
	for _, st := range steps {
		if st.State == store.RunDenied {
			a = runAnswer{Decision: "denied", Reason: st.Summary}
			break
		}
	}
	answer, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("encode run answer: %w", err)
	}
	req.State, req.Answer, req.AnsweredAt = store.RequestAnswered, answer, now
	return nil
}

func runWaitReason(req store.Request) (string, error) {
	shape, err := request.Decode(req.Type, req.Payload)
	if err != nil {
		return "", err
	}
	r := shape.(*request.Run)
	return fmt.Sprintf("Run on %s: %s", r.Site, r.Overview()), nil
}

func stepIndex(steps []store.Run, runID string) int {
	for i, st := range steps {
		if st.ID == runID {
			return i
		}
	}
	return -1
}

func finished(steps []store.Run) bool {
	for _, st := range steps {
		if !st.State.Final() {
			return false
		}
	}
	return true
}

// RunDeliveries delivers each finished run's result to the session that
// raised it, when woken by a report and every minute for any that failed.
func (s *Service) RunDeliveries(ctx context.Context) error {
	ticker := time.NewTicker(deliveryRetry)
	defer ticker.Stop()
	var deliveries sync.WaitGroup
	defer deliveries.Wait()
	for {
		deliveries.Go(func() {
			if err := s.DeliverRuns(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("deliver run results", "err", err)
			}
		})
		select {
		case <-ctx.Done():
			return nil
		case <-s.deliveryWake:
		case <-ticker.C:
		}
	}
}

// DeliverRuns delivers every finished run whose task still waits on it, each
// in parallel, since a delivery waits for its session's turn to end.
func (s *Service) DeliverRuns(ctx context.Context) error {
	waits, err := s.store.ListWaits(ctx, store.WaitFilter{Kind: store.WaitRun})
	if err != nil {
		return err
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for _, w := range waits {
		wg.Go(func() {
			if err := s.deliverRun(ctx, w.Key); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (s *Service) wakeDeliveries() {
	select {
	case s.deliveryWake <- struct{}{}:
	default:
	}
}

// deliverRun hands the result to a `hopper run --wait` waiting on it, which
// ends the task's wait when it acknowledges the result. Otherwise it pastes
// the result into the session and ends the wait. A result handed over and
// not acknowledged within ackGrace is pasted, since the waiter may have died
// with it. A session that has ended cannot be told; the result stays in
// `hopper runs`.
func (s *Service) deliverRun(ctx context.Context, requestID string) error {
	key := "deliver:" + requestID
	if !s.claim(key) {
		return nil
	}
	defer s.release(key)

	v, waiting, err := s.runView(ctx, requestID)
	if err != nil {
		return err
	}
	if !waiting || !finished(v.Steps) {
		return nil
	}
	msg := runFinished(v, s.outputFiles(v))
	if waiter, awaitingAck := s.takeWaiter(requestID); waiter != nil {
		waiter <- msg
		slog.Info("run result handed to hopper run --wait", "request", requestID, "session", v.SessionID)
		return nil
	} else if awaitingAck {
		return nil
	}
	if v.SessionID == "" {
		slog.Info("a run the daemon raised finished; its result stays in hopper runs", "request", requestID, "outcome", v.Outcome)
		return s.endRunWait(ctx, requestID)
	}
	sess, err := s.store.GetSession(ctx, v.SessionID)
	if err != nil {
		return err
	}
	if sess.Ended() {
		slog.Warn("the session that raised a run has ended; its result stays in hopper runs", "request", requestID, "session", v.SessionID)
		return s.endRunWait(ctx, requestID)
	}
	attempts, err := s.send(ctx, v.SessionID, msg)
	if err != nil {
		return fmt.Errorf("deliver the result of %s to %s: %w", requestID, v.SessionID, err)
	}
	slog.Info("run result delivered", "request", requestID, "session", v.SessionID, "outcome", v.Outcome, "attempts", attempts)
	return s.endRunWait(ctx, requestID)
}

// AckRun is `hopper run --wait` confirming it has the result it was handed,
// so the task no longer waits on the run.
func (s *Service) AckRun(ctx context.Context, requestID string) error {
	s.mu.Lock()
	_, handed := s.handed[requestID]
	delete(s.handed, requestID)
	s.mu.Unlock()
	if !handed {
		return nil
	}
	slog.Info("hopper run --wait acknowledged the run result", "request", requestID)
	return s.endRunWait(ctx, requestID)
}

func (s *Service) endRunWait(ctx context.Context, requestID string) error {
	_, err := s.store.UpdateRunRequest(ctx, requestID, func(rec *store.RunRecord) error {
		rec.Wait = nil
		return nil
	})
	return err
}

// WaitRun blocks until the run's result is ready, up to timeout, and returns
// it in place of pasting it into the session. ok is false if it is still
// pending; the result is then pasted once it is ready.
func (s *Service) WaitRun(
	ctx context.Context,
	requestID string,
	timeout time.Duration,
) (msg string, ok bool, err error) {
	req, err := s.store.GetRequest(ctx, requestID)
	if err != nil {
		return "", false, err
	}
	if req.Type != store.RequestRun {
		return "", false, validate.Errorf("%s is a %s, not a run", requestID, req.Type)
	}
	ch := make(chan string, 1)
	s.mu.Lock()
	if s.waiters[requestID] != nil {
		s.mu.Unlock()
		return "", false, validate.Errorf("something is already waiting on %s", requestID)
	}
	s.waiters[requestID] = ch
	s.mu.Unlock()
	s.wakeDeliveries()
	if v, _, err := s.runView(ctx, requestID); err == nil && held(v.Steps) {
		s.tellWaiterHeld(requestID)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case msg := <-ch:
		return msg, msg != heldNote, nil
	case <-timer.C:
	case <-ctx.Done():
	}
	s.mu.Lock()
	if s.waiters[requestID] == ch {
		delete(s.waiters, requestID)
		s.mu.Unlock()
		return "", false, ctx.Err()
	}
	s.mu.Unlock()
	// A delivery took the waiter just now and always answers on ch.
	msg = <-ch
	return msg, msg != heldNote, nil
}

// heldNote is what `hopper run --wait` returns at once for a run held on
// the laptop for the PCI tailnet.
const heldNote = "Run is held on Ben's laptop, waiting for the PCI tailnet: a read with no card never switches it. " +
	"End your turn now; the result arrives as your next message."

// held reports whether an approved step waits on the laptop for the PCI
// tailnet.
func held(steps []store.Run) bool {
	for _, st := range steps {
		if st.State == store.RunApproved && st.Summary == HeldSummary {
			return true
		}
	}
	return false
}

// tellWaiterHeld answers a `hopper run --wait` on the run at once: it is
// held, and its result is pasted into the session when it arrives.
func (s *Service) tellWaiterHeld(requestID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch := s.waiters[requestID]; ch != nil {
		delete(s.waiters, requestID)
		ch <- heldNote
	}
}

// takeWaiter returns the waiter for the run, if any, and records that it is
// being handed the result. With no waiter, awaitingAck reports whether one
// was handed the result within ackGrace and may still acknowledge it.
func (s *Service) takeWaiter(requestID string) (waiter chan string, awaitingAck bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch := s.waiters[requestID]; ch != nil {
		delete(s.waiters, requestID)
		s.handed[requestID] = s.now()
		return ch, false
	}
	at, handed := s.handed[requestID]
	if handed && s.now().Sub(at) < ackGrace {
		return nil, true
	}
	delete(s.handed, requestID)
	return nil, false
}

// UnfinishedRuns are the runs the laptop may still have to act on: those
// awaiting Ben, and those with a step still pending or running.
func (s *Service) UnfinishedRuns(ctx context.Context) ([]RunView, error) {
	views, err := s.listRunViews(ctx, store.RequestFilter{Type: store.RequestRun, IncludeClosed: true, Unfinished: true})
	if err != nil {
		return nil, err
	}
	plans := map[string]store.TaskPlan{}
	for i, v := range views {
		p, seen := plans[v.TaskID]
		if !seen {
			if p, err = s.store.PlanOfTicket(ctx, v.TaskID); err != nil {
				return nil, err
			}
			plans[v.TaskID] = p
		}
		views[i].PlanID, views[i].PlanStage, views[i].PlanAuto = p.ID, p.Stage, p.Auto
	}
	return views, nil
}

func (s *Service) ListRuns(
	ctx context.Context,
	taskID string,
	since time.Time,
) ([]RunView, error) {
	return s.listRunViews(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestRun, IncludeClosed: true, Since: since})
}

// GetRun takes a run request's ID or one of its steps' IDs.
func (s *Service) GetRun(ctx context.Context, id string) (*RunView, error) {
	if strings.HasPrefix(id, "run-") || ids.Kind(id) == ids.Run {
		step, err := s.store.GetRun(ctx, id)
		if err != nil {
			return nil, err
		}
		id = step.RequestID
	}
	v, _, err := s.runView(ctx, id)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (s *Service) listRunViews(ctx context.Context, filter store.RequestFilter) ([]RunView, error) {
	requests, err := s.store.ListRequests(ctx, filter)
	if err != nil {
		return nil, err
	}
	views := make([]RunView, 0, len(requests))
	for _, r := range requests {
		steps, err := s.store.ListRuns(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		v, err := newRunView(r, steps)
		if err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return views, nil
}

// runView also reports whether the task still waits on the run.
func (s *Service) runView(ctx context.Context, requestID string) (RunView, bool, error) {
	rec, err := s.store.GetRunRecord(ctx, requestID)
	if err != nil {
		return RunView{}, false, err
	}
	v, err := newRunView(rec.Request, rec.Steps)
	return v, rec.Wait != nil, err
}

func newRunView(req store.Request, steps []store.Run) (RunView, error) {
	if req.Type != store.RequestRun {
		return RunView{}, validate.Errorf("%s is a %s, not a run", req.ID, req.Type)
	}
	shape, err := request.Decode(req.Type, req.Payload)
	if err != nil {
		return RunView{}, err
	}
	if steps == nil {
		steps = []store.Run{}
	}
	return RunView{
		ID:        req.ID,
		TaskID:    req.TaskID,
		SessionID: req.SessionID,
		State:     req.State,
		Answer:    req.Answer,
		CreatedAt: req.CreatedAt,
		Run:       shape.(*request.Run).Request,
		Outcome:   outcome(req, steps),
		Steps:     steps,
	}, nil
}

func outcome(req store.Request, steps []store.Run) store.RunState {
	if req.State == store.RequestOpen {
		return store.RunPending
	}
	if !finished(steps) {
		return store.RunRunning
	}
	for _, st := range steps {
		if !st.State.Passed() {
			return st.State
		}
	}
	return store.RunSucceeded
}
