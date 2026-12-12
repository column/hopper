package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/column/hopper/internal/checks"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const (
	// MessageChecks sends the coder the checks that came due.
	MessageChecks store.MessageKind = "checks"
	// MessageCheckSentBack sends the coder a failed check Ben sent back.
	MessageCheckSentBack store.MessageKind = "check_sent_back"
	// MessagePlanCheckFinished tells a planner checks of one of its tickets
	// finished.
	MessagePlanCheckFinished store.MessageKind = "plan_check_finished"

	checkWhatLimit     = 300
	checkEvidenceLimit = 2000

	optionSendBack = "Send back to the coder"
	optionAccept   = "Accept"

	checkCardKey = "check:"
)

// unresolvedChecks are the states of a check still to be decided.
var unresolvedChecks = []checks.State{checks.Waiting, checks.Running, checks.Failed}

// AddCheck records what proves the coder's task works once it is live, to
// run offset after the deploy: after the next deploy, or after the current
// one when the task has one already.
func (s *Service) AddCheck(ctx context.Context, sessionID, what string, offset time.Duration) (*store.Check, error) {
	what = strings.TrimSpace(what)
	if err := oneLine("what the check proves", what, checkWhatLimit); err != nil {
		return nil, err
	}
	if offset < 0 || offset > checks.MaxOffset || offset%time.Minute != 0 {
		return nil, validate.Errorf("%s is not a whole number of minutes between deploy+0 and deploy+90d", checks.FormatAt(offset))
	}
	sess, err := s.mainSession(ctx, sessionID, "adds checks")
	if err != nil {
		return nil, err
	}
	// A close from a card takes the same claim from its check that the task
	// is not validating until its write: either the check is added first and
	// the close refuses, or the close goes on and this refuses.
	if !s.claim(closeClaim(sess.TaskID)) {
		return nil, validate.Errorf("%s is closing now; a check cannot be added to it", sess.TaskID)
	}
	defer s.release(closeClaim(sess.TaskID))
	var added *store.Check
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		t, err := tx.GetTask(ctx, sess.TaskID)
		if err != nil {
			return err
		}
		if t.Kind != store.TaskKindTask {
			return validate.Errorf("%s is a %s; checks are for a ticket's work once it is deployed", t.ID, t.Kind)
		}
		if !t.ClosedAt.IsZero() {
			return validate.Errorf("%s is closed", t.ID)
		}
		c := store.Check{TaskID: t.ID, What: what, Offset: offset}
		timer := store.Timer{AfterEvent: eventDeploy, Reason: what}
		d, err := tx.CurrentDeploy(ctx, *t)
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return err
		default:
			c.DeployID = d.ID
			timer = store.Timer{DueAt: d.At.Add(offset), Reason: what}
		}
		if added, err = tx.CreateCheck(ctx, c, timer); err != nil {
			return err
		}
		if added.DeployID == "" || offset != 0 {
			return nil
		}
		if err := deferUnsentRetro(ctx, tx, *t); err != nil {
			return err
		}
		return holdOpenCloseCard(ctx, tx, t.ID)
	})
	if err != nil {
		return nil, err
	}
	if !added.DueAt.IsZero() {
		s.wakeTimers()
	}
	slog.Info("check added", "task", added.TaskID, "check", added.ID, "at", checks.FormatAt(offset), "due", added.DueAt)
	return added, nil
}

// SessionChecks lists the checks of the session's task.
func (s *Service) SessionChecks(ctx context.Context, sessionID string) ([]store.Check, error) {
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return s.store.ListChecks(ctx, store.CheckFilter{TaskID: sess.TaskID})
}

