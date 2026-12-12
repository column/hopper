package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/column/hopper/internal/checks"
	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/plan"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
	"github.com/column/hopper/internal/worktree"
)

// planScratchDir, under worktrees_dir, holds the directories plans without
// a repo work in.
const planScratchDir = "_plans"

const (
	optionFileAgain     = 1
	optionBackToSlicing = 2
)

// planOptions are Ben's choices on a plan's slicing and filing cards.
var planOptions = []request.Option{
	{Label: "Approve", Action: request.DoApprove},
	{Label: "Send comments", Action: request.DoComments},
}

// planReadyFrom is the plan stages each of its ready stages may be called
// from: a card can be raised again, with a new doc or tickets, until Ben
// approves one.
var planReadyFrom = map[request.ReadyStage][]store.Stage{
	request.StageSlicing: {store.StageShaping, store.StageSlicing},
	request.StageFiling:  {store.StageSlicing, store.StageFiling},
	// A revision is raised while the plan's tickets are being worked;
	// approving one with tickets files them, and the plan comes back.
	request.StageRevision: {store.StageImplementing},
}

// NewPlan is a plan Ben starts: its title and prompt, the tracked parent or
// project its own ticket is filed under, and the repo it works in, if any.
type NewPlan struct {
	Title  string
	Prompt string
	Under  string
	Repo   string
	// Auto starts the plan in auto mode, when Ben asked for a plan that runs
	// without him.
	Auto bool
}

// CreatePlan files the plan's own ticket in Backlog under the tracked parent
// or project Ben picked, tracks it as a parent so the tickets the plan files
// under it become tasks, and makes the plan's task in shaping. The plans loop
// starts its session.
func (s *Service) CreatePlan(ctx context.Context, n NewPlan) (*store.Task, error) {
	n.Title, n.Prompt, n.Repo = strings.TrimSpace(n.Title), strings.TrimSpace(n.Prompt), strings.TrimSpace(n.Repo)
	if err := validate.Text("title", n.Title, maxTitleLength); err != nil {
		return nil, err
	}
	if err := validate.Text("prompt", n.Prompt, maxSayLength); err != nil {
		return nil, err
	}
	if n.Repo != "" {
		if _, err := s.pickedRepo(n.Repo); err != nil {
			return nil, err
		}
	}
	if s.linear == nil {
		return nil, errNoLinear
	}
	parents, err := s.store.ListParents(ctx, store.ParentFilter{})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(n.Under) == "" {
		return nil, validate.Errorf("under is required: the tracked parent or project to file the plan's ticket under")
	}
	under, ok := findParent(parents, n.Under)
	if !ok {
		return nil, validate.Errorf("%q is not a tracked parent or project; the plan's ticket goes under one", n.Under)
	}
	issue := linear.NewIssue{Title: n.Title, Description: n.Prompt, State: linear.Backlog}
	if under.Kind == store.ParentProject {
		issue.Project = under.LinearID
	} else {
		issue.Parent = under.Ticket
	}
	created, err := s.createIssue(ctx, issue)
	if err != nil {
		return nil, err
	}
	if _, err := s.store.TrackParent(ctx, store.Parent{LinearID: created.ID, Ticket: created.Identifier, Title: created.Title, Kind: store.ParentIssue}); err != nil {
		return nil, fmt.Errorf("%s was filed in Linear but is not tracked, and its plan was not made: %w", created.Identifier, err)
	}
	t, err := s.store.CreatePlanTask(ctx, store.Task{Title: n.Title, Ticket: created.Identifier, Repo: n.Repo, ParentID: under.ID}, n.Prompt)
	if err != nil {
		return nil, fmt.Errorf("%s was filed in Linear and tracked, but its plan was not made: %w", created.Identifier, err)
	}
	if n.Auto {
		if _, err := s.store.UpdatePlan(ctx, t.ID, "Started in auto mode, as Ben asked: the planner and hopper decide for him, and his cards are only what they cannot", func(p *store.Plan) error {
			p.Auto = true
			return nil
		}); err != nil {
			return nil, fmt.Errorf("%s was made, but not in auto mode: %w", t.ID, err)
		}
	}
	slog.Info("plan made", "task", t.ID, "ticket", t.Ticket, "under", under.ID, "repo", t.Repo, "auto", n.Auto)
	s.WakePlans()
	return t, nil
}

