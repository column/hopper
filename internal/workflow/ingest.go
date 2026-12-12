package workflow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const linearCallTimeout = 30 * time.Second

var errNoLinear = validate.Errorf("this daemon has no Linear key: set LINEAR_API_KEY in its environment")

// Seen is what one look at a tracked parent found in Linear.
type Seen struct {
	Parent store.Parent
	Linear linear.Parent
	Issues []linear.Issue
}

// IngestWake fires when a parent is tracked, so ingest reads it at once.
func (s *Service) IngestWake() <-chan struct{} {
	return s.ingestWake
}

// TrackParent tracks a parent issue, given as its ticket, or a project, given
// as its URL, slug ID or UUID, with the repo its tickets run in when it names
// one. Ingest reads it at once.
func (s *Service) TrackParent(ctx context.Context, ref, repo string) (*store.Parent, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, validate.Errorf("a ticket such as ENG-123 or a project URL is required")
	}
	repo, err := s.knownRepo(repo)
	if err != nil {
		return nil, err
	}
	if s.linear == nil {
		return nil, errNoLinear
	}
	ctx, cancel := context.WithTimeout(ctx, linearCallTimeout)
	defer cancel()
	var p store.Parent
	if ticket := strings.ToUpper(ref); ticketPattern.MatchString(ticket) {
		parent, err := s.linear.Issue(ctx, ticket)
		if err != nil {
			return nil, linearErr(err)
		}
		p = store.Parent{LinearID: parent.ID, Ticket: parent.Identifier, Title: parent.Name, Kind: store.ParentIssue}
	} else {
		project, err := s.linear.Project(ctx, ref)
		if err != nil {
			return nil, linearErr(err)
		}
		p = store.Parent{LinearID: project.ID, Title: project.Name, Kind: store.ParentProject}
	}
	p.Repo = repo
	tracked, err := s.store.TrackParent(ctx, p)
	if err != nil {
		return nil, err
	}
	if repo != "" && tracked.Repo != repo {
		return s.SetParentRepo(ctx, tracked.ID, repo)
	}
	s.wakeIngest()
	return tracked, nil
}

// SetParentRepo makes repo the one a tracked parent's tickets run in unless
// a ticket's repo:<name> label says otherwise; empty is the config's
// default_repo. Its queued tasks move with it at the next ingest.
func (s *Service) SetParentRepo(ctx context.Context, ref, repo string) (*store.Parent, error) {
	repo, err := s.knownRepo(repo)
	if err != nil {
		return nil, err
	}
	parents, err := s.store.ListParents(ctx, store.ParentFilter{})
	if err != nil {
		return nil, err
	}
	p, ok := findParent(parents, ref)
	if !ok {
		return nil, fmt.Errorf("tracked parent %q: %w", ref, store.ErrNotFound)
	}
	updated, err := s.store.UpdateParent(ctx, p.ID, store.EventParentUpdated, func(p *store.Parent) error {
		p.Repo = repo
		return nil
	})
	if err != nil {
		return nil, err
	}
	slog.Info("parent repo set", "parent", updated.ID, "repo", repo)
	s.wakeIngest()
	return updated, nil
}

// knownRepo is name, trimmed and lowercased, once the config has it.
func (s *Service) knownRepo(name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return "", nil
	}
	if _, ok := s.config().Repo(name); !ok {
		return "", validate.Errorf("repo %q is not in the daemon's config (repos: %v)", name, s.config().RepoNames())
	}
	return name, nil
}

func (s *Service) wakeIngest() {
	select {
	case s.ingestWake <- struct{}{}:
	default:
	}
}

// NewParent is a parent issue Ben files from the page, in a project: a
// tracked one, named by its ID or title, or any one by its URL or slug ID.
type NewParent struct {
	Title       string
	Description string
	Project     string
}

