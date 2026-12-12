package workflow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
	"github.com/column/hopper/internal/worktree"
)

const (
	chatTitle      = "New chat"
	maxTitleLength = 200
	// maxSaidTitle bounds the title a chat takes from Ben's first message.
	maxSaidTitle = 80
	maxSayLength = 20000
	sparePoll    = 30 * time.Second
	// chatCleanup bounds clearing a chat away, which goes on after the
	// request that failed to start it has given up.
	chatCleanup = 2 * time.Minute
	// spareBackoff times the failures in a row is the wait before the next
	// spare is tried, up to maxSpareBackoff.
	spareBackoff    = 30 * time.Second
	maxSpareBackoff = 10 * time.Minute

	MessageSay      store.MessageKind = "say"
	MessagePromoted store.MessageKind = "promoted"
)

var errNotChat = errors.New("the task is no longer a chat")

// NewChat starts a chat in a detached worktree of repo, or of the default
// repo. A ready spare of that repo is claimed at once and another is made;
// otherwise the chat's worktree and session are made before it returns.
func (s *Service) NewChat(ctx context.Context, repoName string) (*store.Task, error) {
	repo, err := s.pickedRepo(repoName)
	if err != nil {
		return nil, err
	}
	if slices.Contains(s.config().Spare.Repos, repo.Name) {
		claimed, err := s.store.ClaimSpare(ctx, repo.Name)
		if err == nil {
			s.WakeSpare()
			slog.Info("claimed the spare chat", "task", claimed.ID, "repo", repo.Name)
			return claimed, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		s.WakeSpare()
	}
	t, _, err := s.store.CreateChat(ctx, store.Task{Title: chatTitle, Repo: repo.Name}, false)
	if err != nil {
		return nil, err
	}
	if err := s.prepareChat(ctx, t); err != nil {
		startErr := fmt.Errorf("start the chat: %w", err)
		cleanCtx, cancel := cleanupContext(ctx)
		defer cancel()
		return nil, errors.Join(startErr, s.dropChat(cleanCtx, t.ID, false, "the chat did not start"))
	}
	slog.Info("chat started", "task", t.ID, "repo", repo.Name)
	return s.store.GetTask(ctx, t.ID)
}

// pickedRepo is the repo Ben named for a new chat or task. He always names
// one: default_repo is only for tickets ingest finds without a repo label.
func (s *Service) pickedRepo(name string) (config.Repo, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return config.Repo{}, validate.Errorf("pick a repo: one of %v", s.config().RepoNames())
	}
	repo, ok := s.config().Repo(name)
	if !ok {
		return config.Repo{}, validate.Errorf("repo %q is not in the daemon's config (repos: %v)", name, s.config().RepoNames())
	}
	return repo, nil
}

// chatRepo is the named repo, or the default repo, or the first spare's.
func (s *Service) chatRepo(name string) (config.Repo, error) {
	name = cmp.Or(strings.TrimSpace(name), s.config().DefaultRepo, firstOr(s.config().Spare.Repos))
	if name == "" {
		return config.Repo{}, validate.Errorf("repo is required: the daemon's config has no default_repo (repos: %v)", s.config().RepoNames())
	}
	repo, ok := s.config().Repo(name)
	if !ok {
		return config.Repo{}, validate.Errorf("repo %q is not in the daemon's config (repos: %v)", name, s.config().RepoNames())
	}
	return repo, nil
}

func (s *Service) chatWorktree(repo config.Repo, taskID string) worktree.Worktree {
	return worktree.Worktree{Repo: repo.Path, Dir: filepath.Join(s.config().WorktreesDir, repo.Name, taskID)}
}

