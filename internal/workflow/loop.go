package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const (
	FeedbackLimit  = 8000
	ApprovalLimit  = 400
	ReadyNoteLimit = 1000

	// KickoffTextLimit is how much of the ticket's description the coder's
	// first message carries.
	KickoffTextLimit = 6000
	// kickoffLinearTimeout bounds the Linear read that holds up the start.
	kickoffLinearTimeout = 10 * time.Second

	// maxReviewerStarts failed starts in a row send the work to Ben.
	maxReviewerStarts = 3

	optionOneMore    = 1
	optionAskAgain   = 1
	optionReviewMine = 2
)

const (
	MessageReviewKickoff store.MessageKind = "review_kickoff"
	MessageLoopFeedback  store.MessageKind = "loop_feedback"
	MessageLoopRereview  store.MessageKind = "loop_rereview"
	MessageLoopNudge     store.MessageKind = "loop_nudge"
)

// Ticket is what an agent is told about the work: the Linear ticket's ID,
// title, text and link, or for a task with no ticket its title.
type Ticket struct {
	ID    string
	Title string
	Text  string
	URL   string
}

func (tk Ticket) name() string {
	if tk.ID == "" {
		return tk.Title
	}
	return tk.ID + ": " + tk.Title
}

// ticketFor is the task's ticket as the task row has it. The prompts sent
// from hooks use it, so it never waits on Linear.
func (s *Service) ticketFor(_ context.Context, t store.Task) Ticket {
	return Ticket{ID: t.Ticket, Title: t.Title}
}

// kickoffTicket is the ticket with its link and description from Linear.
// Without a key, or with Linear failing, it is the ticket as the task row has
// it; the coder reads the rest with hopper ticket.
func (s *Service) kickoffTicket(ctx context.Context, t store.Task) Ticket {
	tk := s.ticketFor(ctx, t)
	if t.Ticket == "" || s.linear == nil {
		return tk
	}
	ctx, cancel := context.WithTimeout(ctx, kickoffLinearTimeout)
	defer cancel()
	got, err := s.linear.Ticket(ctx, t.Ticket)
	if err != nil {
		slog.Warn("read the ticket for the coder's first message; sending the title only", "task", t.ID, "ticket", t.Ticket, "err", err)
		return tk
	}
	if got.Title != "" {
		tk.Title = got.Title
	}
	tk.URL = got.URL
	tk.Text = clipTicketText(got.Description)
	return tk
}

// clipTicketText keeps a long description from swamping the first message.
func clipTicketText(text string) string {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) <= KickoffTextLimit {
		return text
	}
	return strings.TrimSpace(string([]rune(text)[:KickoffTextLimit])) + "\n\n[The description is cut here; `hopper ticket` prints all of it.]"
}

// Feedback records the reviewer's verdict that the work needs changes and
// queues it for the coder. The round ends with it.
func (s *Service) Feedback(ctx context.Context, sessionID, body string) (*store.Loop, error) {
	if err := validate.Text("feedback", body, FeedbackLimit); err != nil {
		return nil, err
	}
	sess, err := s.loopSession(ctx, sessionID, store.SessionRoleReview, "feedback")
	if err != nil {
		return nil, err
	}
	var saved *store.Loop
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		l, err := reviewersMove(ctx, tx, sess.TaskID)
		if err != nil {
			return err
		}
		if _, err := tx.AddLoopEvent(ctx, store.LoopEvent{
			TaskID: sess.TaskID, Round: l.Round, Type: store.LoopFeedback, Body: body, SessionID: sess.ID,
		}); err != nil {
			return err
		}
		round := l.Round
		l.Round++
		l.WaitingOn = store.WaitingOnCoder
		if err := tx.SaveLoop(ctx, l); err != nil {
			return err
		}
		saved = l
		return s.Queue(ctx, tx, store.Message{
			TaskID: sess.TaskID, Role: store.SessionRoleMain, Kind: MessageLoopFeedback, Body: loopFeedback(round, body),
		})
	})
	if err != nil {
		return nil, err
	}
	slog.Info("the reviewer gave feedback", "task", sess.TaskID, "round", saved.Round-1)
	return saved, nil
}