// RunPlans starts plans, files the tickets of the ones Ben approved, and
// tells a planner when its tickets land, when woken and on a timer.
func (s *Service) RunPlans(ctx context.Context) error {
	ticker := time.NewTicker(s.startEvery)
	defer ticker.Stop()
	for {
		if err := s.PollPlans(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("move plans on", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.planWake:
		case <-ticker.C:
		}
	}
}

// WakePlans makes RunPlans look at the plans now.
func (s *Service) WakePlans() {
	select {
	case s.planWake <- struct{}{}:
	default:
	}
}

// PollPlans is one look at every open plan: it starts one whose session
// never launched, files the tickets of one in filing, and checks whether one
// implementing is done. It first closes the tickets whose work is done: a
// plan's, and one reopened to run a later check that passed.
func (s *Service) PollPlans(ctx context.Context) error {
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return err
	}
	var errs []error
	// Plan tickets close first, so a plan whose last ticket closes now sees
	// it closed.
	if err := s.closePlanTickets(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := s.closeCheckedTickets(ctx); err != nil {
		errs = append(errs, err)
	}
	for _, t := range tasks {
		if t.Kind != store.TaskKindPlan || !t.ClosedAt.IsZero() {
			continue
		}
		if err := s.pollPlan(ctx, t); err != nil {
			errs = append(errs, fmt.Errorf("plan %s: %w", t.ID, err))
		}
	}
	if err := s.autoAnswer(ctx); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (s *Service) pollPlan(ctx context.Context, t store.Task) error {
	started, err := s.planStarted(ctx, t)
	if err != nil {
		return err
	}
	if !started {
		return s.maybeStartPlan(ctx, t)
	}
	switch t.Stage {
	case store.StageFiling:
		return s.maybeFilePlan(ctx, t)
	case store.StageImplementing:
		if err := s.store.InTx(ctx, func(tx store.Tx) error {
			_, err := s.wakeForSuggestions(ctx, tx, t)
			return err
		}); err != nil {
			return err
		}
		return s.followPlan(ctx, t)
	}
	return nil
}

func (s *Service) planStarted(ctx context.Context, t store.Task) (bool, error) {
	if t.Worktree == "" {
		return false, nil
	}
	return s.sessionLaunched(ctx, t.ID)
}

// maybeStartPlan starts the plan's session, spacing out the retries of one
// that failed, and asks Ben once it has failed maxStartAttempts times.
func (s *Service) maybeStartPlan(ctx context.Context, t store.Task) error {
	if gaveUp(t) || !s.startDue(t) {
		return nil
	}
	err := s.startPlan(ctx, t)
	if err == nil {
		s.forgetStart(t.ID)
		slog.Info("plan started", "task", t.ID, "ticket", t.Ticket, "dir", t.Worktree)
		return nil
	}
	slog.Warn("plan did not start", "task", t.ID, "ticket", t.Ticket, "attempt", t.StartAttempts+1, "err", err)
	s.noteStart(t.ID)
	_, _, uerr := s.store.UpdateTaskRaising(ctx, t.ID, func(t *store.Task) (*store.Request, error) {
		t.StartError = err.Error()
		t.StartAttempts++
		if errors.As(err, new(stuck)) {
			t.StartAttempts = max(t.StartAttempts, maxStartAttempts)
		}
		if t.StartAttempts < maxStartAttempts {
			return nil, nil
		}
		return startFailedRequest(*t, err)
	})
	if uerr != nil {
		return errors.Join(err, fmt.Errorf("record the start error: %w", uerr))
	}
	return nil
}

// startPlan makes the plan's directory, records its agent, queues its first
// message and starts its session.
func (s *Service) startPlan(ctx context.Context, t store.Task) error {
	if s.startSession == nil {
		return errors.New("this daemon cannot start sessions")
	}
	dir, branch, err := s.preparePlanDir(ctx, t)
	if err != nil {
		return err
	}
	if t.Worktree != dir || t.Branch != branch {
		if _, err := s.store.UpdateTask(ctx, t.ID, func(t *store.Task) error {
			t.Worktree, t.Branch = dir, branch
			return nil
		}); err != nil {
			return err
		}
	}
	coder := s.config().Agents.Coder
	if _, err := s.store.SetAgentsIfAbsent(ctx, []store.Agent{{TaskID: t.ID, Role: store.SessionRoleMain, Harness: coder.Harness, Model: coder.Model}}); err != nil {
		return fmt.Errorf("record the plan's agent: %w", err)
	}
	p, err := s.store.GetPlan(ctx, t.ID)
	if err != nil {
		return err
	}
	if err := s.queueFirst(ctx, t.ID, planKickoff(s.ticketFor(ctx, t), dir, t.Repo != "", p.Prompt)); err != nil {
		return err
	}
	if _, err := s.startSession(ctx, t.ID); err != nil {
		launched, lerr := s.sessionLaunched(ctx, t.ID)
		if lerr != nil {
			return errors.Join(fmt.Errorf("start the session: %w", err), lerr)
		}
		if !launched {
			return fmt.Errorf("start the session: %w", err)
		}
		slog.Warn("the plan's session launched though its start failed", "task", t.ID, "err", err)
	}
	if _, err := s.store.UpdateTask(ctx, t.ID, func(t *store.Task) error {
		t.StartError, t.StartAttempts = "", 0
		return nil
	}); err != nil {
		slog.Warn("clear the start errors of a started plan", "task", t.ID, "err", err)
	}
	return nil
}

// preparePlanDir is where the plan's agent works: a worktree of its repo, on
// a branch of its own, or a scratch directory when it has no repo.
func (s *Service) preparePlanDir(ctx context.Context, t store.Task) (dir, branch string, err error) {
	if t.Repo == "" {
		dir = s.planScratch(t)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", "", fmt.Errorf("make the plan's directory: %w", err)
		}
		return dir, "", nil
	}
	repo, w, err := s.worktreeFor(t)
	if err != nil {
		return "", "", err
	}
	if err := worktree.Create(ctx, w); err != nil {
		return "", "", err
	}
	if err := worktree.Prepare(ctx, w, repo.Vendor); err != nil {
		return "", "", err
	}
	return w.Dir, w.Branch, nil
}

func (s *Service) planScratch(t store.Task) string {
	return filepath.Join(s.config().WorktreesDir, planScratchDir, cmp.Or(t.Ticket, t.ID))
}

// readyPlan raises the card that moves a plan on: the plan doc for slicing,
// or the tickets for filing. It replaces the plan's open card. Raising the
// tickets again after a failed filing puts the plan back in slicing until
// Ben approves them.
func (s *Service) readyPlan(ctx context.Context, c ReadyCall) (ReadyResult, error) {
	id, decided, err := s.raisePlanCard(ctx, c)
	return ReadyResult{RequestID: id, Decided: decided}, err
}

// raisePlanCard raises the plan's card, or decides a revision in auto mode,
// reporting which.
func (s *Service) raisePlanCard(ctx context.Context, c ReadyCall) (id string, decided bool, err error) {
	sess, err := s.liveSession(ctx, c.SessionID)
	if err != nil {
		return "", false, err
	}
	if sess.Role != store.SessionRoleMain {
		return "", false, validate.Errorf("only the plan's agent runs hopper ready")
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return "", false, err
	}
	if t.Kind != store.TaskKindPlan {
		return "", false, validate.Errorf("%s is a %s; hopper ready %s is for a plan", t.ID, t.Kind, c.Stage)
	}
	c.Summary = strings.TrimSpace(c.Summary)
	if c.Summary == "" {
		return "", false, validate.Errorf("hopper ready %s needs a --summary for Ben's card", c.Stage)
	}
	if err := (&request.Review{Summary: c.Summary}).Validate(); err != nil {
		return "", false, err
	}
	if len(c.Options) > 0 {
		return "", false, validate.Errorf("a plan's card has its own options: Approve and Send comments")
	}
	if from := planReadyFrom[c.Stage]; !slices.Contains(from, t.Stage) {
		return "", false, validate.Errorf("%s is in stage %s; hopper ready %s is for a plan in stage %s", t.ID, t.Stage, c.Stage, joinStages(from))
	}
	if s.isFiling(t.ID) {
		return "", false, validate.Errorf("hopper is filing %s's tickets now; wait for the result", t.ID)
	}
	if err := checkRevision(&c); err != nil {
		return "", false, err
	}
	if err := s.checkAnswers(ctx, *t, c); err != nil {
		return "", false, err
	}
	auto, err := s.decidesItself(ctx, *t, &c)
	if err != nil {
		return "", false, err
	}
	items, tickets, err := s.planCardItems(ctx, *t, c)
	if err != nil {
		return "", false, err
	}
	if auto {
		return "", true, s.decideRevision(ctx, *t, c, items, tickets)
	}
	review := request.Review{Summary: cardSummary(c), Stage: c.Stage, Options: planOptions, Items: items}
	if err := review.Validate(); err != nil {
		tickets.remove()
		return "", false, err
	}
	payload, err := json.Marshal(review)
	if err != nil {
		tickets.remove()
		return "", false, fmt.Errorf("encode review: %w", err)
	}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil {
			return err
		}
		if cur.Stage != t.Stage {
			return validate.Errorf("%s moved to stage %s meanwhile; try again", t.ID, cur.Stage)
		}
		if s.isFiling(t.ID) {
			return validate.Errorf("hopper is filing %s's tickets now; wait for the result", t.ID)
		}
		if err := cancelReadyCards(ctx, tx, t.ID); err != nil {
			return err
		}
		if err := cancelPlanFilingCards(ctx, tx, t.ID); err != nil {
			return err
		}
		if tickets != nil {
			if _, err := tx.CreateDoc(ctx, store.Doc{ID: tickets.id, TaskID: t.ID, Kind: store.DocMarkdown, Title: tickets.title, Path: tickets.path}); err != nil {
				return err
			}
		}
		req, err := tx.CreateRequest(ctx, store.Request{TaskID: t.ID, SessionID: sess.ID, Type: store.RequestReview, Payload: payload, RaisedBy: store.RaisedByAgent})
		if err != nil {
			return err
		}
		id = req.ID
		var hide string
		_, err = tx.UpdatePlan(ctx, t.ID, planCardNote(c.Stage, tickets), func(p *store.Plan) error {
			p.FilingError = ""
			if c.Stage == request.StageRevision {
				for i, sg := range p.Suggestions {
					switch {
					case sg.Decided:
					case slices.Contains(c.Answers, sg.ID):
						v, _ := c.verdictOf(sg.ID)
						p.Suggestions[i].RequestID, p.Suggestions[i].Verdict, p.Suggestions[i].Reason = id, v.Verdict, v.Reason
					default:
						p.Suggestions[i].RequestID, p.Suggestions[i].Verdict, p.Suggestions[i].Reason = "", "", ""
					}
				}
			}
			if c.Stage == request.StageSlicing {
				p.DocID = items[0].DocID
			}
			if tickets == nil {
				return nil
			}
			hide = p.TicketsDocID
			p.Tickets, p.TicketsDocID = tickets.yaml, tickets.id
			return nil
		})
		if err != nil {
			return err
		}
		if hide != "" {
			if err := hideDoc(ctx, tx, hide); err != nil {
				return err
			}
		}
		if cur.Stage == store.StageFiling {
			if err := toStage(ctx, tx, t.ID, store.StageSlicing); err != nil {
				return err
			}
		}
		return tx.RecordReady(ctx, t.ID, store.Ready{Stage: string(c.Stage), Summary: c.Summary, RequestID: id})
	})
	if err != nil {
		tickets.remove()
		return "", false, err
	}
	slog.Info("the plan's agent raised its card", "task", t.ID, "stage", c.Stage, "request", id)
	return id, false, nil
}

