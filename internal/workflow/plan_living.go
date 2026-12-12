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

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const (
	MessagePlanSuggested store.MessageKind = "plan_suggested"
	MessagePlanLanded    store.MessageKind = "plan_landed"
	MessagePlanRetro     store.MessageKind = "plan_retro"
	MessageResumed       store.MessageKind = "resumed"

	maxSuggestLength = 2000
	maxReasonLength  = 400

	optionPause = 1
)

// Suggestion is a child's proposal to its plan, as hopper plan suggest makes
// it.
type Suggestion struct {
	SessionID string
	Kind      store.SuggestionKind
	Ticket    string
	What      string
	Why       string
}

// Suggest records a child's proposal on its plan and wakes the planner, at
// once or with the next batch (see wakeForSuggestions).
// A suggestion made during the child's retro is the step hopper takes for
// Ben with what the retro found, so it is recorded as an answered card by
// auto, whichever command made it.
func (s *Service) Suggest(ctx context.Context, sg Suggestion) (*store.PlanSuggestion, error) {
	sg.What, sg.Why, sg.Ticket = strings.TrimSpace(sg.What), strings.TrimSpace(sg.Why), strings.ToUpper(strings.TrimSpace(sg.Ticket))
	if err := validate.Text("what", sg.What, maxSuggestLength); err != nil {
		return nil, err
	}
	if err := validate.Text("why", sg.Why, maxSuggestLength); err != nil {
		return nil, err
	}
	sg.Kind = cmp.Or(sg.Kind, store.SuggestTicket)
	switch sg.Kind {
	case store.SuggestTicket, store.SuggestDesign:
		if sg.Ticket != "" {
			return nil, validate.Errorf("--ticket names the ticket a change is to; a %s suggestion has none", sg.Kind)
		}
	case store.SuggestChange:
		if !ticketPattern.MatchString(sg.Ticket) {
			return nil, validate.Errorf("a change names the ticket it is to: --ticket ENG-123")
		}
	default:
		return nil, validate.Errorf("unknown kind %q; use ticket, change or design", sg.Kind)
	}
	sess, err := s.liveSession(ctx, sg.SessionID)
	if err != nil {
		return nil, err
	}
	child, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return nil, err
	}
	pl, err := s.planOf(ctx, *child)
	if err != nil {
		return nil, err
	}
	if pl == nil {
		return nil, validate.Errorf("%s is not under a plan; hopper plan suggest is for a plan's tickets", cmp.Or(child.Ticket, child.ID))
	}
	var made store.PlanSuggestion
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		p, err := tx.GetPlan(ctx, pl.ID)
		if err != nil {
			return err
		}
		made = store.PlanSuggestion{
			ID: fmt.Sprintf("sg-%d", len(p.Suggestions)+1), Kind: sg.Kind, FromTask: child.ID, FromTicket: child.Ticket,
			Ticket: sg.Ticket, What: sg.What, Why: sg.Why, At: s.now(),
		}
		note := fmt.Sprintf("%s suggested %s: %s", cmp.Or(child.Ticket, child.ID), suggestionNoun(made), summaryLine(sg.What))
		if _, err := tx.UpdatePlan(ctx, pl.ID, note, func(p *store.Plan) error {
			p.Suggestions = append(p.Suggestions, made)
			return nil
		}); err != nil {
			return err
		}
		if child.Retro == store.RetroAsked && sess.Role == store.SessionRoleMain {
			q := retroSuggestedCard(*child, pl.Ticket, made)
			if _, err := s.createAnswered(ctx, tx, child.ID, store.RequestQuestion, &q, request.Answer{Option: 1}); err != nil {
				return err
			}
		}
		_, err = s.wakeForSuggestions(ctx, tx, *pl)
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.Info("a plan's child made a suggestion", "plan", pl.ID, "from", child.ID, "suggestion", made.ID, "kind", made.Kind)
	return &made, nil
}