// CreateParent files a parent issue in the project and tracks it. It goes in
// Backlog: in Todo, ingest of the tracked project would make it a task
// before it has sub-issues.
func (s *Service) CreateParent(ctx context.Context, n NewParent) (*store.Parent, error) {
	n.Title = strings.TrimSpace(n.Title)
	if err := validate.Text("title", n.Title, maxTitleLength); err != nil {
		return nil, err
	}
	if err := validate.OptionalText("description", n.Description, maxSayLength); err != nil {
		return nil, err
	}
	if strings.TrimSpace(n.Project) == "" {
		return nil, validate.Errorf("project is required: a tracked project's title, or a project URL or slug ID")
	}
	if s.linear == nil {
		return nil, errNoLinear
	}
	projectID, err := s.projectID(ctx, n.Project)
	if err != nil {
		return nil, err
	}
	issue, err := s.createIssue(ctx, linear.NewIssue{Title: n.Title, Description: strings.TrimSpace(n.Description), Project: projectID, State: linear.Backlog})
	if err != nil {
		return nil, err
	}
	tracked, err := s.store.TrackParent(ctx, store.Parent{LinearID: issue.ID, Ticket: issue.Identifier, Title: issue.Title, Kind: store.ParentIssue})
	if err != nil {
		return nil, fmt.Errorf("%s was filed in Linear but is not tracked; track it with hopper parent track %s: %w", issue.Identifier, issue.Identifier, err)
	}
	slog.Info("filed a parent", "parent", tracked.ID, "ticket", issue.Identifier, "project", projectID)
	s.wakeIngest()
	return tracked, nil
}

// projectID is the Linear ID of a tracked project, named by its ID or title,
// else of the project a URL, slug ID or UUID names.
func (s *Service) projectID(ctx context.Context, ref string) (string, error) {
	parents, err := s.store.ListParents(ctx, store.ParentFilter{})
	if err != nil {
		return "", err
	}
	if p, ok := findParent(parents, ref); ok && p.Kind == store.ParentProject {
		return p.LinearID, nil
	}
	ctx, cancel := context.WithTimeout(ctx, linearCallTimeout)
	defer cancel()
	project, err := s.linear.Project(ctx, ref)
	if err != nil {
		return "", linearErr(err)
	}
	return project.ID, nil
}

// linearErr makes a missing issue or project a mistake in the request.
func linearErr(err error) error {
	if errors.Is(err, linear.ErrNotFound) {
		return validate.Errorf("%s", err)
	}
	return err
}

// UntrackParent stops ingest for a tracked parent, named by its ID, ticket or
// title. Its tasks stay as they are.
func (s *Service) UntrackParent(ctx context.Context, ref string) (*store.Parent, error) {
	ref = strings.TrimSpace(ref)
	parents, err := s.store.ListParents(ctx, store.ParentFilter{})
	if err != nil {
		return nil, err
	}
	p, ok := findParent(parents, ref)
	if !ok {
		return nil, fmt.Errorf("tracked parent %q: %w", ref, store.ErrNotFound)
	}
	s.ingestMu.Lock()
	defer s.ingestMu.Unlock()
	now := s.now()
	return s.store.UpdateParent(ctx, p.ID, store.EventParentUntracked, func(p *store.Parent) error {
		p.UntrackedAt = now
		return nil
	})
}

// findParent finds a parent by its ID, ticket or title.
func findParent(parents []store.Parent, ref string) (store.Parent, bool) {
	ref = strings.TrimSpace(ref)
	i := slices.IndexFunc(parents, func(p store.Parent) bool {
		return p.ID == ref || (p.Ticket != "" && strings.EqualFold(p.Ticket, ref)) || strings.EqualFold(p.Title, ref)
	})
	if ref == "" || i < 0 {
		return store.Parent{}, false
	}
	return parents[i], true
}

// ParentView is a tracked parent and how many of its tasks are open.
type ParentView struct {
	store.Parent
	OpenTasks int `json:"open_tasks"`
}

func (s *Service) ParentViews(ctx context.Context) ([]ParentView, error) {
	parents, err := s.store.ListParents(ctx, store.ParentFilter{})
	if err != nil {
		return nil, err
	}
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return nil, err
	}
	views := make([]ParentView, 0, len(parents))
	for _, p := range parents {
		n := 0
		for _, t := range tasks {
			if t.ParentID == p.ID {
				n++
			}
		}
		views = append(views, ParentView{Parent: p, OpenTasks: n})
	}
	return views, nil
}

