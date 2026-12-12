package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/gh"
	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/linear"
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
	// StartReviewer starts a task's reviewer session in its worktree. Without
	// it, an agent review waits for a reviewer that never starts.
	StartReviewer StartFunc
	// AdoptSession takes over a session a daemon stopped mid-start launched
	// but never recorded, and reports whether there was one running.
	AdoptSession func(ctx context.Context, sessionID string) (bool, error)
	// StopSession kills a session and records that it ended, as a spare chat
	// that is replaced is.
	StopSession func(ctx context.Context, sessionID, reason string) error
	// ReplaceSession restarts a role's session for a switch or a restart.
	ReplaceSession ReplaceFunc
	// Linear is nil on a daemon without a Linear key: nothing is ingested and
	// tickets are not moved.
	Linear *linear.Client
	// HTTPPort is the port the daemon serves its HTTP API on, if any. An
	// agent's link to it is refused, so the page never sends Ben to it.
	HTTPPort int
	// DocsDir holds the docs the daemon keeps, one directory per task. Empty
	// means none are kept: review cards go out without a diff.
	DocsDir string
	// RunsDir keeps each run step's full output and a terraform plan's plan
	// file, one directory per run. Empty means none are kept.
	RunsDir string
	// GH runs gh for the answers to PR cards: requesting reviewers and
	// merging. Nil refuses them.
	GH gh.Runner
	// GHRead answers hopper's own reads of GitHub, such as finding a
	// branch's PR before a close; nil is GH.
	GHRead gh.Runner
	// StopSessions stops a task's sessions when Ben closes it. Nil refuses
	// the close.
	StopSessions StopFunc
	// Config is the daemon's config; the zero value means config.Default.
	Config config.Config
	// ConfigPath is the file Config was read from, which the settings page
	// edits; empty means there is none to edit.
	ConfigPath string
	// ListModels lists a harness's models for the settings page. Without
	// it, a model is set as text.
	ListModels func(ctx context.Context, harness string, command []string) ([]string, error)
	// CritPort is the port of the task's open Crit review on this machine,
	// or 0; the laptop may reach it as it reaches a linked port.
	CritPort func(taskID string) int
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