func suggestionNoun(sg store.PlanSuggestion) string {
	switch sg.Kind {
	case store.SuggestChange:
		return "a change to " + sg.Ticket
	case store.SuggestDesign:
		return "a design correction"
	}
	return "a new ticket"
}

func summaryLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 120 {
		return string(r[:119]) + "…"
	}
	return s
}

// suggestionWakeEvery is the least time between two wakes of a planner for
// suggestions, so that a burst of them is one revision, not one each.
const suggestionWakeEvery = 15 * time.Minute

// wakeForSuggestions wakes the planner for the suggestions it has not been
// woken for: at most once every suggestionWakeEvery since the last wake it
// was given, not while its revision card is open, since the planner could
// not bring Ben another, and only when it is idle with nothing queued. The
// outbox holds a queued wake back while a revision is open too. Suggestions
// made while a wake waits join it. Those held back by the 15 minutes wait on
// the plan's one plan_wake timer, due when they are up, and only its firing
// wakes the planner for them; those held back by
// the revision or a busy planner wait for the plans loop, which calls this
// again. It reports whether it queued a wake.
func (s *Service) wakeForSuggestions(ctx context.Context, tx store.Tx, pl store.Task) (bool, error) {
	p, err := tx.GetPlan(ctx, pl.ID)
	if err != nil {
		return false, err
	}
	waiting := 0
	for _, sg := range p.Suggestions {
		if !sg.Decided && sg.WokenAt.IsZero() {
			waiting++
		}
	}
	if waiting == 0 {
		return false, nil
	}
	wakes, err := tx.ListMessages(ctx, store.MessageFilter{TaskID: pl.ID, Role: store.SessionRoleMain, Kind: MessagePlanSuggested})
	if err != nil {
		return false, err
	}
	var last time.Time
	queued := false
	for _, m := range wakes {
		switch {
		case m.State == store.MessagePending:
			queued = true
		case m.State == store.MessageDelivered && m.DeliveredAt.After(last):
			last = m.DeliveredAt
		}
	}
	now := s.now()
	stamp := func() error {
		if _, err := cancelTimers(ctx, tx, pl.ID, store.TimerPlanWake); err != nil {
			return err
		}
		_, err := tx.UpdatePlan(ctx, pl.ID, "", func(p *store.Plan) error {
			for i, sg := range p.Suggestions {
				if !sg.Decided && sg.WokenAt.IsZero() {
					p.Suggestions[i].WokenAt = now
				}
			}
			return nil
		})
		return err
	}
	if queued {
		// They join the wake still waiting for the planner.
		return false, stamp()
	}
	if next := last.Add(suggestionWakeEvery); !last.IsZero() && now.Before(next) {
		return false, s.planWakeAt(ctx, tx, pl.ID, next, waiting)
	}
	// Once a batch waits on the timer, its firing wakes the planner, not
	// the plans loop or another suggestion.
	pending, err := tx.ListTimers(ctx, store.TimerFilter{OwnerID: pl.ID, Kind: store.TimerPlanWake, State: store.TimerPending})
	if err != nil || len(pending) > 0 {
		return false, err
	}
	cards, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: pl.ID, Type: store.RequestReview})
	if err != nil {
		return false, err
	}
	if revisionOpen(cards) {
		return false, nil
	}
	if busy, err := coderBusy(ctx, tx, pl.ID); err != nil || busy {
		return false, err
	}
	if err := stamp(); err != nil {
		return false, err
	}
	slog.Info("woke the planner for suggestions", "plan", pl.ID, "suggestions", waiting)
	return true, s.wakePlanner(ctx, tx, pl.ID, MessagePlanSuggested, planSuggested(pl.Ticket, p.Auto))
}

