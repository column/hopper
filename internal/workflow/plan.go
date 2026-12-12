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

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/plan"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
	"github.com/column/hopper/internal/when"
)

// PlanFiling is a plan's tickets to file under a tracked parent issue. A dry
// run checks them and files nothing; it does not need the parent tracked.
type PlanFiling struct {
	File   plan.File
	DryRun bool
	// ByPlan marks the filing a plan task's approved card runs. Only that
	// one files under a plan's own ticket: the plan's tickets go through
	// its planner and Ben.
	ByPlan bool
	// OwnerID is the task that owns the to_todo timers of tickets with
	// start_after: the plan's, for a plan's filing. Otherwise it is the task
	// of SessionID, the agent filing.
	OwnerID   string
	SessionID string
}

// FiledTicket is one ticket of a plan as filing left it. Reused marks one an
// earlier filing made, found by the plan ID in its description.
type FiledTicket struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Repo       string   `json:"repo"`
	Identifier string   `json:"identifier,omitempty"`
	URL        string   `json:"url,omitempty"`
	State      string   `json:"state,omitempty"`
	BlockedBy  []string `json:"blocked_by,omitempty"`
	Reused     bool     `json:"reused,omitempty"`
	Look       bool     `json:"look,omitempty"`
	// StartAfter is the plan's start_after as written, and StartAt when it
	// moves to Todo: its timer's time once filed.
	StartAfter string    `json:"start_after,omitempty"`
	StartAt    time.Time `json:"start_at,omitzero"`
}

// FiledPlan is what filing a plan did, ticket by ticket, blockers first.
type FiledPlan struct {
	Parent  string        `json:"parent,omitempty"`
	DryRun  bool          `json:"dry_run,omitempty"`
	Tickets []FiledTicket `json:"tickets"`
}

// FilePlan files a plan's tickets under its parent so that none can start
// before its blockers are recorded: every new ticket goes in Backlog, the
// blocking relations are added, every ticket is read back from Linear and
// checked against the plan (repo label and complete set of blockers), and
// only then do the tickets move to Todo, where ingest takes them in order.
//
// Each ticket's description ends with its plan ID, so filing the file again
// (to finish after a failure, or with tickets added) finds the tickets it
// made in any state and files only the new ones; a finished ticket is left
// alone. Filings run one at a time.
func (s *Service) FilePlan(ctx context.Context, f PlanFiling) (*FiledPlan, error) {
	order, err := f.File.Check()
	if err != nil {
		return nil, validate.Errorf("%s", err)
	}
	cfg := s.config()
	out := &FiledPlan{DryRun: f.DryRun}
	now := s.now()
	for _, t := range order {
		repo, err := planRepo(cfg, t.Repo, f.File.Repo)
		if err != nil {
			return nil, fmt.Errorf("ticket %s: %w", t.ID, err)
		}
		ft := FiledTicket{ID: t.ID, Title: strings.TrimSpace(t.Title), Repo: repo, BlockedBy: t.BlockedBy, Look: t.Look, StartAfter: strings.TrimSpace(t.StartAfter)}
		if ft.StartAfter != "" {
			if ft.StartAt, err = when.Parse(ft.StartAfter, now); err != nil {
				return nil, validate.Errorf("ticket %s: start_after: %s", t.ID, err)
			}
			if ft.StartAt.Sub(now) > laterMax {
				return nil, validate.Errorf("ticket %s: start_after %s is more than a year away", t.ID, ft.StartAfter)
			}
		}
		out.Tickets = append(out.Tickets, ft)
	}
	if f.DryRun {
		return out, s.checkPlanInLinear(ctx, f.File.Parent, out)
	}
	if s.linear == nil {
		return nil, errNoLinear
	}
	parent, err := s.planParent(ctx, f.File.Parent)
	if err != nil {
		return nil, err
	}
	out.Parent = parent.Ticket
	if !f.ByPlan {
		pl, err := s.planByTicket(ctx, parent.Ticket, store.TaskFilter{})
		if err != nil {
			return nil, err
		}
		if pl != nil {
			return nil, validate.Errorf("%s is the ticket of plan %s, and only its planner files under it, on a card Ben approves; from a ticket of the plan, propose it with hopper plan suggest", parent.Ticket, pl.ID)
		}
	}
	owner, err := s.startAfterOwner(ctx, f, out.Tickets)
	if err != nil {
		return nil, err
	}
	if err := s.checkLabels(ctx, parent.Ticket, out.Tickets); err != nil {
		return nil, err
	}
	s.planMu.Lock()
	defer s.planMu.Unlock()
	filer := &planFiler{s: s, parent: parent.Ticket, name: f.File.Name, spec: f.File, order: order, out: out, owner: owner}
	if err := filer.file(ctx); err != nil {
		return out, filer.failed(err)
	}
	s.wakeIngest()
	return out, nil
}