type Service struct {
	store         *store.Store
	send          SendFunc
	startSession  StartFunc
	startReviewer StartFunc
	adoptSession  func(ctx context.Context, sessionID string) (bool, error)
	restart       ReplaceFunc
	linear        *linear.Client
	httpPort      int
	critPort      func(taskID string) int
	lookupIP      func(ctx context.Context, host string) ([]net.IPAddr, error)
	localAddrs    func() ([]net.Addr, error)
	// dialBox reports whether a server answers on port on this machine.
	dialBox      func(ctx context.Context, port int) error
	gh           gh.Runner
	ghRead       gh.Runner
	stopSessions StopFunc
	// cfg is the config the daemon runs with; config() reads it. A saved
	// live setting replaces it under cfgMu.
	cfgMu sync.RWMutex
	cfg   config.Config
	// planMu runs one plan filing at a time, so two cannot both find a
	// ticket missing and file it twice.
	planMu sync.Mutex
	// ticketTimerMu is held from a to_todo timer's read through its Linear
	// move to marking it fired, and by whatever cancels or moves such a
	// timer, so Drop or a revision never succeeds while a move it undoes is
	// in flight. It is never held inside a transaction's callback.
	ticketTimerMu sync.Mutex
	// configPath is the daemon's config file, which the settings page
	// edits; empty refuses the edits.
	configPath string
	// configWrite keeps two edits of the file from interleaving.
	configWrite sync.Mutex
	// listModels lists a harness's models; models caches its answers.
	listModels  func(ctx context.Context, harness string, command []string) ([]string, error)
	modelsMu    sync.Mutex
	models      map[string]modelList
	now         func() time.Time
	docsDir     string
	runsDir     string
	stopSession func(ctx context.Context, sessionID, reason string) error
	// worktreeChanged reports whether a checkout changed at or after a time.
	worktreeChanged func(ctx context.Context, dir string, since time.Time) (bool, error)
	// ticketComments, gitFetch and isAncestor are the deploy watcher's reads:
	// a ticket's comments, and the ancestry of the commits they name.
	ticketComments func(ctx context.Context, ticket string, since time.Time) ([]linear.IssueComment, error)
	gitFetch       func(ctx context.Context, dir string) error
	isAncestor     func(ctx context.Context, dir, a, b string) (bool, error)
	// deployBotUser is the Linear user whose comments are prod-live deploys.
	deployBotUser string

	deliveryWake chan struct{}
	startWake    chan struct{}
	// startEvery is how often RunStarts looks at the queue unwoken.
	startEvery time.Duration
	outboxWake chan struct{}
	timerWake  chan struct{}
	ingestWake chan struct{}
	spareWake  chan struct{}
	planWake   chan struct{}

	// ingestMu keeps an untrack from landing while a look at the parent is
	// being applied.
	ingestMu sync.Mutex
	// withdrawMu keeps a send from being withdrawn once the outbox has
	// started to deliver it.
	withdrawMu sync.Mutex

	mu        sync.Mutex
	answering map[string]bool
	// autoFailed is when hopper last failed to answer a card for Ben in an
	// auto plan, by request ID.
	autoFailed map[string]time.Time
	// autoAnswers is when hopper answered each task's cards for Ben, and
	// autoLoopLogged the tasks it stopped for, having answered too often.
	autoAnswers    map[string][]time.Time
	autoLoopLogged map[string]bool
	// boxProbes are the box ports that answered for each task when its
	// review card was last prepared, outside any transaction.
	boxProbes map[string]boxProbe
	// sending holds the outbox messages whose send has not been recorded.
	sending map[string]sending
	// delivering counts each session's sends under way, so a turn one of
	// them starts is told from one Ben started by typing to the agent.
	delivering map[string]int
	waiters    map[string]chan string
	// handed holds when each result was handed to a waiter, which must
	// acknowledge it before the task stops waiting on the run.
	handed map[string]time.Time
	// lastStart holds when each queued task last failed to start, to space
	// out the retries.
	lastStart map[string]time.Time
	// reviewerStarts counts each task's failed reviewer starts in a row.
	reviewerStarts map[string]int
	// planNudges is, per task, the problem the coder was last told stops
	// its terraform change going to review.
	planNudges map[string]string
	spareRetry map[string]spareRetry
	// started is when this daemon started; RecoverChats looks only at chats
	// made before it.
	started time.Time
	// github is each stage-pr task's failing look at GitHub.
	github map[string]githubProblem
	// idlePolls counts, per task, the PR polls in a row that found no PR
	// while the coder was idle.
	idlePolls map[string]int
	// team is the review team's members as last read, and when.
	team   []string
	teamAt time.Time
	// replacing counts each task's sessions being replaced, whose reviewer
	// is not missing while it is swapped for a new one.
	replacing map[string]int
	// closing counts each task's closes by hand under way, which start no
	// reviewer for it.
	closing map[string]int
	// filing holds the plans whose tickets are being filed now.
	filing map[string]bool
	// planRead is when each implementing plan's tickets were last read from
	// Linear.
	planRead map[string]time.Time
}