// ReportCheck records the coder's result for a check it was sent: passed,
// which lets the close go on once no check due at the deploy is left, or
// failed, which brings Ben a card to send the work back or accept it.
func (s *Service) ReportCheck(ctx context.Context, sessionID, id string, passed bool, evidence string) (*store.Check, error) {
	evidence = strings.TrimSpace(evidence)
	if err := validate.Text("evidence", evidence, checkEvidenceLimit); err != nil {
		return nil, err
	}
	sess, err := s.mainSession(ctx, sessionID, "reports checks")
	if err != nil {
		return nil, err
	}
	c, err := s.store.GetCheck(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, validate.Errorf("no check %s; hopper validate ls lists this task's", id)
	}
	if err != nil {
		return nil, err
	}
	if c.TaskID != sess.TaskID {
		return nil, validate.Errorf("%s is a check of %s, not of this session's task", id, c.TaskID)
	}
	if err := reportable(*c); err != nil {
		return nil, err
	}
	resume, err := s.prepareResumeClose(ctx, c.TaskID)
	if err != nil {
		return nil, err
	}
	pl, err := s.planOfTask(ctx, c.TaskID)
	if err != nil {
		return nil, err
	}
	var reported *store.Check
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		cur, err := tx.GetCheck(ctx, id)
		if err != nil {
			return err
		}
		if err := reportable(*cur); err != nil {
			return err
		}
		if reported, err = tx.UpdateCheck(ctx, id, func(c *store.Check) error {
			c.State, c.Evidence = checks.Passed, evidence
			if !passed {
				c.State = checks.Failed
			}
			return nil
		}); err != nil {
			return err
		}
		if err := s.tellPlanOfChecks(ctx, tx, pl, *reported); err != nil {
			return err
		}
		if !passed {
			t, err := tx.GetTask(ctx, c.TaskID)
			if err != nil {
				return err
			}
			var d *store.Deploy
			if reported.DeployID != "" {
				if d, err = tx.GetDeploy(ctx, reported.DeployID); err != nil {
					return err
				}
			}
			q := checkFailedCard(*t, *reported, d)
			return raiseCard(c.TaskID, store.RequestQuestion, &q)(ctx, tx)
		}
		return resume(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	slog.Info("check reported", "task", c.TaskID, "check", id, "state", reported.State)
	// A ticket reopened to run the check closes again once its checks pass.
	s.WakePlans()
	return reported, nil
}

// reportable refuses a result for a check that is not running.
func reportable(c store.Check) error {
	switch c.State {
	case checks.Running:
		return nil
	case checks.Waiting:
		when := "after the deploy"
		if !c.DueAt.IsZero() {
			when = "at " + c.DueAt.Local().Format("Mon 2006-01-02 15:04 MST")
		}
		return validate.Errorf("%s is not due yet: hopper sends it to you %s, and you report it then", c.ID, when)
	case checks.Failed:
		return validate.Errorf("%s failed already; its card waits for Ben", c.ID)
	}
	return validate.Errorf("%s is %s already", c.ID, strings.ReplaceAll(string(c.State), "_", " "))
}

// fireCheck sends the coder the check that came due, with every other of
// the task's checks due now that counts from the same deploy, in one
// message listing all the running checks of that deploy. A closed ticket is
// reopened to checking, for the start loop to give it a coder that reads the
// message first, as is one already checking whose coder is gone. Another
// open task's check whose coder is gone, as when a close stopped it, waits
// until the task is closed or has a coder.
func (s *Service) fireCheck(ctx context.Context, tx store.Tx, ft firedTimer) (bool, error) {
	var p store.CheckTimer
	if err := json.Unmarshal(ft.Payload, &p); err != nil {
		return false, fmt.Errorf("read check timer: %w", err)
	}
	c, err := tx.GetCheck(ctx, p.CheckID)
	if err != nil || c.State != checks.Waiting {
		return false, err
	}
	t, err := tx.GetTask(ctx, c.TaskID)
	if err != nil {
		return false, err
	}
	switch {
	case t.Stage == store.StageClosed:
		if t, err = reopenToCheck(ctx, tx, *t); err != nil {
			return false, err
		}
	case !t.ClosedAt.IsZero():
		return false, errNotDue
	}
	// A checking ticket's check fires with no coder: the start loop gives
	// it a checker once a check runs.
	if t.Stage != store.StageChecking {
		live, err := hasLiveCoder(ctx, tx, t.ID)
		if err != nil {
			return false, err
		}
		if !live {
			return false, errNotDue
		}
	}
	var d *store.Deploy
	if c.DeployID != "" {
		if d, err = tx.GetDeploy(ctx, c.DeployID); err != nil {
			return false, err
		}
	}
	due, err := tx.ListTimers(ctx, store.TimerFilter{OwnerID: t.ID, Kind: store.TimerCheck, State: store.TimerPending, DueBy: s.now()})
	if err != nil {
		return false, err
	}
	ids := []string{c.ID}
	for _, tm := range due {
		var other store.CheckTimer
		if json.Unmarshal(tm.Payload, &other) != nil || other.CheckID == c.ID {
			continue
		}
		o, err := tx.GetCheck(ctx, other.CheckID)
		if err != nil {
			return false, err
		}
		if o.DeployID != c.DeployID || o.State != checks.Waiting {
			continue
		}
		if _, err := tx.UpdateTimer(ctx, tm.ID, func(tm *store.Timer) error {
			tm.State = store.TimerFired
			return nil
		}); err != nil {
			return false, err
		}
		ids = append(ids, o.ID)
	}
	for _, id := range ids {
		if _, err := tx.UpdateCheck(ctx, id, func(c *store.Check) error {
			c.State = checks.Running
			return nil
		}); err != nil {
			return false, err
		}
	}
	running, err := tx.ListChecks(ctx, store.CheckFilter{TaskID: t.ID, States: []checks.State{checks.Running}})
	if err != nil {
		return false, err
	}
	running = slices.DeleteFunc(running, func(r store.Check) bool { return r.DeployID != c.DeployID })
	checking := t.Stage == store.StageChecking
	if c.Offset == 0 && !checking {
		if err := holdOpenCloseCard(ctx, tx, t.ID); err != nil {
			return false, err
		}
	}
	body := checksMessage(s.ticketFor(ctx, *t), d, running)
	if checking {
		body = checkingMessage(s.ticketFor(ctx, *t), d, running)
	}
	if err := s.Queue(ctx, tx, store.Message{TaskID: t.ID, Role: store.SessionRoleMain, Kind: MessageChecks, Body: body}); err != nil {
		return false, err
	}
	if checking {
		s.WakeStarts()
	}
	slog.Info("checks came due; sent them to the coder", "task", t.ID, "deploy", c.DeployID, "checks", ids, "running", len(running))
	return true, nil
}

// reopenToCheck reopens closed ticket t to run a later check that came due:
// it is checking, no longer closed, until its checks are resolved.
func reopenToCheck(ctx context.Context, tx store.Tx, t store.Task) (*store.Task, error) {
	reopened, err := tx.UpdateTask(ctx, t.ID, func(t *store.Task) error {
		// The close removed its worktree; the checker gets its own.
		t.Stage, t.ClosedAt, t.Worktree = store.StageChecking, time.Time{}, ""
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("reopen %s to run its check: %w", t.ID, err)
	}
	slog.Info("a later check came due on a closed ticket; reopened it to run it", "task", t.ID, "ticket", t.Ticket)
	return reopened, nil
}

// deferUnsentRetro takes back the retro prompt of t not yet sent when a
// check due at the deploy is added after it was asked: the retro comes
// after validating, once the last such check is resolved (prepareResumeClose
// asks it again). A retro already delivered runs; its end waits for the
// check before raising the card (releaseClose).
func deferUnsentRetro(ctx context.Context, tx store.Tx, t store.Task) error {
	if t.Retro != store.RetroAsked {
		return nil
	}
	n, err := tx.DropPending(ctx, t.ID, store.SessionRoleMain, "a check due at the deploy was added; the retro comes after it", MessageRetro)
	if err != nil || n == 0 {
		return err
	}
	if _, err := tx.UpdateTask(ctx, t.ID, func(t *store.Task) error {
		t.Retro = ""
		return nil
	}); err != nil {
		return err
	}
	slog.Info("a check due at the deploy came before the retro was sent; the retro waits for it", "task", t.ID)
	return nil
}

// holdOpenCloseCard takes the task's open close card back off the page,
// held, when a check due at the deploy is added or runs after the card was
// raised: the close waits for the check, and its pass raises the card again.
func holdOpenCloseCard(ctx context.Context, tx store.Tx, taskID string) error {
	open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestClose, Held: true})
	if err != nil {
		return err
	}
	for _, r := range open {
		if r.State != store.RequestOpen && r.State != store.RequestHeld {
			continue
		}
		if _, err := tx.UpdateRequest(ctx, r.ID, store.EventRequestCancelled, func(r *store.Request) error {
			r.State = store.RequestCancelled
			return nil
		}); err != nil {
			return err
		}
		if _, err := tx.UpdateTask(ctx, taskID, func(t *store.Task) error {
			t.HeldClose = string(r.Payload)
			return nil
		}); err != nil {
			return err
		}
		slog.Info("a check due at the deploy came after the close card; it waits for the check", "task", taskID, "request", r.ID)
	}
	return nil
}