// checkAnswers holds a revision's --answers to suggestions still waiting,
// so a suggestion that arrived after the planner drafted the revision waits
// for the next card instead of being decided unseen.
func (s *Service) checkAnswers(ctx context.Context, t store.Task, c ReadyCall) error {
	if len(c.Answers) == 0 {
		return nil
	}
	if c.Stage != request.StageRevision {
		return validate.Errorf("--answers is for a revision")
	}
	p, err := s.store.GetPlan(ctx, t.ID)
	if err != nil {
		return err
	}
	for _, id := range c.Answers {
		i := slices.IndexFunc(p.Suggestions, func(sg store.PlanSuggestion) bool { return sg.ID == id })
		if i < 0 || p.Suggestions[i].Decided {
			return validate.Errorf("%s is not a suggestion waiting on %s; hopper plan suggestions lists them", id, t.Ticket)
		}
	}
	return nil
}

func planCardNote(stage request.ReadyStage, tickets *ticketsDoc) string {
	switch {
	case stage == request.StageRevision && tickets != nil:
		return "Revision sent to Ben, with " + plural(tickets.count, "1 ticket", "tickets")
	case stage == request.StageRevision:
		return "Revision sent to Ben"
	case tickets == nil:
		return "Plan doc sent to Ben"
	}
	return plural(tickets.count, "1 ticket", "tickets") + " sent to Ben"
}

// planCardItems are what a plan's card shows: the plan doc for slicing, the
// tickets for filing, and for a revision the plan doc's new version and the
// tickets, if it files or changes any. tickets is the doc written for them.
func (s *Service) planCardItems(ctx context.Context, t store.Task, c ReadyCall) (items []request.Item, tickets *ticketsDoc, err error) {
	if c.Stage == request.StageFiling && c.DocID != "" {
		return nil, nil, validate.Errorf("hopper ready filing takes the tickets file (-f), not a doc")
	}
	if c.Stage == request.StageSlicing && strings.TrimSpace(c.Tickets) != "" {
		return nil, nil, validate.Errorf("hopper ready slicing takes the plan doc (--doc); the tickets come with hopper ready filing")
	}
	if c.Stage != request.StageFiling {
		item, err := s.planDocItem(ctx, t, c.DocID)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, item)
	}
	if c.Stage == request.StageFiling || strings.TrimSpace(c.Tickets) != "" {
		if c.Stage == request.StageRevision {
			if err := s.sameTicketsName(ctx, t, c.Tickets); err != nil {
				return nil, nil, err
			}
		}
		if tickets, err = s.writeTicketsDoc(t, c.Tickets); err != nil {
			return nil, nil, err
		}
		items = append(items, request.Item{Kind: request.ItemDoc, Title: tickets.title, DocID: tickets.id})
	}
	return items, tickets, nil
}