func New(d Deps) *Service {
	s := &Service{
		store:           d.Store,
		send:            d.Send,
		startSession:    d.StartSession,
		startReviewer:   d.StartReviewer,
		reviewerStarts:  map[string]int{},
		planNudges:      map[string]string{},
		replacing:       map[string]int{},
		closing:         map[string]int{},
		adoptSession:    d.AdoptSession,
		stopSession:     d.StopSession,
		restart:         d.ReplaceSession,
		linear:          d.Linear,
		httpPort:        d.HTTPPort,
		critPort:        d.CritPort,
		lookupIP:        net.DefaultResolver.LookupIPAddr,
		localAddrs:      net.InterfaceAddrs,
		dialBox:         dialLocalPort,
		worktreeChanged: git.ChangedSince,
		ticketComments:  linearTicketComments(d.Linear),
		gitFetch:        git.Fetch,
		isAncestor:      git.IsAncestor,
		deployBotUser:   deployBotUser,
		gh:              d.GH,
		ghRead:          d.GHRead,
		stopSessions:    d.StopSessions,
		idlePolls:       map[string]int{},
		github:          map[string]githubProblem{},
		cfg:             d.Config,
		configPath:      d.ConfigPath,
		listModels:      d.ListModels,
		models:          map[string]modelList{},
		docsDir:         d.DocsDir,
		runsDir:         d.RunsDir,
		now:             d.Now,
		deliveryWake:    make(chan struct{}, 1),
		startWake:       make(chan struct{}, 1),
		startEvery:      startPoll,
		outboxWake:      make(chan struct{}, 1),
		timerWake:       make(chan struct{}, 1),
		ingestWake:      make(chan struct{}, 1),
		answering:       map[string]bool{},
		sending:         map[string]sending{},
		delivering:      map[string]int{},
		waiters:         map[string]chan string{},
		handed:          map[string]time.Time{},
		lastStart:       map[string]time.Time{},
		spareWake:       make(chan struct{}, 1),
		spareRetry:      map[string]spareRetry{},
		planWake:        make(chan struct{}, 1),
		filing:          map[string]bool{},
		planRead:        map[string]time.Time{},
	}
	if s.send != nil {
		s.send = s.counted(s.send)
	}
	if s.cfg.Concurrency == 0 {
		s.cfg = config.Default()
	}
	if s.now == nil {
		s.now = time.Now
	}
	// The store keeps times to the microsecond, so a chat made in the
	// microsecond the daemon started is not taken for an older one.
	s.started = s.now().Truncate(time.Microsecond)
	return s
}

func (s *Service) Ask(
	ctx context.Context,
	sessionID string,
	q request.Question,
) (*store.Request, error) {
	if q.Action != "" || q.Key != "" {
		return nil, validate.Errorf("action and key are set only on questions the daemon raises")
	}
	return s.raise(ctx, sessionID, store.RequestQuestion, &q)
}

func (s *Service) Review(
	ctx context.Context,
	sessionID string,
	r request.Review,
) (*store.Request, error) {
	if field := r.FromDaemonOnly(); field != "" {
		return nil, validate.Errorf("%s is set only on reviews the daemon raises", field)
	}
	if len(r.Items) > 0 {
		sess, err := s.liveSession(ctx, sessionID)
		if err != nil {
			return nil, err
		}
		for i, it := range r.Items {
			doc, err := s.store.GetDoc(ctx, it.DocID)
			if errors.Is(err, store.ErrNotFound) || (err == nil && (doc.TaskID != sess.TaskID || doc.Kind == store.DocDiff)) {
				return nil, validate.Errorf("%s is not a doc you showed with hopper show", it.DocID)
			}
			if err != nil {
				return nil, err
			}
			if it.Title == "" {
				r.Items[i].Title = doc.Title
			}
		}
	}
	return s.raise(ctx, sessionID, store.RequestReview, &r)
}