// checksHoldClose reports whether the task's close waits on its checks: one
// due at the deploy is not resolved yet.
func checksHoldClose(ctx context.Context, q interface {
	ListChecks(context.Context, store.CheckFilter) ([]store.Check, error)
}, taskID string) (bool, error) {
	open, err := q.ListChecks(ctx, store.CheckFilter{TaskID: taskID, States: unresolvedChecks})
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(open, func(c store.Check) bool { return c.Offset == 0 }), nil
}

// holdForChecks holds card, the close card step would raise or hold for the
// retro, while a check due at the deploy is unresolved; the last pass or
// Accept picks it up (prepareResumeClose). The retro comes after validating.
func holdForChecks(t store.Task, card *request.Close, step closeStep) (closeStep, error) {
	if t.Kind != store.TaskKindTask {
		return step, nil
	}
	payload, err := json.Marshal(card)
	if err != nil {
		return nil, fmt.Errorf("encode the close card: %w", err)
	}
	return func(ctx context.Context, tx store.Tx) (string, error) {
		hold, err := checksHoldClose(ctx, tx, t.ID)
		if err != nil {
			return "", err
		}
		if !hold {
			return step(ctx, tx)
		}
		if _, err := tx.UpdateTask(ctx, t.ID, func(t *store.Task) error {
			t.HeldClose = string(payload)
			return nil
		}); err != nil {
			return "", err
		}
		slog.Info("the close waits for the checks due at the deploy", "task", t.ID)
		return "", nil
	}, nil
}