// startAfterOwner is the task whose timers move the filing's start_after
// tickets to Todo, or nil when none has start_after.
func (s *Service) startAfterOwner(ctx context.Context, f PlanFiling, tickets []FiledTicket) (*store.Task, error) {
	if !slices.ContainsFunc(tickets, func(t FiledTicket) bool { return t.StartAfter != "" }) {
		return nil, nil
	}
	id := f.OwnerID
	if id == "" {
		if f.SessionID == "" {
			return nil, validate.Errorf("start_after needs a task to own its timers: file the plan from a hopper session, or through its plan's card")
		}
		sess, err := s.liveSession(ctx, f.SessionID)
		if err != nil {
			return nil, err
		}
		id = sess.TaskID
	}
	return s.store.GetTask(ctx, id)
}

// planRepo is the repo a ticket runs in: the first of names given, else the
// default, as one config has them. Every filed ticket carries its repo's
// label, the default's too, so a later change of default cannot move it.
func planRepo(cfg config.Config, names ...string) (string, error) {
	name := cfg.DefaultRepo
	for _, n := range slices.Backward(names) {
		if n = strings.TrimSpace(n); n != "" {
			name = n
		}
	}
	if name == "" {
		return "", validate.Errorf("no repo: give the ticket or the file a repo (the daemon's config has no default_repo; repos: %v)", cfg.RepoNames())
	}
	if _, ok := cfg.Repo(name); !ok {
		return "", validate.Errorf("repo %q is not in the daemon's config (repos: %v)", name, cfg.RepoNames())
	}
	return name, nil
}

func repoLabel(repo string) string { return "repo:" + repo }

// checkPlanInLinear is a dry run's look at Linear, when the daemon has a key
// and the file names a parent: the parent exists and every repo's label is
// there for its tickets. The parent need not be tracked yet.
func (s *Service) checkPlanInLinear(ctx context.Context, ref string, out *FiledPlan) error {
	ticket := strings.ToUpper(strings.TrimSpace(ref))
	if s.linear == nil || ticket == "" {
		return nil
	}
	if !ticketPattern.MatchString(ticket) {
		return validate.Errorf("parent %q is not a ticket such as ENG-123", ref)
	}
	out.Parent = ticket
	return s.checkLabels(ctx, ticket, out.Tickets)
}

// checkLabels fails before anything is filed if a repo's label is missing
// in Linear, rather than partway through.
func (s *Service) checkLabels(ctx context.Context, parent string, tickets []FiledTicket) error {
	var labels []string
	for _, t := range tickets {
		if l := repoLabel(t.Repo); !slices.Contains(labels, l) {
			labels = append(labels, l)
		}
	}
	slices.Sort(labels)
	for _, label := range labels {
		ctx, cancel := context.WithTimeout(ctx, linearCallTimeout)
		err := s.linear.CheckLabel(ctx, parent, label)
		cancel()
		if err != nil {
			return linearErr(fmt.Errorf("the plan needs the label %s in Linear: %w", label, err))
		}
	}
	return nil
}