// Approve records the reviewer's approval and hands the work to Ben with
// the reviewer's summary.
func (s *Service) Approve(ctx context.Context, sessionID, summary string) (*store.Loop, error) {
	if err := validate.Text("summary", summary, ApprovalLimit); err != nil {
		return nil, err
	}
	sess, err := s.loopSession(ctx, sessionID, store.SessionRoleReview, "approve")
	if err != nil {
		return nil, err
	}
	coder, err := s.coderSession(ctx, sess.TaskID)
	if err != nil {
		return nil, err
	}
	next, err := s.briefNext(ctx, sess.TaskID)
	if err != nil {
		return nil, err
	}
	var saved *store.Loop
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		l, err := reviewersMove(ctx, tx, sess.TaskID)
		if err != nil {
			return err
		}
		if _, err := tx.AddLoopEvent(ctx, store.LoopEvent{
			TaskID: sess.TaskID, Round: l.Round, Type: store.LoopApprove, Body: summary, SessionID: sess.ID,
		}); err != nil {
			return err
		}
		l.Round++
		saved = l
		return toBen(ctx, tx, sess.TaskID, l, coder, request.Review{Summary: summary, Next: next})
	})
	if err != nil {
		return nil, err
	}
	slog.Info("the reviewer approved; sent to Ben", "task", sess.TaskID, "round", saved.Round-1)
	return saved, nil
}