// planWakeAt has the plan's one pending plan_wake timer due at at: it makes
// it, or moves the one there is.
func (s *Service) planWakeAt(ctx context.Context, tx store.Tx, planID string, at time.Time, waiting int) error {
	pending, err := tx.ListTimers(ctx, store.TimerFilter{OwnerID: planID, Kind: store.TimerPlanWake, State: store.TimerPending})
	if err != nil {
		return err
	}
	reason := fmt.Sprintf("Wake the planner for %s", plural(waiting, "1 suggestion", "suggestions"))
	if len(pending) == 0 {
		_, err := tx.CreateTimer(ctx, store.Timer{OwnerKind: store.TimerOwnerPlan, OwnerID: planID, Kind: store.TimerPlanWake, DueAt: at, Reason: reason})
		return err
	}
	if t := pending[0]; t.DueAt.Equal(at) && t.Reason == reason {
		return nil
	}
	_, err = tx.UpdateTimer(ctx, pending[0].ID, func(t *store.Timer) error {
		t.DueAt, t.Reason = at, reason
		return nil
	})
	return err
}

// firePlanWake wakes the planner for its waiting suggestions, as the plans
// loop would, once their 15 minutes are up.
func (s *Service) firePlanWake(ctx context.Context, tx store.Tx, t firedTimer) (bool, error) {
	pl, err := tx.GetTask(ctx, t.OwnerID)
	if err != nil || !pl.ClosedAt.IsZero() || pl.Stage != store.StageImplementing {
		return false, err
	}
	return s.wakeForSuggestions(ctx, tx, *pl)
}

// revisionOpen reports whether one of the plan's open cards is its revision.
func revisionOpen(cards []store.Request) bool {
	for _, r := range cards {
		var rv request.Review
		if r.State == store.RequestOpen && json.Unmarshal(r.Payload, &rv) == nil && rv.Stage == request.StageRevision {
			return true
		}
	}
	return false
}

// wakePlanner queues a message of kind for the planner, unless one of that
// kind is still waiting for it: the one waiting covers this occasion too.
func (s *Service) wakePlanner(ctx context.Context, tx store.Tx, planID string, kind store.MessageKind, body string) error {
	waiting, err := tx.ListMessages(ctx, store.MessageFilter{TaskID: planID, Role: store.SessionRoleMain, Kind: kind, State: store.MessagePending})
	if err != nil || len(waiting) > 0 {
		return err
	}
	return s.Queue(ctx, tx, store.Message{TaskID: planID, Role: store.SessionRoleMain, Kind: kind, Body: body})
}

// planOf is the plan a task is a child of, unless that plan is closed: the
// plan whose ticket is the task's parent. It is nil for a task under no plan.
func (s *Service) planOf(ctx context.Context, child store.Task) (*store.Task, error) {
	return s.planOfIn(ctx, child, store.TaskFilter{})
}

func (s *Service) planOfIn(ctx context.Context, child store.Task, filter store.TaskFilter) (*store.Task, error) {
	if child.ParentID == "" || child.Kind != store.TaskKindTask {
		return nil, nil
	}
	parent, err := s.store.GetParent(ctx, child.ParentID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if parent.Kind != store.ParentIssue || parent.Ticket == "" {
		return nil, nil
	}
	return s.planByTicket(ctx, parent.Ticket, filter)
}

func (s *Service) planByTicket(ctx context.Context, ticket string, filter store.TaskFilter) (*store.Task, error) {
	tasks, err := s.store.ListTasks(ctx, filter)
	if err != nil {
		return nil, err
	}
	// An open plan wins over a closed one on the same ticket.
	var found *store.Task
	for _, t := range tasks {
		if t.Kind != store.TaskKindPlan || t.Ticket != ticket {
			continue
		}
		if t.ClosedAt.IsZero() {
			return &t, nil
		}
		found = &t
	}
	return found, nil
}

// planSession is the plan whose agent sess is.
func (s *Service) planSession(ctx context.Context, sessionID, command string) (*store.Task, error) {
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return nil, err
	}
	if t.Kind != store.TaskKindPlan || sess.Role != store.SessionRoleMain {
		return nil, validate.Errorf("hopper plan %s is the planner's; %s is not a plan's agent", command, sessionID)
	}
	return t, nil
}