// planParent is the tracked parent issue a plan files under. It must be
// tracked, or its tickets would sit in Todo with nothing to start them.
func (s *Service) planParent(ctx context.Context, ref string) (store.Parent, error) {
	ticket := strings.ToUpper(strings.TrimSpace(ref))
	if ticket == "" {
		return store.Parent{}, validate.Errorf("the plan needs a parent: set parent: ENG-123 in the file, or pass --parent")
	}
	if !ticketPattern.MatchString(ticket) {
		return store.Parent{}, validate.Errorf("parent %q is not a ticket such as ENG-123", ref)
	}
	parents, err := s.store.ListParents(ctx, store.ParentFilter{})
	if err != nil {
		return store.Parent{}, err
	}
	for _, p := range parents {
		if p.Kind == store.ParentIssue && p.Ticket == ticket {
			return p, nil
		}
	}
	return store.Parent{}, validate.Errorf("%s is not a tracked parent, so nothing would start its tickets: track it with hopper parent track %s, or file a new one with hopper parent create", ticket, ticket)
}

type planFiler struct {
	s      *Service
	parent string
	// name is the plan's name, which scopes the IDs in its tickets' markers.
	name  string
	spec  plan.File
	order []plan.Ticket
	out   *FiledPlan
	// ids are the Linear IDs of the plan's tickets, by plan ID, and of the
	// tickets in Linear they are blocked by, by identifier.
	ids map[string]string
	// finished are the plan IDs of tickets done or cancelled in Linear,
	// which filing leaves as they are.
	finished map[string]bool
	// waiting are the plan IDs of tickets in Backlog or Triage, the only
	// ones release moves.
	waiting map[string]bool
	// started are the identifiers of tickets whose task left the queue,
	// which hopper started whatever Linear's state says.
	started map[string]bool
	// owner owns the timers of start_after tickets.
	owner *store.Task
	// timersAtStart are the IDs of each ticket's pending to_todo timers
	// when filing began, before it read Linear.
	timersAtStart map[string][]string
}

func (p *planFiler) file(ctx context.Context) error {
	if err := p.fileInBacklog(ctx); err != nil {
		return err
	}
	if err := p.markLook(ctx); err != nil {
		return err
	}
	if err := p.block(ctx); err != nil {
		return err
	}
	if err := p.verify(ctx); err != nil {
		return err
	}
	return p.release(ctx)
}

// failed says where filing stopped, so the agent can fix the cause and file
// again.
func (p *planFiler) failed(err error) error {
	var filed []string
	for _, t := range p.out.Tickets {
		if t.Identifier != "" {
			filed = append(filed, t.ID+"="+t.Identifier+" ("+t.State+")")
		}
	}
	if len(filed) == 0 {
		return fmt.Errorf("file plan under %s: %w", p.parent, err)
	}
	return fmt.Errorf("file plan under %s: %w; the plan's tickets now: %s; fix the cause and file again, which finds them by the plan ID in their descriptions", p.parent, err, strings.Join(filed, ", "))
}