// Ready records the coder's note on what it changed for the reviewer's
// feedback. The re-review goes out when the coder's turn ends, with the note.
func (s *Service) Ready(ctx context.Context, sessionID, note string) (*store.Loop, error) {
	if err := validate.OptionalText("note", note, ReadyNoteLimit); err != nil {
		return nil, err
	}
	sess, err := s.loopSession(ctx, sessionID, store.SessionRoleMain, "ready")
	if err != nil {
		return nil, err
	}
	var current *store.Loop
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		l, err := agentLoop(ctx, tx, sess.TaskID)
		if err != nil {
			return err
		}
		if l.WaitingOn != store.WaitingOnCoder {
			return validate.Errorf("the reviewer has round %d; there is no feedback to answer. End your turn", l.Round)
		}
		current = l
		_, err = tx.AddLoopEvent(ctx, store.LoopEvent{
			TaskID: sess.TaskID, Round: l.Round - 1, Type: store.LoopReady, Body: note, SessionID: sess.ID,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return current, nil
}

// SkipReview sends a task's work straight to Ben. Before the agent review
// starts it marks the loop so the coder's finished turn goes to Ben; during
// it, Ben gets the work now.
func (s *Service) SkipReview(ctx context.Context, taskID string) (*store.Loop, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if t.Kind != store.TaskKindTask {
		return nil, validate.Errorf("%s is a %s; only tasks are reviewed", taskID, t.Kind)
	}
	coder, err := s.coderSession(ctx, taskID)
	if err != nil {
		return nil, err
	}
	var saved *store.Loop
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		t, err := tx.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		l, err := tx.GetLoop(ctx, taskID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		switch {
		case l != nil && l.Phase == store.LoopPhaseBen:
			return validate.Errorf("%s is already Ben's to review", taskID)
		case l != nil && t.Stage == store.StageReview:
			saved = l
			return toBen(ctx, tx, taskID, l, coder, request.Review{Summary: skippedSummary(l.Round)})
		case t.Stage == store.StageQueued || t.Stage == store.StageCoding:
			saved = &store.Loop{TaskID: taskID, Round: 1, Phase: store.LoopPhaseBen, WaitingOn: store.WaitingOnCoder}
			return tx.SaveLoop(ctx, saved)
		default:
			return validate.Errorf("%s is in %s; there is no agent review to skip", taskID, t.Stage)
		}
	})
	if err != nil {
		return nil, err
	}
	slog.Info("skip the agent review", "task", taskID, "stage", t.Stage)
	return saved, nil
}

// loopSession is the live session sessionID, which must hold role.
func (s *Service) loopSession(
	ctx context.Context,
	sessionID string,
	role store.SessionRole,
	verb string,
) (*store.Session, error) {
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if sess.Role != role {
		return nil, validate.Errorf("only the %s session runs review-loop %s; %s is the %s session", role, verb, sess.ID, sess.Role)
	}
	return sess, nil
}

// agentLoop is the task's loop while the reviewer agent has it.
func agentLoop(ctx context.Context, tx store.Tx, taskID string) (*store.Loop, error) {
	l, err := tx.GetLoop(ctx, taskID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, validate.Errorf("task %s has no agent review in progress", taskID)
	}
	if err != nil {
		return nil, err
	}
	if l.Phase != store.LoopPhaseAgent {
		return nil, validate.Errorf("the agent review of task %s is over; Ben has it", taskID)
	}
	return l, nil
}

// reviewersMove is the loop when the reviewer owes a verdict.
func reviewersMove(ctx context.Context, tx store.Tx, taskID string) (*store.Loop, error) {
	l, err := agentLoop(ctx, tx, taskID)
	if err != nil {
		return nil, err
	}
	if l.WaitingOn != store.WaitingOnReviewer {
		return nil, validate.Errorf("the verdict on round %d is in and the coder is answering it. End your turn", l.Round-1)
	}
	return l, nil
}

// toBen ends the agent phase: the task is in review, Ben has it, and the
// review card is raised for the coder's session, which takes his answer.
func toBen(
	ctx context.Context,
	tx store.Tx,
	taskID string,
	l *store.Loop,
	coder string,
	review request.Review,
) error {
	l.Phase = store.LoopPhaseBen
	l.WaitingOn = store.WaitingOnBen
	if err := tx.SaveLoop(ctx, l); err != nil {
		return err
	}
	_, err := tx.UpdateTask(ctx, taskID, func(t *store.Task) error {
		t.Stage = store.StageReview
		return nil
	})
	if err != nil {
		return err
	}
	if err := review.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(review)
	if err != nil {
		return fmt.Errorf("encode review: %w", err)
	}
	_, err = tx.CreateRequest(ctx, store.Request{
		TaskID:    taskID,
		SessionID: coder,
		Type:      store.RequestReview,
		Payload:   payload,
		RaisedBy:  store.RaisedByDaemon,
	})
	return err
}

// queueRereview sends the work back to the reviewer with the coder's note on
// the round's feedback.
func (s *Service) queueRereview(ctx context.Context, tx store.Tx, l *store.Loop) error {
	events, err := tx.ListLoopEvents(ctx, l.TaskID)
	if err != nil {
		return err
	}
	note := ""
	for _, e := range events {
		if e.Type == store.LoopReady && e.Round == l.Round-1 {
			note = e.Body
		}
	}
	if _, err := tx.AddLoopEvent(ctx, store.LoopEvent{TaskID: l.TaskID, Round: l.Round, Type: store.LoopRereview, Body: note}); err != nil {
		return err
	}
	l.WaitingOn = store.WaitingOnReviewer
	if err := tx.SaveLoop(ctx, l); err != nil {
		return err
	}
	return s.Queue(ctx, tx, store.Message{
		TaskID: l.TaskID, Role: store.SessionRoleReview, Kind: MessageLoopRereview,
		Body: loopRereview(l.Round, s.cfg.Review.MaxRounds+l.Extended, note),
	})
}

// raiseOnce raises a daemon question for the task unless one with the same
// action is open.
func raiseOnce(ctx context.Context, tx store.Tx, taskID string, q request.Question) (bool, error) {
	open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestQuestion})
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(open, func(r store.Request) bool { return questionAction(r) == q.Action }) {
		return false, nil
	}
	if err := q.Validate(); err != nil {
		return false, err
	}
	payload, err := json.Marshal(&q)
	if err != nil {
		return false, fmt.Errorf("encode question: %w", err)
	}
	_, err = tx.CreateRequest(ctx, store.Request{TaskID: taskID, Type: store.RequestQuestion, Payload: payload, RaisedBy: store.RaisedByDaemon})
	return err == nil, err
}

