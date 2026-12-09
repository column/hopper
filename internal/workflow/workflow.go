package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
)

type SendFunc func(ctx context.Context, sessionID, msg string) (int, error)

// StartFunc starts a task's main session in its worktree.
type StartFunc func(ctx context.Context, taskID string) (*store.Session, error)

// Deps is what New needs. Later collaborators are added as fields here, so
// adding one does not break New's callers.
type Deps struct {
	Store *store.Store
	Send  SendFunc
	// StartSession is needed only where queued tasks are started.
	StartSession StartFunc
	// AdoptSession takes over a session a daemon stopped mid-start launched
	// but never recorded, and reports whether there was one running.
	AdoptSession func(ctx context.Context, sessionID string) (bool, error)
	// Config is the daemon's config; the zero value means config.Default.
	Config config.Config
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

type Service struct {
	store        *store.Store
	send         SendFunc
	startSession StartFunc
	adoptSession func(ctx context.Context, sessionID string) (bool, error)
	cfg          config.Config
	now          func() time.Time

	deliveryWake chan struct{}
	startWake    chan struct{}

	mu        sync.Mutex
	answering map[string]bool
	waiters   map[string]chan string
	// handed holds when each result was handed to a waiter, which must
	// acknowledge it before the task stops waiting on the run.
	handed map[string]time.Time
	// lastStart holds when each queued task last failed to start, to space
	// out the retries.
	lastStart map[string]time.Time
}

func New(d Deps) *Service {
	s := &Service{
		store:        d.Store,
		send:         d.Send,
		startSession: d.StartSession,
		adoptSession: d.AdoptSession,
		cfg:          d.Config,
		now:          d.Now,
		deliveryWake: make(chan struct{}, 1),
		startWake:    make(chan struct{}, 1),
		answering:    map[string]bool{},
		waiters:      map[string]chan string{},
		handed:       map[string]time.Time{},
		lastStart:    map[string]time.Time{},
	}
	if s.cfg.Concurrency == 0 {
		s.cfg = config.Default()
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

func (s *Service) Ask(
	ctx context.Context,
	sessionID string,
	q request.Question,
) (*store.Request, error) {
	if q.Action != "" {
		return nil, validate.Errorf("action is set only on questions the daemon raises")
	}
	return s.raise(ctx, sessionID, store.RequestQuestion, &q)
}

func (s *Service) Review(
	ctx context.Context,
	sessionID string,
	r request.Review,
) (*store.Request, error) {
	return s.raise(ctx, sessionID, store.RequestReview, &r)
}

// RaiseRun records a run request and the command composed from each step.
// The laptop composes and resolves the steps again before Ben sees them.
func (s *Service) RaiseRun(
	ctx context.Context,
	sessionID string,
	r run.Request,
) (*store.Request, error) {
	commands, err := r.Compose()
	if err != nil {
		return nil, err
	}
	runs := make([]store.Run, len(r.Steps))
	for i, step := range r.Steps {
		target, err := json.Marshal(step.Target)
		if err != nil {
			return nil, fmt.Errorf("encode step %d target: %w", i+1, err)
		}
		runs[i] = store.Run{
			Step:   i + 1,
			Site:   string(r.Site),
			Tool:   string(step.Tool),
			Target: target,
			Argv:   commands[i].Argv,
		}
	}
	return s.raise(ctx, sessionID, store.RequestRun, &request.Run{Request: r}, runs...)
}

func (s *Service) raise(
	ctx context.Context,
	sessionID string,
	typ store.RequestType,
	shape request.Shape,
	runs ...store.Run,
) (*store.Request, error) {
	if err := shape.Validate(); err != nil {
		return nil, err
	}
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(shape)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", typ, err)
	}
	return s.store.CreateRequest(ctx, store.Request{
		TaskID:    sess.TaskID,
		SessionID: sess.ID,
		Type:      typ,
		Payload:   payload,
		RaisedBy:  store.RaisedByAgent,
	}, runs...)
}

// Answer delivers the answer to the session that raised the request, then
// records it. Delivering first keeps the request open if the send fails, and
// means a turn that ends while the answer waits to be pasted still sees the
// request open, so it does not raise a review. A daemon question with an
// action goes to the daemon's handler instead of a session.
func (s *Service) Answer(
	ctx context.Context,
	id string,
	a request.Answer,
) (*store.Request, int, error) {
	if !s.claim(id) {
		return nil, 0, validate.Errorf("%s is already being answered", id)
	}
	defer s.release(id)

	req, err := s.store.GetRequest(ctx, id)
	if err != nil {
		return nil, 0, err
	}
	if req.State != store.RequestOpen {
		return nil, 0, validate.Errorf("%s is already %s", id, req.State)
	}
	shape, err := request.Decode(req.Type, req.Payload)
	if err != nil {
		return nil, 0, err
	}
	if err := request.ValidateAnswer(shape, a); err != nil {
		return nil, 0, err
	}
	var attempts int
	q, ok := shape.(*request.Question)
	handled := ok && q.Action != ""
	if handled {
		if err := s.act(ctx, *req, q.Action, a); err != nil {
			return nil, 0, fmt.Errorf("act on the answer to %s (it is still open): %w", id, err)
		}
	} else {
		attempts, err = s.send(ctx, req.SessionID, answerMessage(req.ID, shape, a))
		if err != nil {
			return nil, 0, fmt.Errorf("deliver the answer to %s (%s is still open): %w", req.SessionID, id, err)
		}
	}
	answer, err := json.Marshal(a)
	if err != nil {
		return nil, attempts, fmt.Errorf("encode answer: %w", err)
	}
	now := s.now()
	answered, err := s.store.UpdateRequest(ctx, id, store.EventRequestAnswered, func(r *store.Request) error {
		r.State = store.RequestAnswered
		r.Answer = answer
		r.AnsweredAt = now
		return nil
	})
	if err != nil {
		return nil, attempts, fmt.Errorf("record the answer to %s, which was delivered: %w", id, err)
	}
	if handled {
		s.WakeStarts()
	}
	return answered, attempts, nil
}

func answerMessage(
	id string,
	shape request.Shape,
	a request.Answer,
) string {
	switch shape := shape.(type) {
	case *request.Review:
		if shape.Approved(a) {
			return reviewApproved(id, shape.Next)
		}
		return reviewRedirected(id, a.Text)
	default:
		return questionAnswered(id, shape.Title(), a.Choice(shape.Choices()))
	}
}

func (s *Service) claim(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.answering[id] {
		return false
	}
	s.answering[id] = true
	return true
}

func (s *Service) release(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.answering, id)
}

func (s *Service) SetBrief(
	ctx context.Context,
	sessionID string,
	f brief.Fields,
) (*store.Brief, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if sess.Role != store.SessionRoleMain {
		return nil, validate.Errorf("only the main session writes the brief; %s is a %s session", sess.ID, sess.Role)
	}
	now := s.now()
	return s.store.UpdateBrief(ctx, sess.TaskID, store.EventBriefUpdated, func(b *store.Brief) error {
		b.Goal, b.Status = f.Goal, f.Status
		b.Done, b.Next, b.Decided = f.Done, f.Next, f.Decided
		b.SessionID, b.Turn = sess.ID, sess.Turn
		b.Stale = false
		b.UpdatedAt = now
		return nil
	})
}

// BeforeTurnEnd returns a reason to block the main session's turn from ending
// when the brief was not rewritten during it. It blocks once per turn; the
// second time the turn ends and the brief is marked stale.
func (s *Service) BeforeTurnEnd(ctx context.Context, sessionID string) (string, error) {
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return "", err
	}
	if sess.Role != store.SessionRoleMain || sess.Ended() {
		return "", nil
	}
	current, err := s.briefOrEmpty(ctx, sess.TaskID)
	if err != nil {
		return "", err
	}
	if current.WrittenIn(sess.ID, sess.Turn) {
		return "", nil
	}
	if current.StopBlockedIn(sess.ID, sess.Turn) {
		_, err := s.store.UpdateBrief(ctx, sess.TaskID, store.EventBriefStale, func(b *store.Brief) error {
			b.Stale = true
			return nil
		})
		return "", err
	}
	_, err = s.store.UpdateBrief(ctx, sess.TaskID, store.EventBriefStopBlocked, func(b *store.Brief) error {
		b.StopBlockedSession, b.StopBlockedTurn = sess.ID, sess.Turn
		return nil
	})
	if err != nil {
		return "", err
	}
	return briefMissing(fieldsOf(current)), nil
}