// validating reports whether t holds its close for its checks: the card is
// held and a check due at the deploy is unresolved, whatever the retro did.
func (s *Service) validating(ctx context.Context, t store.Task) (bool, error) {
	if t.HeldClose == "" {
		return false, nil
	}
	return checksHoldClose(ctx, s.store, t.ID)
}

// validatingNow reports whether the task is validating as its step says:
// a check runs or failed, or one due at the current deploy is still to run.
// Closing it from a card waits; Ben's close by hand does not.
func (s *Service) validatingNow(ctx context.Context, taskID string) (bool, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return false, err
	}
	deployed, err := s.hasDeploy(ctx, *t)
	if err != nil {
		return false, err
	}
	cs, err := s.store.ListChecks(ctx, store.CheckFilter{TaskID: taskID, States: unresolvedChecks})
	if err != nil {
		return false, err
	}
	return stepChecks(cs, deployed), nil
}

// refuseWhileValidating refuses a close from a card while the task is
// validating: what ends it then is its checks, or Ben closing it by hand.
func (s *Service) refuseWhileValidating(ctx context.Context, taskID string) error {
	v, err := s.validatingNow(ctx, taskID)
	if err != nil || !v {
		return err
	}
	return validate.Errorf("%s is validating: its checks run against the deploy first (the page lists them). "+
		"Close it by hand (Close task) to end it anyway", taskID)
}

// prepareResumeClose reads what going on with a close that waited for the
// task's checks needs, and returns the write that does it once no check due
// at the deploy is left: the retro if none was taken, then the close card,
// as afterDeploy would have. It writes nothing while one is, or while the
// retro runs, whose end raises the card (releaseClose).
func (s *Service) prepareResumeClose(ctx context.Context, taskID string) (checkpointStep, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if t.HeldClose == "" || t.Retro == store.RetroAsked {
		return func(context.Context, store.Tx) error { return nil }, nil
	}
	var card request.Close
	if err := json.Unmarshal([]byte(t.HeldClose), &card); err != nil {
		return nil, fmt.Errorf("read the close card %s held: %w", t.ID, err)
	}
	step, err := s.closeAfterRetro(ctx, *t, &card)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, tx store.Tx) error {
		cur, err := tx.GetTask(ctx, taskID)
		if err != nil || cur.HeldClose != t.HeldClose || cur.Retro != t.Retro {
			return err
		}
		if hold, err := checksHoldClose(ctx, tx, taskID); err != nil || hold {
			return err
		}
		if err := clearHeldClose(ctx, tx, taskID); err != nil {
			return err
		}
		slog.Info("the checks due at the deploy are resolved; the close goes on", "task", taskID)
		_, err = step(ctx, tx)
		return err
	}, nil
}

// checkFailedCard is Ben's card for check c of t, which its coder reported
// failed after deploy d.
func checkFailedCard(t store.Task, c store.Check, d *store.Deploy) request.Question {
	after := ""
	if d != nil {
		after = fmt.Sprintf(" after %s", deployText(*d))
	}
	return request.Question{
		Text:    request.QuestionWithin(fmt.Sprintf("A check of %s failed%s: %s", taskName(t), after, c.What)),
		Options: []string{optionSendBack, optionAccept},
		Context: request.ContextWithin(c.Evidence),
		Action:  request.ActionCheckFailed,
		Key:     checkCardKey + c.ID,
	}
}