func questionAction(r store.Request) request.Action {
	var q request.Question
	if r.Type != store.RequestQuestion || json.Unmarshal(r.Payload, &q) != nil {
		return ""
	}
	return q.Action
}

func lastFeedback(events []store.LoopEvent) string {
	for _, e := range slices.Backward(events) {
		if e.Type == store.LoopFeedback {
			return e.Body
		}
	}
	return ""
}

// answerLoopCap gives the loop one more round, or sends the work to Ben.
func (s *Service) answerLoopCap(ctx context.Context, taskID string, option int) error {
	coder, err := s.coderSession(ctx, taskID)
	if err != nil {
		return err
	}
	return s.store.InTx(ctx, func(tx store.Tx) error {
		l, err := tx.GetLoop(ctx, taskID)
		if err != nil || l.Phase != store.LoopPhaseAgent || l.WaitingOn != store.WaitingOnCoder {
			return ignoreNotFound(err)
		}
		if option == optionOneMore {
			l.Extended++
			return s.queueRereview(ctx, tx, l)
		}
		events, err := tx.ListLoopEvents(ctx, taskID)
		if err != nil {
			return err
		}
		return toBen(ctx, tx, taskID, l, coder, request.Review{Summary: cappedSummary(l.Round-1, lastFeedback(events))})
	})
}

// answerReviewerSilent reminds the reviewer, or sends the work to Ben.
func (s *Service) answerReviewerSilent(ctx context.Context, taskID string, option int) error {
	coder, err := s.coderSession(ctx, taskID)
	if err != nil {
		return err
	}
	return s.store.InTx(ctx, func(tx store.Tx) error {
		l, err := tx.GetLoop(ctx, taskID)
		if err != nil || l.Phase != store.LoopPhaseAgent || l.WaitingOn != store.WaitingOnReviewer {
			return ignoreNotFound(err)
		}
		if option == optionAskAgain {
			return s.Queue(ctx, tx, store.Message{
				TaskID: taskID, Role: store.SessionRoleReview, Kind: MessageLoopNudge, Body: reviewerNudge(l.Round),
			})
		}
		return toBen(ctx, tx, taskID, l, coder, request.Review{Summary: silentSummary(l.Round)})
	})
}