// prepareChat makes the chat's detached worktree at origin/HEAD, readies it
// and starts its session on the spare's harness.
func (s *Service) prepareChat(ctx context.Context, t *store.Task) error {
	if s.startSession == nil {
		return errors.New("this daemon cannot start sessions")
	}
	repo, err := s.chatRepo(t.Repo)
	if err != nil {
		return err
	}
	w := s.chatWorktree(repo, t.ID)
	if err := worktree.CreateDetached(ctx, w); err != nil {
		return err
	}
	if err := worktree.Prepare(ctx, w, repo.Vendor); err != nil {
		return err
	}
	if _, err := s.store.UpdateTask(ctx, t.ID, func(t *store.Task) error {
		t.Worktree = w.Dir
		return nil
	}); err != nil {
		return err
	}
	agent := store.Agent{TaskID: t.ID, Role: store.SessionRoleMain, Harness: s.config().Spare.Harness}
	if _, err := s.store.SetAgentsIfAbsent(ctx, []store.Agent{agent}); err != nil {
		return fmt.Errorf("record the chat's agent: %w", err)
	}
	_, err = s.startSession(ctx, t.ID)
	return err
}

func cleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), chatCleanup)
}

// CloseChat closes a chat by hand: it stops the chat's sessions, removes its
// worktree unless c keeps it, and deletes its chat row. A chat with a run not
// finished stays open, as does one with unpushed work unless c says what to
// do with it. A clearing cut short is finished by the spare loop.
func (s *Service) CloseChat(ctx context.Context, taskID string, c WorktreeChoice) (*store.Task, error) {
	ctx, cancel := cleanupContext(ctx)
	defer cancel()
	t, err := s.closeChat(ctx, taskID, c)
	if err != nil {
		return nil, err
	}
	if err := s.clearChat(ctx, *t, "Ben closed the chat"); err != nil {
		return nil, err
	}
	return s.store.GetTask(ctx, taskID)
}

// closeChat marks the chat closed under the lock a promotion holds, so a chat
// is never closed while it is being made a task, nor promoted once closed.
func (s *Service) closeChat(ctx context.Context, taskID string, c WorktreeChoice) (*store.Task, error) {
	s.ingestMu.Lock()
	defer s.ingestMu.Unlock()
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if t.Kind != store.TaskKindChat {
		return nil, validate.Errorf("%s is a %s; only chats are closed this way", taskID, t.Kind)
	}
	if why, err := s.CloseBlocked(ctx, *t); err != nil {
		return nil, err
	} else if why != "" {
		return nil, validate.Errorf("%s", why)
	}
	if err := s.checkUnpushed(ctx, *t, c); err != nil {
		return nil, err
	}
	if c.KeepWorktree {
		return s.store.CloseChatKeepingWorktree(ctx, taskID)
	}
	return s.store.CloseChat(ctx, taskID, false)
}

// dropChat closes a chat, then stops its sessions and removes its worktree.
// The task is closed first, so nothing restarts a session being stopped. With
// spareOnly it leaves a spare Ben has claimed since alone.
func (s *Service) dropChat(ctx context.Context, taskID string, spareOnly bool, reason string) error {
	t, err := s.store.CloseChat(ctx, taskID, spareOnly)
	if err != nil {
		return err
	}
	return s.clearChat(ctx, *t, reason)
}

// clearChat stops a closed chat's sessions and removes its worktree, then
// deletes its chat row. A chat whose clearing fails keeps its row, and the
// spare loop tries again.
func (s *Service) clearChat(ctx context.Context, t store.Task, reason string) error {
	var errs []error
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: t.ID})
	if err != nil {
		errs = append(errs, err)
	}
	for _, sess := range sessions {
		if s.stopSession == nil {
			errs = append(errs, errors.New("this daemon cannot stop sessions"))
			break
		}
		if err := s.stopSession(ctx, sess.ID, reason); err != nil {
			errs = append(errs, err)
		}
	}
	// A worktree a session may still run in is left for the next try. A
	// daemon that stopped mid-start may have made the worktree without
	// recording it, so its place is worked out again.
	chat, err := s.store.GetChat(ctx, t.ID)
	if err != nil {
		errs = append(errs, err)
	}
	if repo, ok := s.config().Repo(t.Repo); ok && len(errs) == 0 && !chat.KeepWorktree {
		if err := worktree.Remove(ctx, s.chatWorktree(repo, t.ID)); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("clear chat %s away: %w", t.ID, err)
	}
	if err := s.store.DeleteChat(ctx, t.ID); err != nil {
		return err
	}
	slog.Info("chat dropped", "task", t.ID, "reason", reason)
	return nil
}