// children are the parent's sub-issues whose last line names this plan, by
// their ID in it. Two naming the same ID is an error: filing cannot tell
// which is the plan's.
func (p *planFiler) children(ctx context.Context) (map[string]linear.Child, error) {
	var all []linear.Child
	err := p.withTimeout(ctx, func(ctx context.Context) error {
		var err error
		all, err = p.s.linear.AllChildren(ctx, p.parent)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("read the sub-issues of %s: %w", p.parent, linearErr(err))
	}
	byID := map[string]linear.Child{}
	for _, c := range all {
		name, id, ok := plan.Marker(c.Description)
		if !ok || name != p.name {
			continue
		}
		if other, dup := byID[id]; dup {
			return nil, fmt.Errorf("%s and %s are both ticket %s of plan %s; cancel one or change its last line", other.Identifier, c.Identifier, id, p.name)
		}
		byID[id] = c
	}
	return byID, nil
}

func (p *planFiler) fileInBacklog(ctx context.Context) error {
	// Read before Linear, so a timer that fires after Linear was read is
	// one of these, and release can tell its wake beat this filing.
	var err error
	if p.timersAtStart, err = p.s.pendingTicketTimers(ctx); err != nil {
		return err
	}
	existing, err := p.children(ctx)
	if err != nil {
		return err
	}
	if err := p.checkSchedules(ctx, existing); err != nil {
		return err
	}
	p.ids, p.finished, p.waiting = map[string]string{}, map[string]bool{}, map[string]bool{}
	if p.started, err = p.s.startedTickets(ctx); err != nil {
		return err
	}
	for i, t := range p.order {
		ft := &p.out.Tickets[i]
		if c, ok := existing[t.ID]; ok {
			ft.Identifier, ft.State, ft.Reused = c.Identifier, c.State, true
			p.ids[t.ID] = c.ID
			p.finished[t.ID] = c.StateType == "completed" || c.StateType == "canceled"
			p.waiting[t.ID] = c.StateType == "backlog" || c.StateType == "triage"
			if err := p.revise(ctx, c, ft.Title, p.spec.Body(t)); err != nil {
				return err
			}
			continue
		}
		created, err := p.s.createIssue(ctx, linear.NewIssue{
			Title: ft.Title, Description: p.spec.Body(t), Parent: p.parent, State: linear.Backlog, Label: repoLabel(ft.Repo),
		})
		if err != nil {
			return fmt.Errorf("file %s: %w", t.ID, err)
		}
		ft.Identifier, ft.URL, ft.State = created.Identifier, created.URL, linear.Backlog
		p.ids[t.ID] = created.ID
		p.waiting[t.ID] = true
		slog.Info("filed a plan ticket", "parent", p.parent, "ticket", created.Identifier, "plan_id", t.ID)
	}
	return nil
}

// markLook records which of the filed tickets are look tickets, before any
// reaches Todo, so a ticket filed with or without a plan's card has its look
// when it becomes a task. Filing again sets or clears it.
func (p *planFiler) markLook(ctx context.Context) error {
	for _, ft := range p.out.Tickets {
		if ft.Identifier == "" {
			continue
		}
		if err := p.s.store.SetTicketLook(ctx, store.TicketLook{Ticket: ft.Identifier, Look: ft.Look}); err != nil {
			return err
		}
	}
	return nil
}

// revise gives a ticket that has not started (in Backlog, or in Todo with
// its task still queued) the title and description of the plan being filed:
// an earlier attempt's text never reaches Todo, and a revision of the plan
// changes a ticket still waiting. A ticket started is the work's now, and is
// left as it is. Its task cannot start meanwhile: a start waits out its
// plan's filing.
func (p *planFiler) revise(ctx context.Context, c linear.Child, title, body string) error {
	if c.StateType != "backlog" && c.StateType != "triage" && c.StateType != "unstarted" || p.started[c.Identifier] {
		return nil
	}
	if c.Title == title && strings.TrimSpace(c.Description) == strings.TrimSpace(body) {
		return nil
	}
	err := p.withTimeout(ctx, func(ctx context.Context) error { return p.s.linear.UpdateText(ctx, c.ID, title, body) })
	if err != nil {
		return fmt.Errorf("update %s to the plan's text: %w", c.Identifier, linearErr(err))
	}
	slog.Info("revised a plan ticket", "parent", p.parent, "ticket", c.Identifier)
	return nil
}

// startedTickets are the tickets whose task has left the queue.
func (s *Service) startedTickets(ctx context.Context) (map[string]bool, error) {
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{IncludeClosed: true})
	if err != nil {
		return nil, err
	}
	started := map[string]bool{}
	for _, t := range tasks {
		if t.Ticket != "" && t.Kind == store.TaskKindTask && t.Stage != store.StageQueued {
			started[t.Ticket] = true
		}
	}
	return started, nil
}