// sameTicketsName holds a revision's tickets to the plan's name, which is
// how filing finds the tickets the plan filed before.
func (s *Service) sameTicketsName(ctx context.Context, t store.Task, yaml string) error {
	p, err := s.store.GetPlan(ctx, t.ID)
	if err != nil || p.Tickets == "" {
		return err
	}
	was, err := plan.Parse([]byte(p.Tickets))
	if err != nil {
		return nil
	}
	now, err := plan.Parse([]byte(yaml))
	if err != nil {
		return validate.Errorf("%s", err)
	}
	if now.Name != was.Name {
		return validate.Errorf("the tickets file is named %q, but the plan's tickets were filed as %q; keep the name, so filing finds them", now.Name, was.Name)
	}
	return nil
}

// planDocItem is the card's item for the plan doc: a markdown doc the plan
// showed.
func (s *Service) planDocItem(ctx context.Context, t store.Task, docID string) (request.Item, error) {
	docID = strings.TrimSpace(docID)
	if docID == "" {
		return request.Item{}, validate.Errorf("hopper ready slicing needs the plan doc: hopper show it, then pass --doc <doc-id>")
	}
	doc, err := s.store.GetDoc(ctx, docID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && doc.TaskID != t.ID) {
		return request.Item{}, validate.Errorf("%s is not a doc of %s; hopper show the plan doc first", docID, t.ID)
	}
	if err != nil {
		return request.Item{}, err
	}
	if doc.Kind != store.DocMarkdown {
		return request.Item{}, validate.Errorf("%s is a %s, not the plan doc", docID, doc.Kind)
	}
	return request.Item{Kind: request.ItemDoc, Title: request.ItemTitleWithin(doc.Title), DocID: doc.ID}, nil
}

func hideDoc(ctx context.Context, tx store.Tx, docID string) error {
	_, err := tx.SetDocHidden(ctx, docID, true)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

// ticketsDoc is a plan's tickets file, checked, and the markdown doc that
// shows them to Ben, written to the docs directory before its row exists.
type ticketsDoc struct {
	id, path, title, yaml string
	count                 int
}

func (d *ticketsDoc) remove() {
	if d == nil {
		return
	}
	if err := os.Remove(d.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("remove an unused tickets doc", "path", d.path, "err", err)
	}
}

// writeTicketsDoc checks the tickets file as filing will (the plan's ticket
// as its parent, and every repo the daemon's), and writes the doc Ben reads
// it in.
func (s *Service) writeTicketsDoc(t store.Task, yaml string) (*ticketsDoc, error) {
	if strings.TrimSpace(yaml) == "" {
		return nil, validate.Errorf("hopper ready filing needs the tickets file: -f <file>")
	}
	f, err := plan.Parse([]byte(yaml))
	if err != nil {
		return nil, validate.Errorf("%s", err)
	}
	if f.Parent != "" && !strings.EqualFold(strings.TrimSpace(f.Parent), t.Ticket) {
		return nil, validate.Errorf("the tickets file names parent %s, but this plan's tickets go under its own ticket, %s; leave parent out", f.Parent, t.Ticket)
	}
	f.Parent = t.Ticket
	order, err := f.Check()
	if err != nil {
		return nil, validate.Errorf("%s", err)
	}
	cfg := s.config()
	for _, tk := range order {
		if _, err := planRepo(cfg, tk.Repo, f.Repo); err != nil {
			return nil, fmt.Errorf("ticket %s: %w", tk.ID, err)
		}
	}
	if s.docsDir == "" {
		return nil, errors.New("this daemon keeps no docs")
	}
	dir := filepath.Join(s.docsDir, t.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("make %s: %w", dir, err)
	}
	d := &ticketsDoc{id: store.NewDocID(), yaml: yaml, count: len(order), title: request.ItemTitleWithin(fmt.Sprintf("Tickets: %s (%d)", f.Name, len(order)))}
	d.path = filepath.Join(dir, d.id+".md")
	if err := writeFileAtomic(d.path, []byte(ticketsMarkdown(f, order))); err != nil {
		return nil, err
	}
	return d, nil
}

// ticketsMarkdown is the tickets as Ben reads them on the filing card, in
// the order they are filed, each with what filing puts in Linear.
func ticketsMarkdown(f plan.File, order []plan.Ticket) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Tickets: %s\n\nFiled under %s, blockers first.\n\n", f.Name, f.Parent)
	for i, t := range order {
		fmt.Fprintf(&b, "## %d. %s\n\n", i+1, strings.TrimSpace(t.Title))
		facts := []string{"`" + t.ID + "`"}
		if repo := cmp.Or(t.Repo, f.Repo); repo != "" {
			facts = append(facts, "repo "+repo)
		}
		if len(t.BlockedBy) > 0 {
			facts = append(facts, "blocked by "+strings.Join(t.BlockedBy, ", "))
		}
		if t.Hold {
			facts = append(facts, "held in Backlog")
		}
		if t.Look {
			facts = append(facts, "you look before it ships")
		}
		b.WriteString(strings.Join(facts, " · ") + "\n\n")
		body := f.Body(t)
		if i := strings.LastIndex(body, "---\n"); i >= 0 {
			body = body[:i]
		}
		b.WriteString(strings.ReplaceAll(strings.TrimSpace(body), "\n## ", "\n### ") + "\n\n")
	}
	return b.String()
}