// RaiseRun records a run request and the command composed from each step.
// The laptop composes and resolves the steps again before Ben sees them.
func (s *Service) RaiseRun(
	ctx context.Context,
	sessionID string,
	r run.Request,
) (*store.Request, error) {
	if err := s.pinPlans(ctx, sessionID, &r); err != nil {
		return nil, err
	}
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
	raised, err := s.raise(ctx, sessionID, store.RequestRun, &request.Run{Request: r}, runs...)
	if err != nil {
		return nil, err
	}
	if err := s.store.InTx(ctx, func(tx store.Tx) error { return holdAll(ctx, tx, raised.TaskID, "the coder raised a run") }); err != nil {
		return nil, err
	}
	return raised, nil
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
// action, and a checkpoint's review, go to the daemon's handler instead of a
// session.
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
	switch shape.(type) {
	case *request.Problem:
		answered, err := s.recordAnswer(ctx, id, a, nil)
		if err != nil {
			return nil, 0, err
		}
		return answered, 0, nil
	case *request.Done:
		answered, err := s.answerDone(ctx, *req, a)
		if err != nil {
			return nil, 0, err
		}
		return answered, 0, nil
	case *request.Reviewers, *request.Merge, *request.Close:
		answered, err := s.answerPRCard(ctx, *req, shape, a)
		if err != nil {
			return nil, 0, err
		}
		return answered, 0, nil
	}
	if rv, ok := shape.(*request.Review); ok && rv.Checkpoint != "" {
		answered, err := s.answerCheckpoint(ctx, id, *rv, a)
		if err != nil {
			return nil, 0, err
		}
		s.WakeStarts()
		return answered, 0, nil
	}
	if rv, ok := shape.(*request.Review); ok && rv.Stage.ForPlan() {
		if o, picked := rv.Chosen(a); picked && o.Action == request.DoApprove {
			answered, err := s.answerPlanApproval(ctx, id, *rv, a)
			if err != nil {
				return nil, 0, err
			}
			return answered, 0, nil
		}
	}
	if rv, ok := shape.(*request.Review); ok && rv.SendsComments(a) {
		return s.answerWithComments(ctx, req, a)
	}
	var attempts int
	q, ok := shape.(*request.Question)
	if ok && (q.Action == request.ActionPRComments || q.Action == request.ActionCIFailed) {
		answered, err := s.answerNoteCard(ctx, *req, q.Action, a)
		if err != nil {
			return nil, 0, err
		}
		return answered, 0, nil
	}
	if ok && q.Action == request.ActionProdLive {
		answered, err := s.answerProdLive(ctx, *req, a)
		if err != nil {
			return nil, 0, err
		}
		return answered, 0, nil
	}
	if ok && q.Action == request.ActionCheckFailed {
		answered, err := s.answerCheckFailed(ctx, *req, a)
		if err != nil {
			return nil, 0, err
		}
		return answered, 0, nil
	}
	if ok && isRetroAction(q.Action) {
		answered, err := s.answerRetro(ctx, *req, a)
		if err != nil {
			return nil, 0, err
		}
		return answered, 0, nil
	}
	handled := ok && q.Action != ""
	if e, ok := shape.(*request.Error); ok {
		handled = true
		if err := s.answerError(ctx, *req, *e, a.Option); err != nil {
			return nil, 0, fmt.Errorf("act on the answer to %s (it is still open): %w", id, err)
		}
	} else if handled {
		if err := s.act(ctx, *req, q.Action, a); err != nil {
			return nil, 0, fmt.Errorf("act on the answer to %s (it is still open): %w", id, err)
		}
	} else {
		target, err := s.answerTarget(ctx, *req)
		if err != nil {
			return nil, 0, err
		}
		body := answerMessage(req.ID, shape, a)
		owner, err := s.store.GetTask(ctx, req.TaskID)
		if err != nil {
			return nil, 0, err
		}
		if owner.Kind == store.TaskKindPlan {
			body += "\n\n" + planBriefLine
		}
		attempts, err = s.send(ctx, target, body)
		if err != nil {
			return nil, 0, fmt.Errorf("deliver the answer to %s (%s is still open): %w", target, id, err)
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
	if a.By == AnswerByAuto {
		return autoAnswered(id, shape, a)
	}
	switch shape := shape.(type) {
	case *request.Review:
		if shape.Approved(a) {
			return reviewApproved(id, shape.Next)
		}
		if o, ok := shape.Chosen(a); ok && len(shape.Options) > 0 {
			return benChose(o, shape.Stage)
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
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if sess.Role != store.SessionRoleMain {
		return nil, validate.Errorf("only the main session writes the brief; %s is a %s session", sess.ID, sess.Role)
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return nil, err
	}
	if err := f.Validate(briefKind(t.Kind)); err != nil {
		return nil, err
	}
	decisions, err := brief.ParseDecisions(f.Decisions)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(f.Title)
	if title != "" {
		if err := validate.Text("title", title, maxTitleLength); err != nil {
			return nil, err
		}
	}
	now := s.now()
	var written *store.Brief
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		if title != "" {
			if err := retitleChat(ctx, tx, sess.TaskID, title); err != nil {
				return err
			}
		}
		var err error
		written, err = tx.UpdateBrief(ctx, sess.TaskID, store.EventBriefUpdated, func(b *store.Brief) error {
			b.Goal, b.Status = f.Goal, f.Status
			b.Todo, b.Done = f.Todo, f.Done
			b.Next, b.Where = f.Next, f.Where
			if f.Live != nil {
				b.Live = *f.Live
			}
			if len(decisions) > 0 {
				b.Decisions = decisions
			}
			b.SessionID, b.Turn = sess.ID, sess.Turn
			b.Stale = false
			b.UpdatedAt = now
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return written, nil
}

// retitleChat names the chat as its agent's brief says. A task takes its
// title from its ticket, so a title for one is refused.
func retitleChat(ctx context.Context, tx store.Tx, taskID, title string) error {
	t, err := tx.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if t.Kind != store.TaskKindChat {
		return validate.Errorf("task %s takes its title from its ticket; --title is for a chat", t.ID)
	}
	if t.Title == title {
		return nil
	}
	_, err = tx.UpdateTask(ctx, taskID, func(t *store.Task) error {
		t.Title = title
		return nil
	})
	return err
}

type TaskView struct {
	store.Task
	State      task.State    `json:"state"`
	Reason     string        `json:"reason"`
	Since      time.Time     `json:"since"`
	BriefStale bool          `json:"brief_stale,omitempty"`
	Requests   []RequestView `json:"requests"`
	Loop       *store.Loop   `json:"loop,omitempty"`
	// Waits are the kinds of wait the task holds, such as a look ticket's
	// dev-server.
	Waits []store.WaitKind `json:"waits,omitempty"`
	// PROpen is set while the task's PR is open on GitHub.
	PROpen bool    `json:"pr_open,omitempty"`
	PR     *PRView `json:"pr,omitempty"`
	// OpeningSince is when the task moved to the pr stage, while its PR is
	// not open yet: the page warns once opening it takes a while.
	OpeningSince time.Time `json:"opening_since,omitzero"`
	// Settings are a task's toggles; a chat has none.
	Settings *task.Settings `json:"settings,omitempty"`
	// Step is where a ticket is on its path; a plan or chat has none.
	Step task.Step `json:"step,omitempty"`
	// Deploys are where each of its ship attempts ended, oldest first.
	Deploys []store.Deploy `json:"deploys"`
	// Checks are what proves it works once live, oldest first.
	Checks []store.Check `json:"checks"`
}

// PRView is the task's PR as the watcher last read it, the PR waits the task
// holds, and when the read counts as stale: three polls, and at least
// prStaleMin, without a new one.
type PRView struct {
	store.PR
	Waits      []store.WaitKind `json:"waits"`
	StaleAfter time.Time        `json:"stale_after"`
	// ProdLive is the partial picture of a merged PR's prod-live deploy,
	// while shipping waits for it.
	ProdLive string `json:"prod_live,omitempty"`
}

const (
	prStalePolls = 3
	prStaleMin   = 3 * time.Minute
)

func (s *Service) prView(ctx context.Context, taskID string, waits []store.Wait) (*PRView, error) {
	p, err := s.store.GetPR(ctx, taskID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := &PRView{PR: *p, Waits: []store.WaitKind{}, StaleAfter: p.CheckedAt.Add(max(prStalePolls*s.config().GitHub.Poll, prStaleMin))}
	for _, w := range waits {
		switch w.Kind {
		case store.WaitCI, store.WaitReviewers, store.WaitMerge:
			v.Waits = append(v.Waits, w.Kind)
		case store.WaitProdLive:
			v.ProdLive = w.Reason
		}
	}
	return v, nil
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
	loop, err := s.store.GetLoop(ctx, t.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return TaskView{}, err
	}
	in := task.Input{Kind: string(t.Kind), Stage: string(t.Stage), CreatedAt: t.CreatedAt, BriefTodo: current.Todo, BriefDone: len(current.Done), Paused: t.PauseReason, PausedAt: t.PausedAt}
	if loop != nil && loop.Phase == store.LoopPhaseAgent {
		in.AgentReview = agentReviewReason(loop)
	}
	if t.Stage == store.StageQueued {
		in.OverCap = q.overCap(t.ID)
	}
	if (t.Stage == store.StageQueued || t.Stage == store.StageChecking || t.Kind == store.TaskKindPlan) && gaveUp(t) {
		in.StartFailed = t.StartError
	}
	timers, err := s.pendingWaits(ctx, t.ID)
	if err != nil {
		return TaskView{}, err
	}
	var kinds []store.WaitKind
	for _, w := range waits {
		if !slices.Contains(kinds, w.Kind) {
			kinds = append(kinds, w.Kind)
		}
	}
	if p, ok := s.githubProblem(t.ID); ok && t.Stage == store.StagePR {
		// What the last good look left waiting is out of date.
		waits = []store.Wait{{Reason: "Waiting on GitHub: " + p.message, CreatedAt: p.since}}
		timers = nil
	}
	for _, w := range waits {
		reason := w.Reason
		if w.Kind == store.WaitBen {
			in.Asks = append(in.Asks, task.Request{Title: reason + " (top left)", CreatedAt: w.CreatedAt})
			continue
		}
		in.Waits = append(in.Waits, task.Wait{Reason: reason, Since: w.CreatedAt})
	}
	if w, ok := timers[t.ID]; ok {
		in.Waits = append(in.Waits, task.Wait{Reason: waitReason(w, s.now()), Since: w.CreatedAt})
	}
	working := false
	for _, sess := range sessions {
		running := sess.TurnState == store.TurnRunning
		working = working || running
		in.Sessions = append(in.Sessions, task.Session{Running: running, LastEventAt: sess.LastEventAt})
	}
	views := make([]RequestView, 0, len(open))
	for _, r := range open {
		if working && heldWhileWorking(r) {
			continue
		}
		view := ViewRequest(r)
		views = append(views, view)
		in.OpenRequests = append(in.OpenRequests, task.Request{Title: view.Title, CreatedAt: r.CreatedAt})
	}
	p, err := s.prView(ctx, t.ID, waits)
	if err != nil {
		return TaskView{}, err
	}
	var opening time.Time
	if t.Stage == store.StagePR && (p == nil || p.Number == 0) {
		if opening, err = s.store.StageSince(ctx, t.ID, store.StagePR); err != nil {
			return TaskView{}, err
		}
	}
	var settings *task.Settings
	if t.Kind == store.TaskKindTask {
		folded, err := s.Settings(ctx, t.ID)
		if err != nil {
			return TaskView{}, err
		}
		settings = &folded
	}
	deploys, err := s.store.ListDeploys(ctx, t.ID)
	if err != nil {
		return TaskView{}, err
	}
	cs, err := s.store.ListChecks(ctx, store.CheckFilter{TaskID: t.ID})
	if err != nil {
		return TaskView{}, err
	}
	verdict := task.Reduce(in)
	return TaskView{
		Step:         stepOf(t, deploys, cs),
		Deploys:      deploys,
		Checks:       cs,
		OpeningSince: opening,
		Settings:     settings,
		PROpen:       t.PRURL != "" && p != nil && p.State == store.PROpen,
		PR:           p,
		Task:         t,
		State:        verdict.State,
		Reason:       verdict.Reason,
		Since:        verdict.Since,
		BriefStale:   current.Stale,
		Requests:     views,
		Loop:         loop,
		Waits:        kinds,
	}, nil
}

// heldWhileWorking reports whether a card waits out an agent's turn before
// Ben sees it. While any of the task's agents is mid-turn, Ben sees only
// what it can be blocked on as it works, a run (hopper run --wait): a card
// raised during the turn shows once the turn ends, and one already open
// steps aside, so the agent's work and the daemon's cards never ask him at
// once.
func heldWhileWorking(r store.Request) bool {
	return r.Type != store.RequestRun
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
	return brief.Fields{Goal: b.Goal, Status: b.Status, Next: b.Next, Where: b.Where, Todo: b.Todo, Done: b.Done}
}

// briefKind is the kind of brief a task of kind keeps: a task is a ticket's.
func briefKind(kind store.TaskKind) brief.Kind {
	switch kind {
	case store.TaskKindPlan:
		return brief.KindPlan
	case store.TaskKindChat:
		return brief.KindChat
	}
	return brief.KindTicket
}