// block adds each blocking relation the plan wants and Linear lacks, and
// names every blocker by its identifier. A finished ticket is left alone.
func (p *planFiler) block(ctx context.Context) error {
	for i, t := range p.order {
		ft := &p.out.Tickets[i]
		ft.BlockedBy = nil
		for _, ref := range t.BlockedBy {
			blocker, err := p.blockerIdentifier(ctx, ref)
			if err != nil {
				return fmt.Errorf("%s is blocked by %s: %w", t.ID, ref, err)
			}
			ft.BlockedBy = append(ft.BlockedBy, blocker)
		}
		if p.finished[t.ID] {
			continue
		}
		have, err := p.blockers(ctx, ft.Identifier)
		if err != nil {
			return err
		}
		for j, ref := range t.BlockedBy {
			if slices.Contains(have, ft.BlockedBy[j]) {
				continue
			}
			blockerID, blockedID := p.ids[ref], p.ids[t.ID]
			if err := p.withTimeout(ctx, func(ctx context.Context) error { return p.s.linear.Block(ctx, blockerID, blockedID) }); err != nil {
				return fmt.Errorf("record that %s blocks %s: %w", ft.BlockedBy[j], ft.Identifier, err)
			}
		}
	}
	return nil
}

// blockerIdentifier is the identifier of a blocker, a ticket of the plan or
// one already in Linear, whose Linear ID it reads when it has not yet.
func (p *planFiler) blockerIdentifier(ctx context.Context, ref string) (string, error) {
	for _, ft := range p.out.Tickets {
		if ft.ID == ref {
			return ft.Identifier, nil
		}
	}
	if _, ok := p.ids[ref]; !ok {
		var issue linear.Parent
		err := p.withTimeout(ctx, func(ctx context.Context) error {
			var err error
			issue, err = p.s.linear.Issue(ctx, ref)
			return err
		})
		if err != nil {
			return "", linearErr(err)
		}
		p.ids[ref] = issue.ID
	}
	return ref, nil
}

// verify reads the plan's tickets back from Linear and fails unless each
// unfinished one is still under the parent with exactly its repo's label and
// exactly the plan's blockers, so no ticket reaches Todo to wait on the
// wrong thing or start in the wrong repo.
func (p *planFiler) verify(ctx context.Context) error {
	now, err := p.children(ctx)
	if err != nil {
		return err
	}
	var wrong []string
	for _, ft := range p.out.Tickets {
		if p.finished[ft.ID] {
			continue
		}
		c, ok := now[ft.ID]
		if !ok || c.Identifier != ft.Identifier {
			wrong = append(wrong, fmt.Sprintf("%s is no longer under %s as plan ticket %s", ft.Identifier, p.parent, ft.ID))
			continue
		}
		if repos := repoLabels(c.Labels); len(repos) != 1 || !strings.EqualFold(repos[0], repoLabel(ft.Repo)) {
			wrong = append(wrong, fmt.Sprintf("%s has repo labels %v, not just %s", ft.Identifier, repos, repoLabel(ft.Repo)))
		}
		have, err := p.blockers(ctx, ft.Identifier)
		if err != nil {
			return err
		}
		if !sameSet(ft.BlockedBy, have) {
			wrong = append(wrong, fmt.Sprintf("%s is blocked by %v; the plan has %v", ft.Identifier, have, ft.BlockedBy))
		}
	}
	if len(wrong) > 0 {
		return fmt.Errorf("linear does not match the plan, so no ticket moved to Todo: %s", strings.Join(wrong, "; "))
	}
	return nil
}

func repoLabels(labels []string) []string {
	var repos []string
	for _, l := range labels {
		if strings.HasPrefix(strings.ToLower(l), "repo:") {
			repos = append(repos, l)
		}
	}
	return repos
}

func sameSet(a, b []string) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(x string) bool { return !slices.Contains(b, x) }) &&
		!slices.ContainsFunc(b, func(x string) bool { return !slices.Contains(a, x) })
}