// OpenSuggestions are the suggestions on the planner's plan that Ben has not
// decided, oldest first.
func (s *Service) OpenSuggestions(ctx context.Context, sessionID string) ([]store.PlanSuggestion, error) {
	t, err := s.planSession(ctx, sessionID, "suggestions")
	if err != nil {
		return nil, err
	}
	p, err := s.store.GetPlan(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	open := []store.PlanSuggestion{}
	for _, sg := range p.Suggestions {
		if !sg.Decided {
			open = append(open, sg)
		}
	}
	return open, nil
}

// followPlan tells the planner of the tickets under its plan that landed or
// were dropped since it last heard, and once none is left open asks it for
// the plan's retro. Only the done check waits for Linear to be read: a task
// that settled is news at once.
func (s *Service) followPlan(ctx context.Context, t store.Task) error {
	p, err := s.store.GetPlan(ctx, t.ID)
	if err != nil || len(p.Filed) == 0 {
		return err
	}
	children, read, err := s.childrenInLinear(ctx, t)
	if err != nil {
		return err
	}
	if read {
		if p, err = s.recordChildren(ctx, t.ID, p, children); err != nil {
			return err
		}
	}
	open, ended, err := s.planTicketsState(ctx, t, p)
	if err != nil {
		return err
	}
	var news []string
	for _, id := range ended {
		if !slices.Contains(p.Heard, id) {
			news = append(news, id)
		}
	}
	cards, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: t.ID, Type: store.RequestReview})
	if err != nil {
		return err
	}
	retroRunning, err := s.childRetroRunning(ctx, t)
	if err != nil {
		return err
	}
	allEnded := len(open) == 0 && retroRunning == "" && (read || s.linear == nil) && undecided(p, cards) == ""
	if len(news) == 0 && (!allEnded || p.RetroAsked) {
		return nil
	}
	pending := ""
	if allEnded && !p.RetroAsked {
		if pending, err = s.planPendingChecks(ctx, t); err != nil {
			return err
		}
	}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil || cur.Stage != store.StageImplementing {
			return err
		}
		retro := allEnded && !p.RetroAsked
		note := ""
		if retro {
			note = "Every ticket landed or was dropped; the planner writes the retro"
		}
		if _, err := tx.UpdatePlan(ctx, t.ID, note, func(p *store.Plan) error {
			for _, id := range news {
				if !slices.Contains(p.Heard, id) {
					p.Heard = append(p.Heard, id)
				}
			}
			p.RetroAsked = p.RetroAsked || retro
			return nil
		}); err != nil {
			return err
		}
		if retro {
			return s.Queue(ctx, tx, store.Message{TaskID: t.ID, Role: store.SessionRoleMain, Kind: MessagePlanRetro, Body: planRetro(t.Ticket, news, pending)})
		}
		return s.Queue(ctx, tx, store.Message{TaskID: t.ID, Role: store.SessionRoleMain, Kind: MessagePlanLanded, Body: planLanded(t.Ticket, news, open, p.Auto)})
	})
	if err != nil {
		return err
	}
	slog.Info("told a planner of its tickets", "plan", t.ID, "ended", news, "open", len(open))
	return nil
}