func ignoreNotFound(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

// PollReviewers starts the reviewer of each task whose agent review has
// none launched. A reviewer that fails to start three times in a row sends
// the work to Ben.
func (s *Service) PollReviewers(ctx context.Context) error {
	if s.startReviewer == nil {
		return nil
	}
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return err
	}
	var errs []error
	for _, t := range tasks {
		if t.Kind != store.TaskKindTask || t.Stage != store.StageReview {
			continue
		}
		if err := s.maybeStartReviewer(ctx, t.ID); err != nil {
			errs = append(errs, fmt.Errorf("start the reviewer of %s: %w", t.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) maybeStartReviewer(ctx context.Context, taskID string) error {
	l, err := s.store.GetLoop(ctx, taskID)
	if err != nil || l.Phase != store.LoopPhaseAgent {
		return ignoreNotFound(err)
	}
	reviewers, err := s.reviewers(ctx, taskID)
	if err != nil {
		return err
	}
	launched := slices.DeleteFunc(slices.Clone(reviewers), func(sess store.Session) bool { return sess.TmuxName == "" })
	if slices.ContainsFunc(launched, func(sess store.Session) bool { return !sess.Ended() }) {
		return nil
	}
	if len(launched) > 0 {
		return s.reviewerExited(ctx, taskID)
	}
	// A daemon that stopped between launching a reviewer and recording it
	// left one running.
	if adopted, err := s.adoptUnrecorded(ctx, reviewers); err != nil || adopted {
		return err
	}
	sess, startErr := s.startReviewer(ctx, taskID)
	if startErr == nil {
		s.forgetReviewerStart(taskID)
		slog.Info("reviewer started", "task", taskID, "session", sess.ID, "harness", sess.Harness)
		return nil
	}
	// tmux may have launched the reviewer before the error; starting again
	// would put a second one in the worktree.
	running, err := s.reviewerRunning(ctx, taskID)
	if err != nil {
		return errors.Join(startErr, err)
	}
	if running {
		s.forgetReviewerStart(taskID)
		slog.Warn("the reviewer launched though its start failed", "task", taskID, "err", startErr)
		return nil
	}
	if s.noteReviewerStart(taskID) < maxReviewerStarts {
		return startErr
	}
	s.forgetReviewerStart(taskID)
	coder, err := s.coderSession(ctx, taskID)
	if err != nil {
		return errors.Join(startErr, err)
	}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		l, err := agentLoop(ctx, tx, taskID)
		if err != nil {
			return err
		}
		return toBen(ctx, tx, taskID, l, coder, request.Review{Summary: reviewerFailedSummary(startErr)})
	})
	if err != nil {
		return errors.Join(startErr, err)
	}
	slog.Warn("the reviewer did not start; sent to Ben", "task", taskID, "err", startErr)
	return nil
}

// reviewerExited sends the work to Ben when the reviewer's session ended in
// the agent review: a new reviewer would start without the rounds so far.
func (s *Service) reviewerExited(ctx context.Context, taskID string) error {
	coder, err := s.coderSession(ctx, taskID)
	if err != nil {
		return err
	}
	round := 0
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		l, err := tx.GetLoop(ctx, taskID)
		if err != nil || l.Phase != store.LoopPhaseAgent {
			return ignoreNotFound(err)
		}
		round = l.Round
		return toBen(ctx, tx, taskID, l, coder, request.Review{Summary: reviewerExitedSummary(l.Round)})
	})
	if err != nil {
		return err
	}
	if round > 0 {
		slog.Warn("the reviewer's session ended in the agent review; sent to Ben", "task", taskID, "round", round)
	}
	return nil
}

// reviewers is the task's reviewer sessions, ended ones included.
func (s *Service) reviewers(ctx context.Context, taskID string) ([]store.Session, error) {
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: taskID, IncludeEnded: true})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(sessions, func(sess store.Session) bool { return sess.Role != store.SessionRoleReview }), nil
}

// reviewerRunning reports whether a live reviewer launched, adopting one
// whose launch was not recorded.
func (s *Service) reviewerRunning(ctx context.Context, taskID string) (bool, error) {
	reviewers, err := s.reviewers(ctx, taskID)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(reviewers, func(sess store.Session) bool { return sess.TmuxName != "" && !sess.Ended() }) {
		return true, nil
	}
	return s.adoptUnrecorded(ctx, reviewers)
}

func (s *Service) noteReviewerStart(taskID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reviewerStarts[taskID]++
	return s.reviewerStarts[taskID]
}

func (s *Service) forgetReviewerStart(taskID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.reviewerStarts, taskID)
}

// coderSession is the task's newest live main session, which takes Ben's
// answer to a review card, or "" when there is none.
func (s *Service) coderSession(ctx context.Context, taskID string) (string, error) {
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: taskID})
	if err != nil {
		return "", err
	}
	for _, sess := range slices.Backward(sessions) {
		if sess.Role == store.SessionRoleMain {
			return sess.ID, nil
		}
	}
	return "", nil
}

func (s *Service) briefNext(ctx context.Context, taskID string) (string, error) {
	b, err := s.briefOrEmpty(ctx, taskID)
	if err != nil || len(b.Todo) == 0 {
		return "", err
	}
	return request.NextWithin(b.Todo[0]), nil
}