// release moves the tickets waiting in Backlog to Todo, blockers first,
// except held ones and those whose start_after is to come, which wait on a
// to_todo timer instead.
func (p *planFiler) release(ctx context.Context) error {
	for i, t := range p.order {
		ft := &p.out.Tickets[i]
		if t.Hold && !p.waiting[t.ID] {
			// Its old timer may have moved it out of Backlog before filing
			// read Linear: that is a hold that lost, not one to skip.
			if err := p.s.cancelStartAfter(ctx, ft.Identifier, p.timersAtStart[ft.Identifier]); err != nil {
				return err
			}
		}
		if !p.waiting[t.ID] {
			continue
		}
		if ft.StartAfter != "" && ft.StartAt.After(p.s.now()) {
			at, err := p.s.startAfterTimer(ctx, p.owner, ft.Identifier, ft.StartAfter, ft.StartAt, p.timersAtStart[ft.Identifier])
			if err != nil {
				return fmt.Errorf("keep %s in Backlog until %s: %w", ft.Identifier, ft.StartAfter, err)
			}
			ft.StartAt = at
			continue
		}
		// A start_after it no longer has, or one that became a hold, must
		// not move it later.
		if err := p.s.cancelStartAfter(ctx, ft.Identifier, p.timersAtStart[ft.Identifier]); err != nil {
			return err
		}
		if t.Hold {
			continue
		}
		var moved bool
		err := p.withTimeout(ctx, func(ctx context.Context) error {
			var err error
			moved, err = p.s.linear.MoveTo(ctx, ft.Identifier, linear.Todo)
			return err
		})
		if err != nil {
			return fmt.Errorf("move %s to Todo: %w", ft.Identifier, err)
		}
		if moved {
			ft.State = linear.Todo
		}
	}
	return nil
}

func (p *planFiler) blockers(ctx context.Context, identifier string) ([]string, error) {
	var blockers []linear.Blocker
	err := p.withTimeout(ctx, func(ctx context.Context) error {
		var err error
		blockers, err = p.s.linear.Blockers(ctx, identifier)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("read the blockers of %s: %w", identifier, err)
	}
	ids := make([]string, 0, len(blockers))
	for _, b := range blockers {
		ids = append(ids, b.Identifier)
	}
	return ids, nil
}

func (p *planFiler) withTimeout(ctx context.Context, call func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, linearCallTimeout)
	defer cancel()
	return call(ctx)
}

// startAfterTimer has one pending to_todo timer move ticket to Todo for
// start_after as written, and returns when it does. Filing again with the
// same start_after keeps the timer it made, so "3d" stays three days from
// the first filing; a changed one moves it. When one of the timers seen
// pending at the filing's start has fired since, its wake won, and this
// reports that instead.
func (s *Service) startAfterTimer(
	ctx context.Context,
	owner *store.Task,
	ticket, startAfter string,
	at time.Time,
	seen []string,
) (time.Time, error) {
	if owner == nil {
		return time.Time{}, errors.New("no task owns the start_after timers")
	}
	s.ticketTimerMu.Lock()
	defer s.ticketTimerMu.Unlock()
	payload, err := json.Marshal(store.TicketTimer{Ticket: ticket, StartAfter: startAfter})
	if err != nil {
		return time.Time{}, fmt.Errorf("encode start_after timer: %w", err)
	}
	reason := "Move " + ticket + " to Todo after " + startAfter
	due := at
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		if err := wakeWon(ctx, tx, ticket, seen); err != nil {
			return err
		}
		pending, err := tx.ListTimers(ctx, store.TimerFilter{Kind: store.TimerToTodo, State: store.TimerPending, Ticket: ticket})
		if err != nil {
			return err
		}
		if len(pending) == 0 {
			_, err := tx.CreateTimer(ctx, store.Timer{OwnerKind: timerOwner(owner), OwnerID: owner.ID, Kind: store.TimerToTodo, DueAt: at, Payload: payload, Reason: reason})
			return err
		}
		var have store.TicketTimer
		if err := json.Unmarshal(pending[0].Payload, &have); err != nil {
			return fmt.Errorf("read timer %s: %w", pending[0].ID, err)
		}
		if have.StartAfter == startAfter {
			due = pending[0].DueAt
			return nil
		}
		_, err = tx.UpdateTimer(ctx, pending[0].ID, func(t *store.Timer) error {
			t.DueAt, t.Payload, t.Reason = at, payload, reason
			return nil
		})
		return err
	})
	if err != nil {
		return time.Time{}, err
	}
	s.wakeTimers()
	slog.Info("a plan ticket waits for its start_after", "ticket", ticket, "start_after", startAfter, "at", due)
	return due, nil
}