// PlanRetro records the retro the planner wrote and moves the plan to done.
// The planner was asked for it once every ticket landed or was dropped.
func (s *Service) PlanRetro(ctx context.Context, sessionID, docID string) (*store.Task, error) {
	t, err := s.planSession(ctx, sessionID, "retro")
	if err != nil {
		return nil, err
	}
	item, err := s.planDocItem(ctx, *t, docID)
	if err != nil {
		return nil, err
	}
	p, err := s.store.GetPlan(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	open, _, err := s.planTicketsState(ctx, *t, p)
	if err != nil {
		return nil, err
	}
	if child, err := s.childRetroRunning(ctx, *t); err != nil {
		return nil, err
	} else if child != "" {
		return nil, validate.Errorf("%s has its retro running or still to come, which can suggest more; hopper asks for the plan's retro once it ends", child)
	}
	var done *store.Task
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil {
			return err
		}
		p, err := tx.GetPlan(ctx, t.ID)
		if err != nil {
			return err
		}
		if cur.Stage != store.StageImplementing || !p.RetroAsked || len(open) > 0 {
			return validate.Errorf("%s is in stage %s with tickets still open; hopper asks for the retro once every ticket has landed or been dropped", t.ID, cur.Stage)
		}
		cards, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: t.ID, Type: store.RequestReview})
		if err != nil {
			return err
		}
		if why := undecided(p, cards); why != "" {
			return validate.Errorf("%s still waits on %s; the retro comes once Ben has decided it", t.ID, why)
		}
		if _, err := tx.UpdatePlan(ctx, t.ID, "Done: the retro is written", func(p *store.Plan) error {
			p.RetroDocID = item.DocID
			return nil
		}); err != nil {
			return err
		}
		if err := toStage(ctx, tx, t.ID, store.StageDone); err != nil {
			return err
		}
		done, err = tx.GetTask(ctx, t.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.Info("plan done", "task", t.ID, "ticket", t.Ticket, "retro", item.DocID)
	return done, nil
}

// childRetroRunning names a child of the plan whose own retro is running or
// still to come, which may suggest changes, or is empty when none is. A
// child landed or merged counts as ended for its news, but the plan is not
// done before its retro is.
func (s *Service) childRetroRunning(ctx context.Context, t store.Task) (string, error) {
	children, err := s.planChildren(ctx, t)
	if err != nil {
		return "", err
	}
	for _, c := range children {
		expected, err := s.retroExpected(ctx, c.task)
		if err != nil {
			return "", err
		}
		if expected {
			return cmp.Or(c.task.Ticket, c.task.ID), nil
		}
	}
	return "", nil
}

// retroExpected reports whether the open task's retro is running, or is
// still to be asked: its coder is live and no close card has been raised,
// as between landing and the deploy, or a merge and the next look at the PR.
// A close still held after the retro counts too: closePlanTickets closes the
// task only while its plan is open.
func (s *Service) retroExpected(ctx context.Context, t store.Task) (bool, error) {
	if t.Stage == store.StageClosed {
		return false, nil
	}
	if t.HeldClose != "" {
		return true, nil
	}
	if t.Retro == store.RetroDone {
		return false, nil
	}
	if t.Retro == store.RetroAsked {
		return true, nil
	}
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: t.ID})
	if err != nil {
		return false, err
	}
	if !slices.ContainsFunc(sessions, func(sess store.Session) bool { return sess.Role == store.SessionRoleMain }) {
		return false, nil
	}
	closes, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: t.ID, Type: store.RequestClose, IncludeClosed: true})
	if err != nil {
		return false, err
	}
	return len(closes) == 0, nil
}

// undecided names what the plan still waits on Ben for, a revision on his
// card or a suggestion, or is empty when nothing is.
func undecided(p *store.Plan, cards []store.Request) string {
	for _, r := range cards {
		var rv request.Review
		if json.Unmarshal(r.Payload, &rv) == nil && rv.Stage == request.StageRevision {
			return "the revision on " + r.ID
		}
	}
	for _, sg := range p.Suggestions {
		if !sg.Decided {
			return "suggestion " + sg.ID
		}
	}
	return ""
}

// PauseCall is a pause or resume of a plan's child: by its planner, when
// SessionID is set, or by Ben.
type PauseCall struct {
	SessionID string
	Ticket    string
	Reason    string
}