// ApplyIssues makes queued tasks of a parent's new Todo tickets and keeps the
// queued tasks it made in step with their tickets: each takes its repo from
// the ticket's label and is held on its unresolved blockers, and on its
// ticket while that is not ready or has gone from the parent's open tickets.
// A blocker still blocks while hopper has an open task for it, and a new
// task whose blockers could not be read is held until they are. A blocker
// whose task's PR merged no longer blocks, whatever Linear says. A task's
// holds change in one transaction. Every task with a ticket here takes its
// title. A ticket that already has a task, under any parent, is not made
// again. A look at a parent untracked since is dropped.
func (s *Service) ApplyIssues(ctx context.Context, seen Seen) error {
	s.ingestMu.Lock()
	defer s.ingestMu.Unlock()
	parent, err := s.store.GetParent(ctx, seen.Parent.ID)
	if err != nil {
		return err
	}
	if !parent.Tracked() {
		slog.Info("dropped a look at a parent untracked since", "parent", parent.ID)
		return nil
	}
	var errs []error
	if name := seen.Linear.Name; name != "" && name != parent.Title {
		_, err := s.store.UpdateParent(ctx, parent.ID, store.EventParentUpdated, func(p *store.Parent) error {
			p.Title = name
			return nil
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("rename parent %s: %w", parent.ID, err))
		}
	}
	tasks, prs, err := s.store.ListTasksWithPRs(ctx, store.TaskFilter{IncludeClosed: true})
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	byTicket := map[string]store.Task{}
	for _, t := range tasks {
		if t.Ticket != "" {
			byTicket[t.Ticket] = t
		}
	}
	merged := map[string]bool{}
	for id, p := range prs {
		merged[id] = p.State == store.PRMerged
	}
	open := func(ticket string) linear.Work {
		t, ok := byTicket[ticket]
		switch {
		case !ok:
			return linear.WorkNone
		case merged[t.ID] && t.Stage != store.StageRollout || t.Stage == store.StageLanded:
			return linear.WorkMerged
		case t.Stage != store.StageClosed:
			return linear.WorkOpen
		}
		return linear.WorkNone
	}
	waits, err := s.store.ListWaits(ctx, store.WaitFilter{})
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	holds := map[string]map[store.WaitKind][]string{}
	for _, w := range waits {
		if w.Kind != store.WaitBlockedBy && w.Kind != store.WaitTicket {
			continue
		}
		if holds[w.TaskID] == nil {
			holds[w.TaskID] = map[store.WaitKind][]string{}
		}
		holds[w.TaskID][w.Kind] = append(holds[w.TaskID][w.Kind], w.Key)
	}
	wake := false
	hold := func(t store.Task, want map[store.WaitKind][]store.Wait) {
		changed, err := s.store.UpdateWaits(ctx, t.ID, want)
		if err != nil {
			errs = append(errs, fmt.Errorf("update the waits of %s: %w", t.ID, err))
		}
		wake = wake || changed
	}
	// A task can start while a pass holds it; it then drops the hold.
	for _, t := range tasks {
		if t.Stage != store.StageQueued && len(holds[t.ID]) > 0 {
			hold(t, map[store.WaitKind][]store.Wait{store.WaitBlockedBy: nil, store.WaitTicket: nil})
		}
	}
	listed := map[string]bool{}
	for _, issue := range seen.Issues {
		listed[issue.Identifier] = true
		if t, ok := byTicket[issue.Identifier]; ok {
			if err := s.syncTask(ctx, *parent, t, issue, slices.Contains(holds[t.ID][store.WaitTicket], ticketGone)); err != nil {
				errs = append(errs, fmt.Errorf("bring %s up to date: %w", issue.Identifier, err))
				continue
			}
			if t.Stage != store.StageQueued || t.ParentID == "" {
				continue
			}
			want := map[store.WaitKind][]store.Wait{store.WaitTicket: notReady(issue)}
			if issue.BlockersKnown {
				want[store.WaitBlockedBy] = blockedBy(issue.Unresolved(open))
			}
			hold(t, want)
			continue
		}
		if !issue.Candidate() || !ticketPattern.MatchString(issue.Identifier) {
			continue
		}
		waits := blockedBy(issue.Unresolved(open))
		if !issue.BlockersKnown {
			waits = []store.Wait{{Kind: store.WaitBlockedBy, Key: blockersUnknown, Reason: "Blockers not read from Linear yet"}}
		}
		t, err := s.ingestTicket(ctx, *parent, issue, waits)
		if err != nil {
			errs = append(errs, fmt.Errorf("make a task of %s: %w", issue.Identifier, err))
		}
		if t == nil {
			continue
		}
		byTicket[t.Ticket] = *t
		wake = true
	}
	for _, t := range tasks {
		if t.Stage != store.StageQueued || t.ParentID != parent.ID || t.Ticket == "" || listed[t.Ticket] {
			continue
		}
		hold(t, map[store.WaitKind][]store.Wait{store.WaitTicket: {{
			Kind:   store.WaitTicket,
			Key:    ticketGone,
			Reason: "Not in Todo (done, cancelled or moved from " + parentName(*parent) + ")",
		}}})
	}
	if wake {
		s.WakeStarts()
	}
	return errors.Join(errs...)
}