// cancelStartAfter cancels the ticket's pending to_todo timers, unless one
// seen pending at the filing's start has fired since.
func (s *Service) cancelStartAfter(ctx context.Context, ticket string, seen []string) error {
	s.ticketTimerMu.Lock()
	defer s.ticketTimerMu.Unlock()
	return s.store.InTx(ctx, func(tx store.Tx) error {
		if err := wakeWon(ctx, tx, ticket, seen); err != nil {
			return err
		}
		_, err := cancelTicketTimers(ctx, tx, ticket)
		return err
	})
}

// wakeWon reports a conflict when one of the ticket's timers seen pending
// at the filing's start fired while it ran: the ticket went to Todo at its
// old time, which this filing's reading of Linear does not show.
func wakeWon(ctx context.Context, tx store.Tx, ticket string, seen []string) error {
	if len(seen) == 0 {
		return nil
	}
	fired, err := tx.ListTimers(ctx, store.TimerFilter{Kind: store.TimerToTodo, State: store.TimerFired, Ticket: ticket})
	if err != nil {
		return err
	}
	for _, t := range fired {
		if slices.Contains(seen, t.ID) {
			return validate.Errorf("%s moved to Todo at its old start_after (%s) while this filing ran, so its new schedule or hold cannot hold it back; file again to see where it is", ticket, t.DueAt.Local().Format("2006-01-02 15:04"))
		}
	}
	return nil
}

// pendingTicketTimers are the IDs of the pending to_todo timers, by ticket.
func (s *Service) pendingTicketTimers(ctx context.Context) (map[string][]string, error) {
	timers, err := s.store.ListTimers(ctx, store.TimerFilter{Kind: store.TimerToTodo, State: store.TimerPending})
	if err != nil {
		return nil, err
	}
	byTicket := map[string][]string{}
	for _, t := range timers {
		ticket, err := timerTicket(t.Payload)
		if err != nil {
			return nil, err
		}
		byTicket[ticket] = append(byTicket[ticket], t.ID)
	}
	return byTicket, nil
}

// checkSchedules refuses, before filing changes anything, a start_after
// still to come on a ticket already out of Backlog: it is in Todo or started,
// so nothing would hold it back. One whose start_after timer already fired
// with the same text is the earlier filing's, and is fine.
func (p *planFiler) checkSchedules(ctx context.Context, existing map[string]linear.Child) error {
	var wrong []string
	for i, t := range p.order {
		ft := p.out.Tickets[i]
		c, ok := existing[t.ID]
		if !ok || ft.StartAfter == "" || !ft.StartAt.After(p.s.now()) {
			continue
		}
		switch c.StateType {
		case "backlog", "triage", "completed", "canceled":
			continue
		}
		fired, err := p.s.store.ListTimers(ctx, store.TimerFilter{Kind: store.TimerToTodo, State: store.TimerFired, Ticket: c.Identifier})
		if err != nil {
			return err
		}
		if slices.ContainsFunc(fired, func(tm store.Timer) bool {
			var have store.TicketTimer
			return json.Unmarshal(tm.Payload, &have) == nil && have.StartAfter == ft.StartAfter
		}) {
			continue
		}
		wrong = append(wrong, fmt.Sprintf("%s (%s) is already %s, so start_after %s cannot hold it back; drop start_after, or move it to Backlog in Linear and file again", c.Identifier, t.ID, c.State, ft.StartAfter))
	}
	if len(wrong) > 0 {
		return validate.Errorf("%s", strings.Join(wrong, "; "))
	}
	return nil
}