// PauseResult says what a pause did: paused the child, or, from the
// planner, asked Ben on RequestID.
type PauseResult struct {
	Task      *store.Task `json:"task"`
	RequestID string      `json:"request_id,omitempty"`
}

// PauseChild pauses a plan's child: at once for Ben, and on Ben's answer to
// a card for its planner.
func (s *Service) PauseChild(ctx context.Context, c PauseCall) (*PauseResult, error) {
	c.Reason = strings.TrimSpace(c.Reason)
	if err := validate.Text("reason", c.Reason, maxReasonLength); err != nil {
		return nil, err
	}
	child, pl, err := s.pauseTarget(ctx, c, "pause")
	if err != nil {
		return nil, err
	}
	if child.Paused() {
		return nil, validate.Errorf("%s is paused already: %s", child.Ticket, child.PauseReason)
	}
	if child.Stage == store.StageLanded || child.Stage == store.StageClosed || child.Stage == store.StageLanding {
		return nil, validate.Errorf("%s is %s; there is no work left to pause", child.Ticket, child.Stage)
	}
	who, err := s.pauser(ctx, c, pl.ID)
	if err != nil {
		return nil, err
	}
	if who != "" {
		paused, err := s.pause(ctx, child.ID, pl, c.Reason, who)
		if err != nil {
			return nil, err
		}
		return &PauseResult{Task: paused}, nil
	}
	q := request.Question{
		Text:    request.QuestionWithin(fmt.Sprintf("Pause %s? %s", child.Ticket, c.Reason)),
		Options: []string{"Pause", "Don't pause"},
		Context: "The plan's agent asks. A paused task stops at the end of its turn and keeps its worktree; the planner resumes it once its ticket is revised.",
		Action:  request.ActionPlanPause,
	}
	if err := q.Validate(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(&q)
	if err != nil {
		return nil, fmt.Errorf("encode question: %w", err)
	}
	var id string
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		req, err := tx.CreateRequest(ctx, store.Request{TaskID: pl.ID, SessionID: c.SessionID, Type: store.RequestQuestion, Payload: payload, RaisedBy: store.RaisedByDaemon})
		if err != nil {
			return err
		}
		id = req.ID
		_, err = tx.UpdatePlan(ctx, pl.ID, fmt.Sprintf("Asked Ben to pause %s: %s", child.Ticket, c.Reason), func(p *store.Plan) error {
			p.Pauses = append(p.Pauses, store.PlanPause{TaskID: child.ID, Ticket: child.Ticket, Reason: c.Reason, RequestID: id})
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &PauseResult{Task: child, RequestID: id}, nil
}

// pauser is who pauses a child at once, as the changelog names them: Ben,
// or the planner in auto mode. It is empty when the planner must ask Ben.
func (s *Service) pauser(ctx context.Context, c PauseCall, planID string) (string, error) {
	if c.SessionID == "" {
		return "Ben paused", nil
	}
	p, err := s.store.GetPlan(ctx, planID)
	if err != nil || !p.Auto {
		return "", err
	}
	return autoPaused, nil
}

const autoPaused = "Auto mode: the planner paused"

// RedirectChild records in the plan's changelog that its planner redirected
// a child, and why: the comment on the child's ticket wakes its agent, and
// this is what the plan's page keeps of it.
func (s *Service) RedirectChild(ctx context.Context, c PauseCall) (*store.Task, error) {
	c.Reason = strings.TrimSpace(c.Reason)
	if err := validate.Text("reason", c.Reason, maxReasonLength); err != nil {
		return nil, err
	}
	if c.SessionID == "" {
		return nil, validate.Errorf("hopper plan redirect is the planner's")
	}
	child, pl, err := s.pauseTarget(ctx, c, "redirect")
	if err != nil {
		return nil, err
	}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		p, err := tx.GetPlan(ctx, pl.ID)
		if err != nil {
			return err
		}
		who := "The planner redirected"
		if p.Auto {
			who = "Auto mode: the planner redirected"
		}
		_, err = tx.UpdatePlan(ctx, pl.ID, fmt.Sprintf("%s %s: %s", who, child.Ticket, c.Reason), func(*store.Plan) error { return nil })
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.Info("the planner redirected a plan's child", "task", child.ID, "plan", pl.ID)
	return child, nil
}

// pauseTarget is the child a pause or resume names and its plan: the
// planner's own child, or for Ben any plan's.
func (s *Service) pauseTarget(ctx context.Context, c PauseCall, verb string) (child, pl *store.Task, err error) {
	ticket := strings.ToUpper(strings.TrimSpace(c.Ticket))
	if !ticketPattern.MatchString(ticket) {
		return nil, nil, validate.Errorf("%q is not a ticket such as ENG-123", c.Ticket)
	}
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return nil, nil, err
	}
	i := slices.IndexFunc(tasks, func(t store.Task) bool { return t.Ticket == ticket })
	if i < 0 {
		return nil, nil, validate.Errorf("%s has no open task", ticket)
	}
	child = &tasks[i]
	if pl, err = s.planOf(ctx, *child); err != nil {
		return nil, nil, err
	}
	if pl == nil {
		return nil, nil, validate.Errorf("%s is not under a plan; hopper plan %s is for a plan's tickets", ticket, verb)
	}
	if c.SessionID != "" {
		mine, err := s.planSession(ctx, c.SessionID, verb)
		if err != nil {
			return nil, nil, err
		}
		if mine.ID != pl.ID {
			return nil, nil, validate.Errorf("%s is under %s, not your plan %s", ticket, pl.Ticket, mine.Ticket)
		}
	}
	return child, pl, nil
}

// pause marks the child paused, notes it in its plan's changelog, and stops
// nothing at once: a turn under way ends as usual, and the pause holds
// whatever would start the next.
func (s *Service) pause(ctx context.Context, childID string, pl *store.Task, reason, who string) (*store.Task, error) {
	var paused *store.Task
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		if who == autoPaused {
			p, err := tx.GetPlan(ctx, pl.ID)
			if err != nil {
				return err
			}
			if !p.Auto {
				return validate.Errorf("Ben turned auto mode off meanwhile; run hopper plan pause again to ask him")
			}
		}
		var err error
		paused, err = tx.UpdateTask(ctx, childID, func(t *store.Task) error {
			if t.Paused() {
				return validate.Errorf("%s is paused already", t.Ticket)
			}
			t.PausedAt, t.PauseReason = s.now(), reason
			return nil
		})
		if err != nil {
			return err
		}
		_, err = tx.UpdatePlan(ctx, pl.ID, fmt.Sprintf("%s %s: %s", who, paused.Ticket, reason), func(*store.Plan) error { return nil })
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.Info("paused a plan's child", "task", childID, "plan", pl.ID, "reason", reason)
	return paused, nil
}

// answerPlanPause pauses the child on Pause, and tells the planner what Ben
// chose either way.
func (s *Service) answerPlanPause(ctx context.Context, req store.Request, option int) error {
	p, err := s.store.GetPlan(ctx, req.TaskID)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(p.Pauses, func(pp store.PlanPause) bool { return pp.RequestID == req.ID })
	if i < 0 {
		return fmt.Errorf("plan %s has no pause asked on %s", req.TaskID, req.ID)
	}
	pp := p.Pauses[i]
	pl, err := s.store.GetTask(ctx, req.TaskID)
	if err != nil {
		return err
	}
	body := fmt.Sprintf("Ben chose not to pause %s.", pp.Ticket)
	if option == optionPause {
		child, err := s.store.GetTask(ctx, pp.TaskID)
		if err != nil {
			return err
		}
		body = fmt.Sprintf("Ben paused %s. It stops at the end of its turn and keeps its worktree. Revise its ticket, then run `hopper plan resume %s --note \"...\"`.", pp.Ticket, pp.Ticket)
		if child.Paused() || !child.ClosedAt.IsZero() {
			body = fmt.Sprintf("%s was already paused or closed when Ben answered.", pp.Ticket)
		} else if _, err := s.pause(ctx, pp.TaskID, pl, pp.Reason, "Ben paused"); err != nil {
			return err
		}
	}
	return s.store.InTx(ctx, func(tx store.Tx) error {
		return s.Queue(ctx, tx, store.Message{TaskID: pl.ID, Role: store.SessionRoleMain, Kind: MessageBenChose, Body: body})
	})
}

// ResumeChild lifts a child's pause and tells its agent, whose next turn
// starts with that note and whatever was held for it.
func (s *Service) ResumeChild(ctx context.Context, c PauseCall) (*store.Task, error) {
	c.Reason = strings.TrimSpace(c.Reason)
	if err := validate.OptionalText("note", c.Reason, maxSuggestLength); err != nil {
		return nil, err
	}
	child, pl, err := s.pauseTarget(ctx, c, "resume")
	if err != nil {
		return nil, err
	}
	if !child.Paused() {
		return nil, validate.Errorf("%s is not paused", child.Ticket)
	}
	speaker := "Ben"
	if c.SessionID != "" {
		speaker = "The planner"
	}
	who := speaker + " resumed"
	var resumed *store.Task
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		var err error
		resumed, err = tx.UpdateTask(ctx, child.ID, func(t *store.Task) error {
			t.PausedAt, t.PauseReason = time.Time{}, ""
			return nil
		})
		if err != nil {
			return err
		}
		note := who + " " + child.Ticket
		if c.Reason != "" {
			note += ": " + summaryLine(c.Reason)
		}
		if _, err := tx.UpdatePlan(ctx, pl.ID, note, func(*store.Plan) error { return nil }); err != nil {
			return err
		}
		body := resumedText(child.Ticket, child.PauseReason, speaker, c.Reason)
		if child.Stage == store.StageQueued {
			if c.Reason == "" {
				return nil
			}
			body = resumedBeforeStartText(speaker, c.Reason)
		}
		return s.Queue(ctx, tx, store.Message{TaskID: child.ID, Role: store.SessionRoleMain, Kind: MessageResumed, Body: body})
	})
	if err != nil {
		return nil, err
	}
	slog.Info("resumed a plan's child", "task", child.ID, "plan", pl.ID)
	s.WakeStarts()
	s.wakeOutbox()
	return resumed, nil
}