// AfterTurnEnd raises a review when the main session's turn ended with nothing
// open and nothing to wait on, so finished work always reaches Ben.
func (s *Service) AfterTurnEnd(ctx context.Context, sessionID string) error {
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if sess.Role != store.SessionRoleMain {
		return nil
	}
	open, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: sess.TaskID})
	if err != nil {
		return err
	}
	if len(open) > 0 {
		return nil
	}
	waits, err := s.store.ListWaits(ctx, store.WaitFilter{TaskID: sess.TaskID})
	if err != nil {
		return err
	}
	if len(waits) > 0 {
		return nil
	}
	current, err := s.briefOrEmpty(ctx, sess.TaskID)
	if err != nil {
		return err
	}
	review := request.Review{Summary: request.SummaryWithin(current.Status)}
	if review.Summary == "" {
		review.Summary = noBriefSummary
	}
	if len(current.Next) > 0 {
		review.Next = current.Next[0]
	}
	payload, err := json.Marshal(review)
	if err != nil {
		return fmt.Errorf("encode review: %w", err)
	}
	req, err := s.store.CreateRequest(ctx, store.Request{
		TaskID:    sess.TaskID,
		SessionID: sess.ID,
		Type:      store.RequestReview,
		Payload:   payload,
		RaisedBy:  store.RaisedByDaemon,
	})
	if err != nil {
		return fmt.Errorf("raise review: %w", err)
	}
	slog.Info("turn ended with nothing asked; raised a review", "task", sess.TaskID, "session", sess.ID, "request", req.ID)
	return nil
}