// clearClosedChats finishes clearing the chats that were closed but whose
// session or worktree was not cleared away.
func (s *Service) clearClosedChats(ctx context.Context) error {
	closed, err := s.store.ListChats(ctx, store.ChatFilter{Closed: true})
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range closed {
		t, err := s.store.GetTask(ctx, c.TaskID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err := s.clearChat(ctx, *t, "chat closed"); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// RecoverChats drops the chats a stopped daemon was starting for Ben: made
// before this daemon started, with no worktree or no session that ever
// launched. Ben never got them, and their start may have been cut off
// anywhere.
func (s *Service) RecoverChats(ctx context.Context) error {
	chats, err := s.store.ListChats(ctx, store.ChatFilter{})
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range chats {
		if c.Spare {
			continue
		}
		t, err := s.store.GetTask(ctx, c.TaskID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !t.CreatedAt.Before(s.started) {
			continue
		}
		started, err := s.chatStarted(ctx, *t)
		if err != nil || started {
			errs = append(errs, err)
			continue
		}
		if err := s.dropChat(ctx, t.ID, false, "the daemon stopped before the chat started"); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// chatStarted reports whether the chat's worktree was recorded and a session
// of it ever launched.
func (s *Service) chatStarted(ctx context.Context, t store.Task) (bool, error) {
	if t.Worktree == "" {
		return false, nil
	}
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: t.ID, IncludeEnded: true})
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(sessions, func(sess store.Session) bool { return sess.TmuxName != "" }), nil
}

// RunSpare first drops the chats a stopped daemon was starting, then keeps
// one spare chat ready for each of the config's spare repos, when woken and
// on a timer. Its first pass cleans up the spares a stopped daemon left.
func (s *Service) RunSpare(ctx context.Context) error {
	if err := s.RecoverChats(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("drop chats a stopped daemon was starting", "err", err)
	}
	ticker := time.NewTicker(sparePoll)
	defer ticker.Stop()
	for {
		if err := s.PollSpare(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("keep the spare chats", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.spareWake:
		case <-ticker.C:
		}
	}
}

// WakeSpare makes RunSpare look at the spares now.
func (s *Service) WakeSpare() {
	select {
	case s.spareWake <- struct{}{}:
	default:
	}
}

// PollSpare finishes clearing away closed chats, makes a spare for each spare
// repo with no ready one younger than max_age, then drops every other spare:
// one too old, a second of its repo, of a repo the config no longer names, or
// whose worktree or session a stopped daemon never finished.
func (s *Service) PollSpare(ctx context.Context) error {
	var errs []error
	if err := s.clearClosedChats(ctx); err != nil {
		errs = append(errs, err)
	}
	spares, err := s.store.ListChats(ctx, store.ChatFilter{Spare: true})
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	keep := map[string]string{}
	for _, c := range spares {
		ready, err := s.spareReady(ctx, c)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if ready && keep[c.Repo] == "" {
			keep[c.Repo] = c.TaskID
		}
	}
	for _, repo := range s.config().Spare.Repos {
		if keep[repo] != "" || !s.spareDue(repo) {
			continue
		}
		made, err := s.makeSpare(ctx, repo)
		if err != nil {
			errs = append(errs, err)
		}
		keep[repo] = made
	}
	for _, c := range spares {
		if keep[c.Repo] == c.TaskID {
			continue
		}
		err := s.dropChat(ctx, c.TaskID, true, "spare replaced")
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// spareReady reports whether a spare is of a spare repo, younger than
// max_age, with its worktree made and a live session.
func (s *Service) spareReady(ctx context.Context, c store.Chat) (bool, error) {
	t, err := s.store.GetTask(ctx, c.TaskID)
	if err != nil {
		return false, err
	}
	if !slices.Contains(s.config().Spare.Repos, c.Repo) || t.Worktree == "" || !s.now().Before(t.CreatedAt.Add(s.config().Spare.MaxAge)) {
		return false, nil
	}
	sessions, err := s.store.ListSessions(ctx, store.SessionFilter{TaskID: c.TaskID})
	if err != nil {
		return false, err
	}
	for _, sess := range sessions {
		if sess.TmuxName != "" {
			return true, nil
		}
	}
	return false, nil
}

// makeSpare writes a spare's chat row for repo, then makes its worktree and
// starts its session. It returns the spare's task ID, or "" when it did not
// start.
func (s *Service) makeSpare(ctx context.Context, repo string) (string, error) {
	t, _, err := s.store.CreateChat(ctx, store.Task{Title: chatTitle, Repo: repo}, true)
	if err != nil {
		return "", err
	}
	if err := s.prepareChat(ctx, t); err != nil {
		s.spareFailed(repo)
		startErr := fmt.Errorf("start a spare chat of %s: %w", repo, err)
		cleanCtx, cancel := cleanupContext(ctx)
		defer cancel()
		dropErr := s.dropChat(cleanCtx, t.ID, true, "the spare did not start")
		if errors.Is(dropErr, store.ErrNotFound) {
			dropErr = nil
		}
		return "", errors.Join(startErr, dropErr)
	}
	s.mu.Lock()
	delete(s.spareRetry, repo)
	s.mu.Unlock()
	slog.Info("spare chat ready", "task", t.ID, "repo", t.Repo)
	return t.ID, nil
}

// spareRetry is when a repo's next spare may be tried, after failures spares
// in a row did not start.
type spareRetry struct {
	failures int
	at       time.Time
}

func (s *Service) spareDue(repo string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.now().Before(s.spareRetry[repo].at)
}

func (s *Service) spareFailed(repo string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.spareRetry[repo]
	r.failures++
	r.at = s.now().Add(min(time.Duration(r.failures)*spareBackoff, maxSpareBackoff))
	s.spareRetry[repo] = r
}

func firstOr(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// Say queues Ben's text for the task's main session, delivered once it is
// idle. A chat still called "New chat" takes its title from the text, until
// its agent names it in its brief.
func (s *Service) Say(ctx context.Context, taskID, text string) (*store.Task, error) {
	if err := validate.Text("text", text, maxSayLength); err != nil {
		return nil, err
	}
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if !t.ClosedAt.IsZero() {
		return nil, validate.Errorf("task %s is closed", t.ID)
	}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		if err := s.Queue(ctx, tx, store.Message{TaskID: t.ID, Role: store.SessionRoleMain, Kind: MessageSay, Body: text}); err != nil {
			return err
		}
		if err := holdAll(ctx, tx, t.ID, "Ben messaged the coder"); err != nil {
			return err
		}
		title := titleFrom(text)
		if t.Kind != store.TaskKindChat || t.Title != chatTitle || title == "" {
			return nil
		}
		_, err := tx.UpdateTask(ctx, t.ID, func(t *store.Task) error {
			if t.Title == chatTitle {
				t.Title = title
			}
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	s.wakeOutbox()
	return t, nil
}

// ListTasks lists the tasks Ben sees: all but the spare chats.
func (s *Service) ListTasks(ctx context.Context, filter store.TaskFilter) ([]store.Task, error) {
	tasks, err := s.store.ListTasks(ctx, filter)
	if err != nil {
		return nil, err
	}
	spares, err := s.store.ListChats(ctx, store.ChatFilter{Spare: true})
	if err != nil {
		return nil, err
	}
	spare := map[string]bool{}
	for _, c := range spares {
		spare[c.TaskID] = true
	}
	return slices.DeleteFunc(tasks, func(t store.Task) bool { return spare[t.ID] }), nil
}

// isChat reports whether the session's task is a chat, which never has a
// review raised when a turn ends with nothing asked.
func (s *Service) isChat(ctx context.Context, sess *store.Session) (bool, error) {
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return false, err
	}
	return t.Kind == store.TaskKindChat, nil
}

// QuickTask is a task Ben files from the page: an issue in Todo under a
// tracked parent, named by its ID, ticket or title, and its queued task.
type QuickTask struct {
	Title  string
	Text   string
	Parent string
	Repo   string
}

// CreateQuickTask files the issue and makes its queued task in one call. A
// pass of ingest cannot land between the two, so it never makes a second
// task of the ticket.
func (s *Service) CreateQuickTask(ctx context.Context, q QuickTask) (*store.Task, error) {
	q.Title = strings.TrimSpace(q.Title)
	if err := validate.Text("title", q.Title, maxTitleLength); err != nil {
		return nil, err
	}
	if err := validate.OptionalText("text", q.Text, maxSayLength); err != nil {
		return nil, err
	}
	if _, err := s.pickedRepo(q.Repo); err != nil {
		return nil, err
	}
	repo, label, err := s.ticketRepo(q.Repo)
	if err != nil {
		return nil, err
	}
	if s.linear == nil {
		return nil, errNoLinear
	}
	parents, err := s.store.ListParents(ctx, store.ParentFilter{})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(q.Parent) == "" {
		return nil, validate.Errorf("parent is required: a tracked parent's ticket, title or ID")
	}
	parent, ok := findParent(parents, q.Parent)
	if !ok {
		return nil, validate.Errorf("parent %q is not tracked; a quick task goes under a tracked parent", q.Parent)
	}
	n := linear.NewIssue{Title: q.Title, Description: q.Text, State: linear.Todo, Label: label}
	if parent.Kind == store.ParentProject {
		n.Project = parent.LinearID
	} else {
		n.Parent = parent.Ticket
	}
	s.ingestMu.Lock()
	defer s.ingestMu.Unlock()
	issue, err := s.createIssue(ctx, n)
	if err != nil {
		return nil, err
	}
	t, err := s.store.CreateTask(ctx, store.Task{
		Kind:     store.TaskKindTask,
		Stage:    store.StageQueued,
		Ticket:   issue.Identifier,
		Title:    q.Title,
		Repo:     repo,
		ParentID: parent.ID,
	})
	if err != nil {
		return nil, fmt.Errorf("%s was filed in Linear, but its task was not made; ingest makes it on its next pass: %w", issue.Identifier, err)
	}
	slog.Info("filed a quick task", "task", t.ID, "ticket", t.Ticket, "parent", parent.ID)
	s.WakeStarts()
	return t, nil
}

// ticketRepo is the repo a filed ticket's task has, and the label that names
// it in Linear: none for the default repo, as ingest reads a ticket without a
// repo label.
func (s *Service) ticketRepo(name string) (repo, label string, err error) {
	name = strings.TrimSpace(name)
	if name == "" || name == s.config().DefaultRepo {
		return "", "", nil
	}
	if _, ok := s.config().Repo(name); !ok {
		return "", "", validate.Errorf("repo %q is not in the daemon's config (repos: %v)", name, s.config().RepoNames())
	}
	return name, "repo:" + name, nil
}

func (s *Service) createIssue(ctx context.Context, n linear.NewIssue) (linear.CreatedIssue, error) {
	ctx, cancel := context.WithTimeout(ctx, linearCallTimeout)
	defer cancel()
	issue, err := s.linear.CreateIssue(ctx, n)
	if err != nil {
		return linear.CreatedIssue{}, linearErr(err)
	}
	return issue, nil
}

// Promotion makes a chat a ticket, named by the chat's task or by a session
// of it, under a parent issue or a project (a tracked one's title, or any
// one's URL or slug ID). Repo, when given, must be the chat's. Plan makes the
// chat a plan rather than a task.
type Promotion struct {
	TaskID    string
	SessionID string
	Title     string
	Parent    string
	Project   string
	Repo      string
	Plan      bool
}

// Promote files the chat's issue In Progress, checks out its branch in the
// chat's worktree, and makes the chat a task in coding with the ticket, with
// a message telling the agent so. A promotion to a plan makes it a plan in
// shaping instead, with its ticket tracked as a parent.
func (s *Service) Promote(ctx context.Context, p Promotion) (*store.Task, error) {
	p.Title = strings.TrimSpace(p.Title)
	if err := validate.Text("title", p.Title, maxTitleLength); err != nil {
		return nil, err
	}
	if (p.Parent == "") == (p.Project == "") {
		return nil, validate.Errorf("give a parent ticket or a project, not both")
	}
	// Held from the check that this is still a chat to the write that makes
	// it a task, so two promotions never both file an issue and branch.
	s.ingestMu.Lock()
	defer s.ingestMu.Unlock()
	chat, err := s.promotedChat(ctx, p)
	if err != nil {
		return nil, err
	}
	_, label, err := s.ticketRepo(chat.Repo)
	if err != nil {
		return nil, err
	}
	if s.linear == nil {
		return nil, errNoLinear
	}
	n, parentID, err := s.promotionTarget(ctx, p)
	if err != nil {
		return nil, err
	}
	n.Title, n.State, n.Label = p.Title, linear.InProgress, label
	issue, err := s.createIssue(ctx, n)
	if err != nil {
		return nil, err
	}
	branch := worktree.BranchName(issue.Identifier, p.Title, "")
	if err := worktree.CheckoutNewBranch(ctx, chat.Worktree, branch); err != nil {
		return nil, fmt.Errorf("%s was filed in Linear, but branch %s was not checked out in %s: %w", issue.Identifier, branch, chat.Worktree, err)
	}
	if p.Plan {
		if err := s.trackIssue(ctx, issue); err != nil {
			return nil, fmt.Errorf("%s was filed in Linear and branch %s checked out, but the chat is still a chat: %w", issue.Identifier, branch, err)
		}
	}
	promoted, err := s.makeTask(ctx, chat.ID, promotedTicket{ticket: issue.Identifier, title: p.Title, branch: branch, parentID: parentID, plan: p.Plan})
	if err != nil {
		return nil, fmt.Errorf("%s was filed in Linear and branch %s checked out, but the chat is still a chat: %w", issue.Identifier, branch, err)
	}
	if !p.Plan {
		if _, err := s.store.SetAgentsIfAbsent(ctx, agentsFor(chat.ID, s.config().Agents)); err != nil {
			slog.Warn("record a promoted chat's reviewer", "task", chat.ID, "err", err)
		}
	}
	slog.Info("promoted a chat", "task", chat.ID, "ticket", issue.Identifier, "branch", branch, "plan", p.Plan)
	s.wakeOutbox()
	return promoted, nil
}

// promotedChat is the chat a promotion names, which Ben has claimed and whose
// worktree is made.
func (s *Service) promotedChat(ctx context.Context, p Promotion) (*store.Task, error) {
	id := p.TaskID
	if p.SessionID != "" {
		sess, err := s.liveSession(ctx, p.SessionID)
		if err != nil {
			return nil, err
		}
		id = sess.TaskID
	}
	if id == "" {
		return nil, validate.Errorf("a chat, or a session of one, is required")
	}
	t, err := s.store.GetTask(ctx, id)
	if err != nil {
		return nil, err
	}
	c, err := s.store.GetChat(ctx, t.ID)
	if t.Kind != store.TaskKindChat || errors.Is(err, store.ErrNotFound) || (err == nil && c.Spare) {
		return nil, validate.Errorf("task %s is not a chat", t.ID)
	}
	if err != nil {
		return nil, err
	}
	if p.Repo != "" && p.Repo != t.Repo {
		return nil, validate.Errorf("the chat's worktree is a checkout of %s, not %s; leave the repo out", t.Repo, p.Repo)
	}
	if t.Worktree == "" {
		return nil, validate.Errorf("chat %s has no worktree yet", t.ID)
	}
	if !t.ClosedAt.IsZero() {
		return nil, validate.Errorf("chat %s is closed", t.ID)
	}
	return t, nil
}

// promotionTarget is where the issue is filed, and the tracked parent it is
// under, if any.
func (s *Service) promotionTarget(ctx context.Context, p Promotion) (linear.NewIssue, string, error) {
	parents, err := s.store.ListParents(ctx, store.ParentFilter{})
	if err != nil {
		return linear.NewIssue{}, "", err
	}
	if p.Parent != "" {
		ticket := strings.ToUpper(strings.TrimSpace(p.Parent))
		if !ticketPattern.MatchString(ticket) {
			return linear.NewIssue{}, "", validate.Errorf("parent %q is not a ticket ID like ENG-123", p.Parent)
		}
		tracked, _ := findParent(parents, ticket)
		return linear.NewIssue{Parent: ticket}, tracked.ID, nil
	}
	if tracked, ok := findParent(parents, p.Project); ok && tracked.Kind == store.ParentProject {
		return linear.NewIssue{Project: tracked.LinearID}, tracked.ID, nil
	}
	ctx, cancel := context.WithTimeout(ctx, linearCallTimeout)
	defer cancel()
	project, err := s.linear.Project(ctx, p.Project)
	if err != nil {
		return linear.NewIssue{}, "", linearErr(err)
	}
	return linear.NewIssue{Project: project.ID}, "", nil
}

// promotedTicket is what a promoted chat becomes: a task in coding, or a
// plan in shaping, on its ticket and branch.
type promotedTicket struct {
	ticket, title, branch, parentID string
	plan                            bool
}

// makeTask turns the chat into a task in coding on its ticket and branch, or
// a plan in shaping, and queues the message that tells its agent, in one
// transaction.
func (s *Service) makeTask(ctx context.Context, id string, p promotedTicket) (*store.Task, error) {
	var promoted *store.Task
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		var err error
		promoted, err = tx.UpdateTask(ctx, id, func(t *store.Task) error {
			if t.Kind != store.TaskKindChat {
				return errNotChat
			}
			t.Kind, t.Stage = store.TaskKindTask, store.StageCoding
			if p.plan {
				t.Kind, t.Stage = store.TaskKindPlan, store.StageShaping
			}
			t.Ticket, t.Title, t.Branch, t.ParentID = p.ticket, p.title, p.branch, p.parentID
			return nil
		})
		if err != nil {
			return err
		}
		if err := tx.DeleteChat(ctx, id); err != nil {
			return err
		}
		if p.plan {
			if err := tx.CreatePlan(ctx, id, chatPlanPrompt, "Made a plan from the chat"); err != nil {
				return err
			}
			if err := s.Queue(ctx, tx, store.Message{
				TaskID: id, Role: store.SessionRoleMain, Kind: MessageMadePlan,
				Body: chatMadePlan(s.ticketFor(ctx, *promoted), promoted.Worktree),
			}); err != nil {
				return err
			}
			promoted, err = tx.GetTask(ctx, id)
			return err
		}
		if err := s.Queue(ctx, tx, store.Message{TaskID: id, Role: store.SessionRoleMain, Kind: MessagePromoted, Body: chatPromoted(p.ticket)}); err != nil {
			return err
		}
		if err := s.adoptLinkedPR(ctx, tx, id); err != nil {
			return err
		}
		promoted, err = tx.GetTask(ctx, id)
		return err
	})
	return promoted, err
}

// ChatRepo is a repo Ben can start a chat in. Default is the repo a chat
// with none named starts in; Spare says one is kept warm for it.
type ChatRepo struct {
	Name    string `json:"name"`
	Default bool   `json:"default"`
	Spare   bool   `json:"spare"`
}

// ChatRepos lists the configured repos: the default first, then the spare
// repos, then the rest by name.
func (s *Service) ChatRepos() []ChatRepo {
	def, _ := s.chatRepo("")
	repos := []ChatRepo{}
	for _, name := range s.config().RepoNames() {
		repos = append(repos, ChatRepo{Name: name, Default: name == def.Name, Spare: slices.Contains(s.config().Spare.Repos, name)})
	}
	rank := func(r ChatRepo) int {
		switch {
		case r.Default:
			return 0
		case r.Spare:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(repos, func(a, b ChatRepo) int { return cmp.Compare(rank(a), rank(b)) })
	return repos
}