// heldByPause reports whether a pause holds a message: everything but what
// Ben types to the session himself.
func heldByPause(t *store.Task, m *store.Message) bool {
	return t.Paused() && m.Kind != MessageSend && m.Kind != MessageSay
}

// planPendingChecks says how many later checks the plan's tickets still
// have to run, and when the last comes due, or "" for none.
func (s *Service) planPendingChecks(ctx context.Context, t store.Task) (string, error) {
	children, err := s.planChildren(ctx, t)
	if err != nil {
		return "", err
	}
	var due []time.Time
	for _, c := range children {
		due = append(due, c.pendingChecks...)
	}
	return pendingChecksText(due), nil
}

// PlanRef names a plan for a link to it.
type PlanRef struct {
	TaskID string `json:"task_id"`
	Ticket string `json:"ticket"`
	Title  string `json:"title"`
}

// ParentPlan is the plan task t is a ticket of, open, done or closed, or nil.
func (s *Service) ParentPlan(ctx context.Context, t store.Task) (*PlanRef, error) {
	p, err := s.planOfIn(ctx, t, store.TaskFilter{IncludeClosed: true})
	if err != nil || p == nil {
		return nil, err
	}
	return &PlanRef{TaskID: p.ID, Ticket: p.Ticket, Title: p.Title}, nil
}