// ingestTicket makes a queued task of a ticket, and ends the later or
// start_after timer still waiting to move it to Todo. It makes none, and no
// error, when the ticket has a task already: one made, say, by hand since the
// pass listed the tasks.
func (s *Service) ingestTicket(ctx context.Context, parent store.Parent, issue linear.Issue, waits []store.Wait) (*store.Task, error) {
	t, err := s.store.CreateTask(ctx, store.Task{
		Kind:     store.TaskKindTask,
		Stage:    store.StageQueued,
		Ticket:   issue.Identifier,
		Title:    issue.Title,
		Repo:     ticketRepo(parent, issue),
		ParentID: parent.ID,
	}, waits...)
	if taken := new(store.TicketTakenError); errors.As(err, &taken) {
		slog.Info("a ticket got a task while ingest was making one", "ticket", taken.Ticket, "task", taken.TaskID)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	slog.Info("ingested a ticket", "task", t.ID, "ticket", t.Ticket, "parent", parent.ID, "repo", t.Repo)
	if err := s.TicketTaken(ctx, t.Ticket, t.ID); err != nil {
		return t, err
	}
	return t, nil
}

// ticketRepo is the repo a ticket's task runs in: its repo:<name> label's,
// else its parent's; empty is the config's default_repo.
func ticketRepo(parent store.Parent, issue linear.Issue) string {
	return cmp.Or(linear.RepoFromLabels(issue.Labels), parent.Repo)
}

// blockersUnknown keys the hold on a new task whose blockers could not all be
// read; the first pass that reads them replaces it.
const blockersUnknown = "unknown"

// ticketGone keys the hold on a queued task whose ticket is no longer among
// its parent's open tickets.
const ticketGone = "gone"

func parentName(p store.Parent) string {
	if p.Ticket != "" {
		return p.Ticket
	}
	return p.Title
}

func notReady(issue linear.Issue) []store.Wait {
	key, reason := issue.NotReady()
	if key == "" {
		return nil
	}
	return []store.Wait{{Kind: store.WaitTicket, Key: key, Reason: reason}}
}

// syncTask brings an existing task's title from Linear. A queued task that
// ingest made also takes its repo from the ticket's label, else its parent's,
// else the default repo, and moves here when its ticket left its parent.
func (s *Service) syncTask(ctx context.Context, parent store.Parent, t store.Task, issue linear.Issue, gone bool) error {
	if t.Stage == store.StageClosed {
		return nil
	}
	parentID := parent.ID
	ingested := t.Stage == store.StageQueued && t.ParentID != ""
	repo := ticketRepo(parent, issue)
	retitle := issue.Title != "" && issue.Title != t.Title
	refile := ingested && gone && t.ParentID != parentID
	// A ticket under two tracked parents takes its repo from its own.
	relabel := ingested && (t.ParentID == parentID || refile) && repo != t.Repo
	if !retitle && !relabel && !refile {
		return nil
	}
	_, err := s.store.UpdateTask(ctx, t.ID, func(task *store.Task) error {
		if retitle {
			task.Title = issue.Title
		}
		if task.Stage != store.StageQueued {
			return nil
		}
		if relabel {
			task.Repo = repo
		}
		if refile {
			task.ParentID = parentID
		}
		return nil
	})
	return err
}

func blockedBy(blockers []linear.Blocker) []store.Wait {
	waits := make([]store.Wait, 0, len(blockers))
	for _, b := range blockers {
		waits = append(waits, store.Wait{Kind: store.WaitBlockedBy, Key: b.Identifier, Reason: "Blocked by " + b.Identifier})
	}
	return waits
}

// ticketStarted moves a started task's ticket to In Progress. The task has
// started either way, so a failure is only logged.
func (s *Service) ticketStarted(ctx context.Context, t store.Task) {
	if t.Ticket == "" || s.linear == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, linearCallTimeout)
	defer cancel()
	moved, err := s.linear.MoveTo(ctx, t.Ticket, linear.InProgress)
	if err != nil {
		slog.Warn("move a started task's ticket to In Progress", "task", t.ID, "ticket", t.Ticket, "err", err)
		return
	}
	if moved {
		slog.Info("moved a started task's ticket to In Progress", "task", t.ID, "ticket", t.Ticket)
	}
}