type TaskView struct {
	store.Task
	State      task.State    `json:"state"`
	Reason     string        `json:"reason"`
	Since      time.Time     `json:"since"`
	BriefStale bool          `json:"brief_stale,omitempty"`
	Requests   []RequestView `json:"requests"`
}

// TaskView is one task's view. For a list, TaskViews reads the line once.
func (s *Service) TaskView(ctx context.Context, t store.Task) (TaskView, error) {
	var q *startQueue
	if t.Stage == store.StageQueued {
		line, err := s.startQueue(ctx)
		if err != nil {
			return TaskView{}, err
		}
		q = &line
	}
	return s.taskView(ctx, t, q)
}

// TaskViews is the view of each task, from one look at the line.
func (s *Service) TaskViews(ctx context.Context, tasks []store.Task) ([]TaskView, error) {
	var q *startQueue
	if slices.ContainsFunc(tasks, func(t store.Task) bool { return t.Stage == store.StageQueued }) {
		line, err := s.startQueue(ctx)
		if err != nil {
			return nil, err
		}
		q = &line
	}
	views := make([]TaskView, 0, len(tasks))
	for _, t := range tasks {
		v, err := s.taskView(ctx, t, q)
		if err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return views, nil
}

// taskView needs q for a queued task.
func (s *Service) taskView(ctx context.Context, t store.Task, q *startQueue) (TaskView, error) {
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: t.ID})
	if err != nil {
		return TaskView{}, err
	}
	open, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: t.ID})
	if err != nil {
		return TaskView{}, err
	}
	current, err := s.briefOrEmpty(ctx, t.ID)
	if err != nil {
		return TaskView{}, err
	}
	waits, err := s.store.ListWaits(ctx, store.WaitFilter{TaskID: t.ID})
	if err != nil {
		return TaskView{}, err
	}
	in := task.Input{Kind: string(t.Kind), Stage: string(t.Stage), CreatedAt: t.CreatedAt, BriefNext: current.Next}
	if t.Stage == store.StageQueued {
		in.OverCap = q.overCap(t.ID)
		if gaveUp(t) {
			in.StartFailed = t.StartError
		}
	}
	for _, w := range waits {
		in.Waits = append(in.Waits, task.Wait{Reason: w.Reason, Since: w.CreatedAt})
	}
	for _, sess := range sessions {
		in.Sessions = append(in.Sessions, task.Session{Running: sess.TurnState == store.TurnRunning, LastEventAt: sess.LastEventAt})
	}
	views := make([]RequestView, 0, len(open))
	for _, r := range open {
		view := ViewRequest(r)
		views = append(views, view)
		in.OpenRequests = append(in.OpenRequests, task.Request{Title: view.Title, CreatedAt: r.CreatedAt})
	}
	verdict := task.Reduce(in)
	return TaskView{
		Task:       t,
		State:      verdict.State,
		Reason:     verdict.Reason,
		Since:      verdict.Since,
		BriefStale: current.Stale,
		Requests:   views,
	}, nil
}

type RequestView struct {
	store.Request
	Title   string   `json:"title"`
	Choices []string `json:"choices"`
}

func ViewRequest(r store.Request) RequestView {
	shape, err := request.Decode(r.Type, r.Payload)
	if err != nil {
		return RequestView{Request: r, Title: string(r.Type), Choices: []string{}}
	}
	return RequestView{Request: r, Title: shape.Title(), Choices: shape.Choices()}
}

func (s *Service) liveSession(ctx context.Context, id string) (*store.Session, error) {
	sess, err := s.store.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if sess.Ended() {
		return nil, validate.Errorf("session %s has ended", id)
	}
	return sess, nil
}

func (s *Service) briefOrEmpty(ctx context.Context, taskID string) (*store.Brief, error) {
	b, err := s.store.GetBrief(ctx, taskID)
	if errors.Is(err, store.ErrNotFound) {
		return &store.Brief{TaskID: taskID}, nil
	}
	return b, err
}

func fieldsOf(b *store.Brief) brief.Fields {
	return brief.Fields{Goal: b.Goal, Status: b.Status, Done: b.Done, Next: b.Next, Decided: b.Decided}
}