// cancelPlanFilingCards cancels the question a failed filing raised: new
// tickets replace it.
func cancelPlanFilingCards(ctx context.Context, tx store.Tx, taskID string) error {
	open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestQuestion})
	if err != nil {
		return err
	}
	for _, r := range open {
		var q request.Question
		if json.Unmarshal(r.Payload, &q) != nil || q.Action != request.ActionPlanFiling {
			continue
		}
		if _, err := tx.UpdateRequest(ctx, r.ID, store.EventRequestCancelled, func(r *store.Request) error {
			r.State = store.RequestCancelled
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// answerPlanApproval is Ben approving a plan's card: the plan moves to the
// stage the card is for, its agent hears what to do next, and the plans loop
// files the tickets of a plan now in filing.
func (s *Service) answerPlanApproval(ctx context.Context, id string, rv request.Review, a request.Answer) (*store.Request, error) {
	answer, err := json.Marshal(a)
	if err != nil {
		return nil, fmt.Errorf("encode answer: %w", err)
	}
	next, note := store.StageSlicing, "Ben approved the plan"
	switch {
	case rv.Stage == request.StageFiling:
		next, note = store.StageFiling, "Ben approved the tickets; filing them"
	case rv.Stage == request.StageRevision && len(rv.Items) > 1:
		next, note = store.StageFiling, "Ben approved the revision; filing its tickets: "+rv.Summary
	case rv.Stage == request.StageRevision:
		next, note = store.StageImplementing, "Ben approved the revision: "+rv.Summary
	}
	var answered *store.Request
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		req, err := tx.GetRequest(ctx, id)
		if err != nil {
			return err
		}
		if req.State != store.RequestOpen {
			return validate.Errorf("%s is already %s", id, req.State)
		}
		t, err := tx.GetTask(ctx, req.TaskID)
		if err != nil {
			return err
		}
		if !slices.Contains(planReadyFrom[rv.Stage], t.Stage) || !t.ClosedAt.IsZero() {
			return validate.Errorf("%s is in stage %s now; this card no longer applies", t.ID, t.Stage)
		}
		if next != t.Stage {
			if err := toStage(ctx, tx, t.ID, next); err != nil {
				return err
			}
		}
		var decided []string
		p, err := tx.UpdatePlan(ctx, t.ID, note, func(p *store.Plan) error {
			p.FilingError = ""
			if rv.Stage == request.StageRevision {
				p.DocID = rv.Items[0].DocID
				p.RetroAsked = p.RetroAsked && next != store.StageFiling
				for i := range p.Suggestions {
					if p.Suggestions[i].RequestID == id {
						p.Suggestions[i].Decided, p.Suggestions[i].DecidedBy, p.Suggestions[i].DecidedAt = true, decidedByBen, s.now()
						decided = append(decided, p.Suggestions[i].ID)
					}
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if err := noteVerdicts(ctx, tx, t.ID, p, decided, decidedByBen); err != nil {
			return err
		}
		if next == store.StageFiling {
			if _, err := tx.DropPending(ctx, t.ID, store.SessionRoleMain, "the revision files more tickets", MessagePlanRetro); err != nil {
				return err
			}
		}
		body := planApproved(t.Ticket)
		switch {
		case rv.Stage == request.StageRevision:
			body = planRevisionApproved(t.Ticket, next == store.StageFiling)
		case next == store.StageFiling:
			body = planFilingApproved(t.Ticket)
		}
		if err := s.Queue(ctx, tx, store.Message{TaskID: t.ID, Role: store.SessionRoleMain, Kind: MessageBenChose, Body: body}); err != nil {
			return err
		}
		now := s.now()
		answered, err = tx.UpdateRequest(ctx, id, store.EventRequestAnswered, func(r *store.Request) error {
			r.State, r.Answer, r.AnsweredAt = store.RequestAnswered, answer, now
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.Info("Ben approved a plan's card", "task", answered.TaskID, "stage", next)
	s.WakePlans()
	return answered, nil
}

func (s *Service) isFiling(taskID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.filing[taskID]
}

func (s *Service) setFiling(taskID string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on {
		s.filing[taskID] = true
	} else {
		delete(s.filing, taskID)
	}
}

// maybeFilePlan files the tickets Ben approved, under the plan's ticket, as
// hopper plan file does. Filed, the plan moves to implementing; a failure
// stays in filing with the error, and asks Ben whether to file again or send
// the plan back to slicing.
func (s *Service) maybeFilePlan(ctx context.Context, t store.Task) error {
	tickets, claimed, err := s.claimFiling(ctx, t.ID)
	if err != nil || !claimed {
		return err
	}
	defer s.setFiling(t.ID, false)
	f, err := plan.Parse([]byte(tickets))
	var filed *FiledPlan
	if err == nil {
		f.Parent = t.Ticket
		filed, err = s.FilePlan(ctx, PlanFiling{File: f, ByPlan: true, OwnerID: t.ID})
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return s.planFilingFailed(ctx, t, f, err, filed)
	}
	return s.planFiled(ctx, t, f, filed)
}

// claimFiling marks the plan as filing and reads the tickets Ben approved,
// in one transaction, so a replacement card, which checks the mark in its
// own, either lands first and takes the plan out of filing or is refused.
func (s *Service) claimFiling(ctx context.Context, taskID string) (tickets string, claimed bool, err error) {
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		cur, err := tx.GetTask(ctx, taskID)
		if err != nil || cur.Stage != store.StageFiling || !cur.ClosedAt.IsZero() {
			return err
		}
		p, err := tx.GetPlan(ctx, taskID)
		if err != nil || p.FilingError != "" {
			return err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.filing[taskID] {
			return nil
		}
		s.filing[taskID] = true
		tickets, claimed = p.Tickets, true
		return nil
	})
	if err != nil && claimed {
		s.setFiling(taskID, false)
		claimed = false
	}
	return tickets, claimed, err
}

func (s *Service) planFiled(ctx context.Context, t store.Task, f plan.File, filed *FiledPlan) error {
	tickets := planTickets(f, filed)
	names := make([]string, 0, len(tickets))
	for _, ft := range tickets {
		names = append(names, ft.Identifier)
	}
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		note := fmt.Sprintf("Filed %s under %s: %s", plural(len(tickets), "1 ticket", "tickets"), t.Ticket, strings.Join(names, ", "))
		if _, err := tx.UpdatePlan(ctx, t.ID, note, func(p *store.Plan) error {
			p.Filed, p.FilingError = mergeTickets(p.Filed, tickets), ""
			return nil
		}); err != nil {
			return err
		}
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil || cur.Stage != store.StageFiling {
			return err
		}
		if err := toStage(ctx, tx, t.ID, store.StageImplementing); err != nil {
			return err
		}
		return s.Queue(ctx, tx, store.Message{TaskID: t.ID, Role: store.SessionRoleMain, Kind: MessageBenChose, Body: planFiled(t.Ticket, names)})
	})
	if err != nil {
		return fmt.Errorf("record the filed tickets: %w", err)
	}
	slog.Info("filed a plan's tickets", "task", t.ID, "ticket", t.Ticket, "tickets", len(tickets))
	return nil
}

// planTickets are the tickets filing left in Linear, a failed filing's
// too, as the plan keeps them.
func planTickets(f plan.File, filed *FiledPlan) []store.PlanTicket {
	if filed == nil {
		return nil
	}
	held := map[string]bool{}
	for _, tk := range f.Tickets {
		held[tk.ID] = tk.Hold
	}
	var tickets []store.PlanTicket
	for _, ft := range filed.Tickets {
		if ft.Identifier != "" {
			tickets = append(tickets, store.PlanTicket{
				ID: ft.ID, Identifier: ft.Identifier, Title: ft.Title, Repo: ft.Repo, URL: ft.URL, BlockedBy: ft.BlockedBy, Hold: held[ft.ID], StartAfter: ft.StartAfter,
			})
		}
	}
	return tickets
}

// mergeTickets is the plan's tickets with those of a filing: a ticket filed
// again replaces its row, and one a revision left out stays, since it is
// still under the plan's ticket in Linear.
func mergeTickets(have, filed []store.PlanTicket) []store.PlanTicket {
	out := slices.Clone(have)
	for _, ft := range filed {
		if i := slices.IndexFunc(out, func(h store.PlanTicket) bool { return h.Identifier == ft.Identifier }); i >= 0 {
			out[i] = ft
		} else {
			out = append(out, ft)
		}
	}
	return out
}

func (s *Service) planFilingFailed(ctx context.Context, t store.Task, f plan.File, cause error, filed *FiledPlan) error {
	slog.Warn("filing a plan's tickets failed", "task", t.ID, "ticket", t.Ticket, "err", cause)
	q := request.Question{
		Text:    request.QuestionWithin(fmt.Sprintf("Filing the tickets under %s failed: %s", t.Ticket, cause)),
		Options: []string{"File again", "Back to slicing"},
		Context: "File again tries the same tickets again, finding the ones already filed. Back to slicing sends the error to the plan's agent to fix the tickets.",
		Action:  request.ActionPlanFiling,
	}
	if err := q.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(&q)
	if err != nil {
		return fmt.Errorf("encode question: %w", err)
	}
	return s.store.InTx(ctx, func(tx store.Tx) error {
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil || cur.Stage != store.StageFiling {
			return err
		}
		if _, err := tx.UpdatePlan(ctx, t.ID, "Filing failed: "+cause.Error(), func(p *store.Plan) error {
			p.FilingError = cause.Error()
			p.Filed = mergeTickets(p.Filed, planTickets(f, filed))
			return nil
		}); err != nil {
			return err
		}
		if err := cancelPlanFilingCards(ctx, tx, t.ID); err != nil {
			return err
		}
		_, err = tx.CreateRequest(ctx, store.Request{TaskID: t.ID, Type: store.RequestQuestion, Payload: payload, RaisedBy: store.RaisedByDaemon})
		return err
	})
}

// answerPlanFiling files the tickets again, or sends the plan back to
// slicing with the error for its agent. A plan that left filing meanwhile is
// left alone.
func (s *Service) answerPlanFiling(ctx context.Context, taskID string, option int) error {
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		t, err := tx.GetTask(ctx, taskID)
		if err != nil || t.Stage != store.StageFiling {
			return err
		}
		p, err := tx.GetPlan(ctx, taskID)
		if err != nil {
			return err
		}
		cause := p.FilingError
		note := "Ben asked to file again"
		if option == optionBackToSlicing {
			note = "Ben sent the plan back to slicing"
		}
		if _, err := tx.UpdatePlan(ctx, taskID, note, func(p *store.Plan) error {
			p.FilingError = ""
			return nil
		}); err != nil {
			return err
		}
		if option != optionBackToSlicing {
			return nil
		}
		if err := toStage(ctx, tx, taskID, store.StageSlicing); err != nil {
			return err
		}
		return s.Queue(ctx, tx, store.Message{TaskID: taskID, Role: store.SessionRoleMain, Kind: MessageBenChose, Body: planFilingFailed(t.Ticket, cause)})
	})
	if err != nil {
		return err
	}
	s.WakePlans()
	return nil
}

// planTicketsState splits the tickets under the plan into those still open
// and those that ended, done or dropped: every child task by its step, and
// each recorded ticket with no task by its state in Linear.
func (s *Service) planTicketsState(ctx context.Context, t store.Task, p *store.Plan) (open, ended []string, err error) {
	children, err := s.planChildren(ctx, t)
	if err != nil {
		return nil, nil, err
	}
	finished := map[string]bool{}
	for _, ft := range p.Filed {
		finished[ft.Identifier] = ft.Finished != ""
	}
	for _, c := range children {
		id := cmp.Or(c.task.Ticket, c.task.ID)
		if c.step == task.StepDone {
			ended = append(ended, id)
		} else {
			open = append(open, id)
		}
	}
	for _, ft := range p.Filed {
		if slices.Contains(open, ft.Identifier) || slices.Contains(ended, ft.Identifier) {
			continue
		}
		if finished[ft.Identifier] {
			ended = append(ended, ft.Identifier)
		} else {
			open = append(open, ft.Identifier)
		}
	}
	return open, ended, nil
}

// recordChildren keeps what Linear has under the plan's ticket: which of
// its tickets are finished there, and any child it did not know of, so the
// page and the done check see the same tickets.
func (s *Service) recordChildren(ctx context.Context, taskID string, p *store.Plan, children []linear.Child) (*store.Plan, error) {
	want := slices.Clone(p.Filed)
	for _, c := range children {
		i := slices.IndexFunc(want, func(ft store.PlanTicket) bool { return ft.Identifier == c.Identifier })
		if i < 0 {
			want = append(want, store.PlanTicket{Identifier: c.Identifier, Title: c.Title})
			i = len(want) - 1
		}
		want[i].Finished = finishedType(c.StateType)
	}
	if slices.EqualFunc(want, p.Filed, func(a, b store.PlanTicket) bool {
		return a.Identifier == b.Identifier && a.Finished == b.Finished
	}) {
		return p, nil
	}
	return s.store.UpdatePlan(ctx, taskID, "", func(p *store.Plan) error {
		p.Filed = want
		return nil
	})
}

func finishedType(stateType string) string {
	if stateType == "completed" || stateType == "canceled" {
		return stateType
	}
	return ""
}

// childrenInLinear is every ticket under the plan's ticket in Linear. read
// is false when Linear was read too recently to read again.
func (s *Service) childrenInLinear(ctx context.Context, t store.Task) (children []linear.Child, read bool, err error) {
	if s.linear == nil || !s.planLinearDue(t.ID) {
		return nil, false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, linearCallTimeout)
	defer cancel()
	children, err = s.linear.AllChildren(ctx, t.Ticket)
	if err != nil {
		return nil, false, fmt.Errorf("read the tickets under %s: %w", t.Ticket, err)
	}
	return children, true, nil
}

func (s *Service) planLinearDue(taskID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if last, ok := s.planRead[taskID]; ok && s.now().Before(last.Add(s.config().Linear.Poll)) {
		return false
	}
	s.planRead[taskID] = s.now()
	return true
}

// PlanView is what the page shows of a plan: what Ben asked, its plan doc
// and tickets doc, why its last filing failed, its changelog, and every
// ticket under it with its task.
type PlanView struct {
	Prompt       string             `json:"prompt"`
	DocID        string             `json:"doc_id,omitempty"`
	TicketsDocID string             `json:"tickets_doc_id,omitempty"`
	FilingError  string             `json:"filing_error,omitempty"`
	Filing       bool               `json:"filing,omitempty"`
	Auto         bool               `json:"auto"`
	Changes      []store.PlanChange `json:"changes"`
	Tickets      []PlanTicketView   `json:"tickets"`
	// Suggestions are what the plan's tickets proposed, newest first.
	Suggestions []store.PlanSuggestion `json:"suggestions"`
	RetroDocID  string                 `json:"retro_doc_id,omitempty"`
	// Decided is what hopper decided for Ben on the plan, newest first.
	Decided []Decided `json:"decided"`
	// Steps counts the tickets at each step, in step order.
	Steps []StepCount `json:"steps"`
	// LookedSeq is the last snapshot the plan page showed Ben, and LookedAt
	// when; Recent is what happened to the tickets in the last two weeks,
	// newest first, which the page shows from after LookedSeq.
	LookedSeq int64       `json:"looked_seq"`
	LookedAt  time.Time   `json:"looked_at,omitzero"`
	Recent    []PlanEvent `json:"recent"`
}

// StepCount is how many of a plan's tickets are at Step.
type StepCount struct {
	Step  task.Step `json:"step"`
	Count int       `json:"count"`
}

// PlanTicketView is a ticket under the plan: one it filed, or one filed
// under its ticket some other way. Its task, once ingest has made one, says
// where the work is. Blocks are the plan's tickets it blocks.
type PlanTicketView struct {
	ID         string   `json:"id,omitempty"`
	Identifier string   `json:"identifier"`
	Title      string   `json:"title"`
	URL        string   `json:"url,omitempty"`
	Repo       string   `json:"repo,omitempty"`
	Hold       bool     `json:"hold,omitempty"`
	BlockedBy  []string `json:"blocked_by"`
	Blocks     []string `json:"blocks"`
	TaskID     string   `json:"task_id,omitempty"`
	Stage      string   `json:"stage,omitempty"`
	PRURL      string   `json:"pr_url,omitempty"`
	PRNumber   int      `json:"pr_number,omitempty"`
	PRState    string   `json:"pr_state,omitempty"`
	LandedSHA  string   `json:"landed_sha,omitempty"`
	Closed     bool     `json:"closed,omitempty"`
	Finished   string   `json:"finished,omitempty"`
	// PauseReason is set while the ticket's task is paused.
	PauseReason string `json:"pause_reason,omitempty"`
	// Step is its task's step; a ticket with no task is todo, or done once
	// Linear has it finished.
	Step task.Step `json:"step"`
	// PendingChecks are when its task's later checks come due, soonest
	// first: those waiting with a time, which the plan does not wait for.
	PendingChecks []time.Time `json:"pending_checks,omitempty"`
	// Plan says its task is a plan filed under this plan's ticket: a
	// sub-plan, with its own page and cards.
	Plan bool `json:"plan,omitempty"`
	// CheckStates are its task's checks' states, oldest first, without the
	// cancelled ones; kept once the ticket is closed.
	CheckStates []checks.State `json:"check_states,omitempty"`
}

// PlanView reads the plan's row, its changelog and the tasks under its
// ticket.
func (s *Service) PlanView(ctx context.Context, t store.Task) (*PlanView, error) {
	p, err := s.store.GetPlan(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	changes, err := s.store.ListPlanChanges(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	v := &PlanView{
		Prompt: p.Prompt, DocID: p.DocID, TicketsDocID: p.TicketsDocID, FilingError: p.FilingError, Filing: s.isFiling(t.ID), Auto: p.Auto, Changes: changes,
		Suggestions: newestFirst(p.Suggestions), RetroDocID: p.RetroDocID,
	}
	children, err := s.planChildren(ctx, t)
	if err != nil {
		return nil, err
	}
	if v.Decided, err = s.decidedFor(ctx, t, children, time.Time{}); err != nil {
		return nil, err
	}
	v.Tickets = planTicketsOf(*p, children)
	v.Steps = stepCounts(v.Tickets)
	v.LookedSeq, v.LookedAt = p.LookedSeq, p.LookedAt
	if v.Recent, err = s.planRecent(ctx, v.Tickets); err != nil {
		return nil, err
	}
	return v, nil
}

type planChild struct {
	task          store.Task
	pr            *store.PR
	step          task.Step
	blockedBy     []string
	pendingChecks []time.Time
	// checkStates are its checks' states, oldest first, cancelled ones left
	// out: what the board and list say of its checks, closed or not.
	checkStates []checks.State
}

// stepCounts counts tickets by step, in step order, leaving out steps no
// ticket is at.
func stepCounts(tickets []PlanTicketView) []StepCount {
	counts := []StepCount{}
	for _, st := range task.Steps {
		n := 0
		for _, tv := range tickets {
			if tv.Step == st {
				n++
			}
		}
		if n > 0 {
			counts = append(counts, StepCount{Step: st, Count: n})
		}
	}
	return counts
}

// planTicketsOf is every ticket under plan p, as both its page and home count
// them: the tickets it filed, in its order, then the tasks under its ticket
// it didn't file. A filed ticket with no task yet is todo, or done once
// Linear has it finished.
func planTicketsOf(p store.Plan, children []planChild) []PlanTicketView {
	tickets := []PlanTicketView{}
	for _, ft := range p.Filed {
		tickets = append(tickets, PlanTicketView{ID: ft.ID, Identifier: ft.Identifier, Title: ft.Title, URL: ft.URL, Repo: ft.Repo, Hold: ft.Hold, BlockedBy: nonNilStrings(ft.BlockedBy), Finished: ft.Finished})
	}
	for _, c := range children {
		i := slices.IndexFunc(tickets, func(tv PlanTicketView) bool { return tv.Identifier == c.task.Ticket })
		if i < 0 {
			tickets = append(tickets, PlanTicketView{Identifier: c.task.Ticket, Title: c.task.Title, Repo: c.task.Repo, BlockedBy: nonNilStrings(c.blockedBy)})
			i = len(tickets) - 1
		}
		tv := &tickets[i]
		tv.TaskID, tv.Stage, tv.PRURL, tv.LandedSHA, tv.Closed = c.task.ID, string(c.task.Stage), c.task.PRURL, c.task.LandedSHA, !c.task.ClosedAt.IsZero()
		tv.PauseReason, tv.Step, tv.PendingChecks = c.task.PauseReason, c.step, c.pendingChecks
		tv.Plan = c.task.Kind == store.TaskKindPlan
		tv.CheckStates = c.checkStates
		if c.pr != nil {
			tv.PRURL, tv.PRNumber, tv.PRState = c.pr.URL, c.pr.Number, string(c.pr.State)
		}
		if tv.Title == "" {
			tv.Title = c.task.Title
		}
	}
	for i := range tickets {
		if tickets[i].TaskID == "" {
			tickets[i].Step = task.StepTodo
			if tickets[i].Finished != "" {
				tickets[i].Step = task.StepDone
			}
		}
		tickets[i].Blocks = []string{}
		for _, other := range tickets {
			if slices.Contains(other.BlockedBy, tickets[i].Identifier) {
				tickets[i].Blocks = append(tickets[i].Blocks, other.Identifier)
			}
		}
	}
	return tickets
}

// planChildren are the tasks under the plan's ticket, closed ones too, with
// their PRs and what a queued one still waits on.
func (s *Service) planChildren(ctx context.Context, t store.Task) ([]planChild, error) {
	in, err := s.readPlanInputs(ctx)
	if err != nil {
		return nil, err
	}
	return in.childrenOf(t), nil
}

// planInputs is what a plan's children are cut from, read once for every
// plan the view lists.
type planInputs struct {
	parents []store.Parent
	tasks   []store.Task
	prs     map[string]store.PR
	deploys []store.Deploy
	open    []store.Check
	// all are every check, resolved ones too, for each ticket's summary.
	all      []store.Check
	blockers map[string][]string
}

func (s *Service) readPlanInputs(ctx context.Context) (planInputs, error) {
	var in planInputs
	var err error
	if in.parents, err = s.store.ListParents(ctx, store.ParentFilter{IncludeUntracked: true}); err != nil {
		return in, err
	}
	if in.tasks, in.prs, err = s.store.ListTasksWithPRs(ctx, store.TaskFilter{IncludeClosed: true}); err != nil {
		return in, err
	}
	if in.deploys, err = s.store.ListDeploys(ctx, ""); err != nil {
		return in, err
	}
	if in.all, err = s.store.ListChecks(ctx, store.CheckFilter{}); err != nil {
		return in, err
	}
	for _, c := range in.all {
		if slices.Contains(unresolvedChecks, c.State) {
			in.open = append(in.open, c)
		}
	}
	waits, err := s.store.ListWaits(ctx, store.WaitFilter{Kind: store.WaitBlockedBy})
	if err != nil {
		return in, err
	}
	in.blockers = map[string][]string{}
	for _, w := range waits {
		if w.Key != blockersUnknown {
			in.blockers[w.TaskID] = append(in.blockers[w.TaskID], w.Key)
		}
	}
	return in, nil
}

// parentOf is the parent its tickets are filed under: the issue of plan t's
// own ticket, or "" when there is none.
func (in planInputs) parentOf(t store.Task) string {
	i := slices.IndexFunc(in.parents, func(p store.Parent) bool { return p.Kind == store.ParentIssue && p.Ticket == t.Ticket })
	if i < 0 || t.Ticket == "" {
		return ""
	}
	return in.parents[i].ID
}

// childrenOf cuts plan t's children from what in read.
func (in planInputs) childrenOf(t store.Task) []planChild {
	parentID := in.parentOf(t)
	if parentID == "" {
		return nil
	}
	var children []planChild
	for _, tk := range in.tasks {
		if tk.ParentID != parentID || tk.ID == t.ID {
			continue
		}
		own := checksOf(in.open, tk.ID)
		c := planChild{task: tk, step: stepOf(tk, in.deploys, own), pendingChecks: pendingChecks(own), blockedBy: in.blockers[tk.ID], checkStates: checkStates(checksOf(in.all, tk.ID))}
		if p, ok := in.prs[tk.ID]; ok {
			c.pr = &p
		}
		children = append(children, c)
	}
	return children
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func newestFirst(sgs []store.PlanSuggestion) []store.PlanSuggestion {
	out := slices.Clone(sgs)
	slices.Reverse(out)
	return nonNil(out)
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// checkStates are the states of cs, cancelled ones left out.
func checkStates(cs []store.Check) []checks.State {
	var out []checks.State
	for _, c := range cs {
		if c.State != checks.Cancelled {
			out = append(out, c.State)
		}
	}
	return out
}