// answerCheckFailed carries out Ben's answer to a failed check's card. On
// Send back the work goes back to the coder with the evidence, as a new
// ship attempt, with the check made again for its deploy. On Accept the
// failure stands, which counts as resolved.
func (s *Service) answerCheckFailed(ctx context.Context, req store.Request, a request.Answer) (*store.Request, error) {
	q, err := questionOf(req)
	if err != nil {
		return nil, err
	}
	id, ok := strings.CutPrefix(q.Key, checkCardKey)
	if !ok {
		return nil, fmt.Errorf("%s names no check", req.ID)
	}
	accept := chosen(q, a.Option) == optionAccept
	var resume checkpointStep
	if accept {
		if resume, err = s.prepareResumeClose(ctx, req.TaskID); err != nil {
			return nil, err
		}
	} else {
		release, err := s.prepareCheckingSendBack(ctx, req.TaskID)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	pl, err := s.planOfTask(ctx, req.TaskID)
	if err != nil {
		return nil, err
	}
	answered, err := s.recordAnswer(ctx, req.ID, a, func(ctx context.Context, tx store.Tx) error {
		c, err := tx.GetCheck(ctx, id)
		if err != nil {
			return err
		}
		if c.State != checks.Failed {
			return nil
		}
		if accept {
			accepted, err := tx.UpdateCheck(ctx, id, func(c *store.Check) error {
				c.State = checks.Accepted
				return nil
			})
			if err != nil {
				return err
			}
			if err := s.tellPlanOfChecks(ctx, tx, pl, *accepted); err != nil {
				return err
			}
			return resume(ctx, tx)
		}
		return s.sendCheckBack(ctx, tx, pl, *c)
	})
	if err != nil {
		return nil, err
	}
	slog.Info("Ben answered a failed check", "task", req.TaskID, "check", id, "accepted", accept)
	s.WakePlans()
	s.WakeStarts()
	return answered, nil
}

// sendCheckBack sends failed check c back to the coder: the work starts its
// next ship attempt in coding, with the check made again, waiting for that
// attempt's deploy.
func (s *Service) sendCheckBack(ctx context.Context, tx store.Tx, pl *store.Task, c store.Check) error {
	if err := s.sendCheckBackTo(ctx, tx, c); err != nil {
		return err
	}
	sent, err := tx.GetCheck(ctx, c.ID)
	if err != nil {
		return err
	}
	return s.tellPlanOfChecks(ctx, tx, pl, *sent)
}

// sendCheckBackTo moves failed check c's work back to its coder, a new
// attempt in coding, or the queue for a ticket reopened to check.
func (s *Service) sendCheckBackTo(ctx context.Context, tx store.Tx, c store.Check) error {
	if _, err := tx.UpdateCheck(ctx, c.ID, func(c *store.Check) error {
		c.State = checks.SentBack
		return nil
	}); err != nil {
		return err
	}
	t, err := tx.GetTask(ctx, c.TaskID)
	if err != nil {
		return err
	}
	if err := reopenShipped(ctx, tx, *t); err != nil {
		return err
	}
	again, err := tx.CreateCheck(ctx, store.Check{TaskID: c.TaskID, What: c.What, Offset: c.Offset},
		store.Timer{AfterEvent: eventDeploy, Reason: c.What})
	if err != nil {
		return err
	}
	if err := cancelReadyCards(ctx, tx, t.ID); err != nil {
		return err
	}
	if err := cancelLoopQuestions(ctx, tx, t.ID); err != nil {
		return err
	}
	if err := tx.ResetLoop(ctx, t.ID); err != nil {
		return err
	}
	if err := setApproval(t.ID, "", "")(ctx, tx); err != nil {
		return err
	}
	if t.Stage == store.StageChecking {
		return s.sendCheckingBack(ctx, tx, *t, c, again.ID)
	}
	if err := toStage(ctx, tx, t.ID, store.StageCoding); err != nil {
		return err
	}
	return s.Queue(ctx, tx, store.Message{TaskID: t.ID, Role: store.SessionRoleMain, Kind: MessageCheckSentBack,
		Body: checkSentBackMessage(c, again.ID)})
}

// sendCheckingBack sends a ticket reopened to run a later check back to be
// fixed: its checker is gone and its scratch worktree removed
// (prepareCheckingSendBack), so it is queued, with the failure in its first
// message, and the ordinary start makes its branch and worktree and moves
// the ticket to In Progress.
func (s *Service) sendCheckingBack(ctx context.Context, tx store.Tx, t store.Task, c store.Check, again string) error {
	others, err := s.rearmRunning(ctx, tx, t.ID, store.Timer{AfterEvent: eventDeploy},
		"the ticket was sent back to be fixed; the check runs again after the fix's deploy")
	if err != nil {
		return err
	}
	if _, err := tx.UpdateTask(ctx, t.ID, func(t *store.Task) error {
		t.Stage, t.Worktree = store.StageQueued, ""
		t.StartError, t.StartAttempts = "", 0
		return nil
	}); err != nil {
		return err
	}
	slog.Info("Ben sent a ticket's failed later check back; it is queued to be fixed", "task", t.ID, "check", c.ID, "rearmed", len(others))
	return s.Queue(ctx, tx, store.Message{TaskID: t.ID, Role: store.SessionRoleMain, Kind: MessageCheckSentBack,
		Body: coderKickoff(s.ticketFor(ctx, t)) + "\n\n" + checkingSentBackMessage(c, again, others)})
}

// cancelChecks cancels the task's unresolved checks, and closes the cards
// of its failed ones, when Ben ends the ticket by hand.
func cancelChecks(ctx context.Context, tx store.Tx, taskID string) error {
	open, err := tx.ListChecks(ctx, store.CheckFilter{TaskID: taskID, States: unresolvedChecks})
	if err != nil {
		return err
	}
	for _, c := range open {
		if _, err := tx.UpdateTimer(ctx, c.TimerID, func(tm *store.Timer) error {
			tm.State = store.TimerCancelled
			return nil
		}); err != nil && !errors.Is(err, store.ErrTimerEnded) {
			return err
		}
		if _, err := tx.UpdateCheck(ctx, c.ID, func(c *store.Check) error {
			c.State = checks.Cancelled
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// checksOf are those of cs that are task taskID's.
func checksOf(cs []store.Check, taskID string) []store.Check {
	var out []store.Check
	for _, c := range cs {
		if c.TaskID == taskID {
			out = append(out, c)
		}
	}
	return out
}

// stepChecks says, of a task's checks, whether it is validating: a check
// runs or failed, or the current attempt is deployed with a check due at
// the deploy still to run.
func stepChecks(cs []store.Check, deployed bool) bool {
	return slices.ContainsFunc(cs, func(c store.Check) bool {
		return c.State == checks.Running || c.State == checks.Failed || deployed && c.State == checks.Waiting && c.Offset == 0
	})
}

// planOfTask is the plan the task's ticket is under, nil when none.
func (s *Service) planOfTask(ctx context.Context, taskID string) (*store.Task, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	return s.planOf(ctx, *t)
}

// finishedChecks are the states a check ends in that the planner hears of.
var finishedChecks = []checks.State{checks.Passed, checks.Failed, checks.Accepted, checks.SentBack}

// tellPlanOfChecks tells plan pl, until it is closed, that the checks of
// c's ticket against c's deploy finished, once none of them is still
// running: checks of one deploy that finish together make one message. A
// failure Ben sends back while others still ran is told then, when they
// are made to wait for the fix.
func (s *Service) tellPlanOfChecks(ctx context.Context, tx store.Tx, pl *store.Task, c store.Check) error {
	if pl == nil {
		return nil
	}
	plan, err := tx.GetTask(ctx, pl.ID)
	if err != nil {
		return err
	}
	if !plan.ClosedAt.IsZero() {
		return nil
	}
	all, err := tx.ListChecks(ctx, store.CheckFilter{TaskID: c.TaskID})
	if err != nil {
		return err
	}
	var finished []store.Check
	for _, o := range all {
		if o.DeployID != c.DeployID {
			continue
		}
		if o.State == checks.Running {
			return nil
		}
		if slices.Contains(finishedChecks, o.State) {
			finished = append(finished, o)
		}
	}
	t, err := tx.GetTask(ctx, c.TaskID)
	if err != nil {
		return err
	}
	var d *store.Deploy
	if c.DeployID != "" {
		if d, err = tx.GetDeploy(ctx, c.DeployID); err != nil {
			return err
		}
	}
	return s.Queue(ctx, tx, store.Message{TaskID: plan.ID, Role: store.SessionRoleMain, Kind: MessagePlanCheckFinished,
		Body: planCheckFinished(plan.Ticket, cmp.Or(t.Ticket, t.ID), d, finished)})
}