// TicketRef names a ticket, or a session whose task's ticket is wanted.
type TicketRef struct {
	Ticket    string
	SessionID string
}

// Ticket reads a ticket from Linear for an agent, which has no Linear tool of
// its own.
func (s *Service) Ticket(ctx context.Context, ref TicketRef) (linear.Ticket, error) {
	ticket := strings.ToUpper(strings.TrimSpace(ref.Ticket))
	if ticket == "" {
		if ref.SessionID == "" {
			return linear.Ticket{}, validate.Errorf("a ticket, or a session whose task has one, is required")
		}
		sess, err := s.store.GetSession(ctx, ref.SessionID)
		if err != nil {
			return linear.Ticket{}, err
		}
		t, err := s.store.GetTask(ctx, sess.TaskID)
		if err != nil {
			return linear.Ticket{}, err
		}
		if t.Ticket == "" {
			return linear.Ticket{}, validate.Errorf("task %s has no ticket", t.ID)
		}
		ticket = t.Ticket
	}
	if !ticketPattern.MatchString(ticket) {
		return linear.Ticket{}, validate.Errorf("ticket %q is not a ticket ID like ENG-123", ref.Ticket)
	}
	if s.linear == nil {
		return linear.Ticket{}, errNoLinear
	}
	ctx, cancel := context.WithTimeout(ctx, linearCallTimeout)
	defer cancel()
	got, err := s.linear.Ticket(ctx, ticket)
	if err != nil {
		return linear.Ticket{}, linearErr(err)
	}
	return got, nil
}

// TicketStateMove is an agent asking to move a ticket, its task's when
// Ticket is empty, to State.
type TicketStateMove struct {
	SessionID string
	Ticket    string
	State     string
}

// SetTicketState moves a ticket for an agent to one of the states the config
// lets agents set, and records the move on the agent's task.
func (s *Service) SetTicketState(ctx context.Context, m TicketStateMove) (*store.TicketMove, error) {
	allowed := s.config().Linear.AgentStates
	if !slices.ContainsFunc(allowed, func(a string) bool { return strings.EqualFold(a, strings.TrimSpace(m.State)) }) {
		return nil, validate.Errorf("an agent can move a ticket only to %s, not %q (config linear.agent_states)",
			strings.Join(allowed, " or "), m.State)
	}
	sess, err := s.liveSession(ctx, m.SessionID)
	if err != nil {
		return nil, err
	}
	ticket := strings.ToUpper(strings.TrimSpace(m.Ticket))
	if ticket == "" {
		t, err := s.store.GetTask(ctx, sess.TaskID)
		if err != nil {
			return nil, err
		}
		if t.Ticket == "" {
			return nil, validate.Errorf("task %s has no ticket; name one: hopper ticket state ENG-123 %q", t.ID, m.State)
		}
		ticket = t.Ticket
	}
	if !ticketPattern.MatchString(ticket) {
		return nil, validate.Errorf("ticket %q is not a ticket ID like ENG-123", m.Ticket)
	}
	if s.linear == nil {
		return nil, errNoLinear
	}
	lctx, cancel := context.WithTimeout(ctx, linearCallTimeout)
	defer cancel()
	from, to, err := s.linear.SetState(lctx, ticket, strings.TrimSpace(m.State))
	if err != nil {
		return nil, linearErr(err)
	}
	move := store.TicketMove{Ticket: ticket, From: from, To: to, SessionID: sess.ID}
	if from == to {
		return &move, nil
	}
	if err := s.store.RecordTicketMove(ctx, sess.TaskID, move); err != nil {
		return nil, fmt.Errorf("record moving %s to %s, which is done: %w", ticket, to, err)
	}
	slog.Info("an agent moved a ticket", "task", sess.TaskID, "ticket", ticket, "from", from, "to", to)
	return &move, nil
}
