package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// The deploy watcher (design T-3, T-3a): in a repo with prod_deploy_comment,
// a merged PR's shipping ends on the deploy bot's prod-live comments on its
// ticket, once every service they name is deployed.

const (
	// prodLivePoll is how often the watcher reads the tickets' comments.
	prodLivePoll = 5 * time.Minute
	// prodLiveWait is how long a merge waits for a full deploy before Ben
	// is asked, and again after each Keep waiting.
	prodLiveWait = 3 * 24 * time.Hour
	// deployBotUser is the Linear user column's deploy workflow comments as
	// (an OAuth app's user, named Deploy Bot): its ID, not its name, which
	// anyone can take.
	deployBotUser = "d2f71408-f94c-4f33-bcf0-85435b519893"
	// prodLiveNoDeploy is the note of a merge Ben recorded as the deploy.
	prodLiveNoDeploy = "no full prod-live comment"
)

// The 3-day card's options, 1-based.
const (
	optionKeepWaiting = 1
	optionRecordMerge = 2
)

// botKind is which of the deploy bot's comments one is.
type botKind string

const (
	botDeploy   botKind = "deploy"
	botRollback botKind = "rollback"
)

// botComment is what one of the deploy bot's comments says. Commit is the
// full SHA deployed, or rolled back to; PRs are the URLs it lists.
type botComment struct {
	Kind     botKind
	Deployed []string
	Failed   []string
	Unknown  []string
	Commit   string
	PRs      []string
}

var (
	botField    = regexp.MustCompile(`^(?::[a-z_]+: )?\*\*([^*]+):\*\*\s*(.*)$`)
	botService  = regexp.MustCompile("`([^`]+)`")
	botServices = regexp.MustCompile("^`[^`]+`(, `[^`]+`)*$")
	botCommit   = regexp.MustCompile(`\(https://github\.com/[^)\s]+/commit/([0-9a-f]{40})\)`)
	botPR       = regexp.MustCompile(`^- \[#\d+\]\((https://github\.com/[^)\s]+/pull/\d+)\)`)
)

// parseBotComment reads a comment column's post-linear-updates job renders
// (post_deploy_linear_comments.py, render_comment). It is false for any
// other comment, for one missing the header, the deployed services or the
// commit, and for one with a services line it cannot read whole: a format
// change falls to the 3-day card, never to a false deploy.
func parseBotComment(body string) (botComment, bool) {
	var c botComment
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(body), "\r\n", "\n"), "\n")
	switch strings.TrimSpace(lines[0]) {
	case "**Deployed to production live**":
		c.Kind = botDeploy
	case ":warning: **Rolled back in production live**":
		c.Kind = botRollback
	default:
		return botComment{}, false
	}
	commitField, prsField := "Commit", "PRs"
	if c.Kind == botRollback {
		commitField, prsField = "Rolling back to", "PRs being rolled back"
	}
	inPRs := false
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if m := botPR.FindStringSubmatch(line); m != nil {
			if inPRs {
				c.PRs = append(c.PRs, m[1])
			}
			continue
		}
		m := botField.FindStringSubmatch(line)
		if m == nil {
			if strings.Contains(strings.ToLower(line), "services") {
				return botComment{}, false
			}
			continue
		}
		inPRs = false
		var list *[]string
		switch m[1] {
		case "Services deployed":
			list = &c.Deployed
		case "Services failed":
			list = &c.Failed
		case "Services with unknown status":
			list = &c.Unknown
		case commitField:
			if sha := botCommit.FindStringSubmatch(m[2]); sha != nil {
				c.Commit = sha[1]
			}
		case prsField:
			inPRs = true
		default:
			if strings.Contains(strings.ToLower(m[1]), "services") {
				return botComment{}, false
			}
		}
		if list != nil {
			names, ok := services(m[2])
			if !ok || *list != nil {
				return botComment{}, false
			}
			*list = names
		}
	}
	if len(c.Deployed) == 0 || c.Commit == "" {
		return botComment{}, false
	}
	return c, true
}

// services reads a list of service names in backticks, and is false for
// anything else.
func services(s string) ([]string, bool) {
	s = strings.TrimSpace(s)
	if !botServices.MatchString(s) {
		return nil, false
	}
	var out []string
	for _, m := range botService.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out, true
}

// listsPR reports whether c lists the PR at url.
func (c botComment) listsPR(url string) bool {
	want, ok := pr.ParseURL(url)
	if !ok {
		return false
	}
	for _, u := range c.PRs {
		if got, ok := pr.ParseURL(u); ok && got == want {
			return true
		}
	}
	return false
}

// botPost is one of the deploy bot's comments on a ticket, read.
type botPost struct {
	botComment
	URL       string
	CreatedAt time.Time
}

// serviceOutcome is where one service stands with the change.
type serviceOutcome string

const (
	outcomeDeployed   serviceOutcome = "deployed"
	outcomeFailed     serviceOutcome = "failed"
	outcomeUnknown    serviceOutcome = "unknown"
	outcomeRolledBack serviceOutcome = "rolled back"
)

// prodLive is what a ticket's bot comments add up to: each service's latest
// outcome, the comments that counted, and the one that completed a full
// deploy, if one did.
type prodLive struct {
	order     []string
	services  map[string]serviceOutcome
	counted   []botPost
	completed *botPost
}

// tallyProdLive applies posts, oldest first, to a merged PR at prURL.
// contains says, for each commit the posts name, whether it contains the
// merge. A deploy counts only when it lists the PR and its commit contains
// the merge. A rollback counts whatever it lists: its services are rolled
// back unless what they go back to still contains the merge. The deploy is
// complete at the post from which every service any post names stays
// deployed.
func tallyProdLive(posts []botPost, prURL string, contains map[string]bool) prodLive {
	p := prodLive{services: map[string]serviceOutcome{}}
	var states []map[string]serviceOutcome
	for _, post := range posts {
		if !p.apply(post, prURL, contains) {
			continue
		}
		p.counted = append(p.counted, post)
		states = append(states, maps.Clone(p.services))
	}
	if !p.full() {
		return p
	}
	for i := len(states) - 1; i >= 0; i-- {
		if !allDeployed(states[i], p.order) {
			break
		}
		p.completed = &p.counted[i]
	}
	return p
}

// apply sets the outcomes post gives, and reports whether it counted.
func (p *prodLive) apply(post botPost, prURL string, contains map[string]bool) bool {
	set := func(names []string, o serviceOutcome) {
		for _, n := range names {
			if _, ok := p.services[n]; !ok {
				p.order = append(p.order, n)
			}
			p.services[n] = o
		}
	}
	switch post.Kind {
	case botDeploy:
		if !post.listsPR(prURL) || !contains[post.Commit] {
			return false
		}
		set(post.Deployed, outcomeDeployed)
	case botRollback:
		if contains[post.Commit] {
			set(post.Deployed, outcomeDeployed)
		} else {
			set(post.Deployed, outcomeRolledBack)
		}
	}
	set(post.Failed, outcomeFailed)
	set(post.Unknown, outcomeUnknown)
	return true
}

func allDeployed(state map[string]serviceOutcome, names []string) bool {
	for _, n := range names {
		if state[n] != outcomeDeployed {
			return false
		}
	}
	return true
}

// full is every service named deployed.
func (p prodLive) full() bool {
	if len(p.services) == 0 {
		return false
	}
	for _, o := range p.services {
		if o != outcomeDeployed {
			return false
		}
	}
	return true
}

// line is the partial picture for the task's shipping line and the 3-day
// card: "prod-live: api deployed, worker failed".
func (p prodLive) line() string {
	if len(p.services) == 0 {
		return "Waiting for the prod-live deploy"
	}
	var parts []string
	for _, o := range []serviceOutcome{outcomeDeployed, outcomeFailed, outcomeUnknown, outcomeRolledBack} {
		var names []string
		for _, n := range p.order {
			if p.services[n] == o {
				names = append(names, n)
			}
		}
		switch {
		case len(names) == 0:
		case len(names) <= 3:
			parts = append(parts, strings.Join(names, ", ")+" "+string(o))
		default:
			parts = append(parts, strconv.Itoa(len(names))+" services "+string(o))
		}
	}
	return "prod-live: " + strings.Join(parts, ", ")
}

// deploy is the release deploy of t that p completed: the completing
// comment's commit, URL and time, with every counted comment in the note.
func (p prodLive) deploy(t store.Task, repo config.Repo, prURL string) store.Deploy {
	c := p.completed
	urls := make([]string, 0, len(p.counted))
	for _, post := range p.counted {
		urls = append(urls, post.URL)
	}
	return store.Deploy{TaskID: t.ID, Repo: repo.Name, Kind: store.DeployRelease, SHA: c.Commit, Ref: c.URL, At: c.CreatedAt, PR: prURL,
		Note: "prod-live comments: " + strings.Join(urls, " ")}
}

// RunProdDeploys reads the deploy bot's comments every prodLivePoll until
// ctx ends.
func (s *Service) RunProdDeploys(ctx context.Context) error {
	ticker := time.NewTicker(prodLivePoll)
	defer ticker.Stop()
	for {
		if err := s.PollProdDeploys(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("read prod-live deploy comments", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// awaitingRelease is a merged task waiting for its prod-live deploy.
type awaitingRelease struct {
	task store.Task
	pr   store.PR
	repo config.Repo
}

// PollProdDeploys takes one look at each merged task of a
// prod_deploy_comment repo whose current attempt has no deploy: it reads the
// ticket's comments since the merge and the commits' ancestry, then records
// the release deploy, or the partial picture, in one transaction.
func (s *Service) PollProdDeploys(ctx context.Context) error {
	if s.ticketComments == nil {
		return nil
	}
	waiting, err := s.awaitingReleases(ctx)
	if err != nil {
		return err
	}
	fetched := map[string]error{}
	var errs []error
	for _, w := range waiting {
		if err := s.watchRelease(ctx, w, fetched); err != nil {
			errs = append(errs, fmt.Errorf("the prod-live deploy of %s: %w", w.task.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) awaitingReleases(ctx context.Context) ([]awaitingRelease, error) {
	tasks, prs, err := s.store.ListTasksWithPRs(ctx, store.TaskFilter{})
	if err != nil {
		return nil, err
	}
	var out []awaitingRelease
	for _, t := range tasks {
		p, ok := prs[t.ID]
		if !ok || p.State != store.PRMerged || t.Stage != store.StagePR || !t.ClosedAt.IsZero() || t.Kind != store.TaskKindTask || t.Ticket == "" {
			continue
		}
		repo := s.prRepo(t)
		if !repo.ProdDeployComment {
			continue
		}
		deployed, err := s.hasDeploy(ctx, t)
		if err != nil {
			return nil, err
		}
		if !deployed {
			out = append(out, awaitingRelease{task: t, pr: p, repo: repo})
		}
	}
	return out, nil
}

// watchRelease does the reads for one task, then its one write. fetched
// holds each checkout's fetch this poll, so a repo is fetched once. A read
// that fails records nothing and keeps the last picture, but the 3-day card
// still comes, so Ben can end shipping when the comments cannot be read.
func (s *Service) watchRelease(ctx context.Context, w awaitingRelease, fetched map[string]error) error {
	p := w.pr
	live, readErr := s.readRelease(ctx, w, &p, fetched)
	last := ""
	if readErr != nil {
		waits, err := s.store.ListWaits(ctx, store.WaitFilter{TaskID: w.task.ID, Kind: store.WaitProdLive})
		if err != nil {
			return errors.Join(readErr, err)
		}
		last = prodLive{}.line()
		if len(waits) > 0 {
			last = waits[0].Reason
		}
	}
	recorded := false
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		t, err := tx.GetTask(ctx, w.task.ID)
		if err != nil {
			return err
		}
		if t.Stage != store.StagePR || !t.ClosedAt.IsZero() || t.ShipAttempt != w.task.ShipAttempt {
			return nil
		}
		if readErr != nil {
			return s.maybeAskProdLive(ctx, tx, *t, p, last+"; hopper could not read the deploy bot's comments: "+readErr.Error())
		}
		if live.completed != nil {
			recorded = true
			if err := s.recordDeploy(ctx, tx, live.deploy(*t, w.repo, p.URL)); err != nil {
				return err
			}
			return endProdLiveWait(ctx, tx, t.ID, "")
		}
		line := live.line()
		if _, err := tx.UpdateWaits(ctx, t.ID, map[store.WaitKind][]store.Wait{store.WaitProdLive: {{Key: line, Reason: line}}}); err != nil {
			return err
		}
		return s.maybeAskProdLive(ctx, tx, *t, p, line)
	})
	if err != nil {
		return errors.Join(readErr, err)
	}
	if recorded {
		slog.Info("prod-live deploy recorded from the deploy bot's comments", "task", w.task.ID, "sha", live.completed.Commit, "comment", live.completed.URL)
		s.wakeIngest()
		s.WakePlans()
	}
	return readErr
}

// readRelease reads the merge commit into p when it has none, the ticket's
// bot comments since the merge, and their commits' ancestry, and adds them
// up. It runs outside any transaction.
func (s *Service) readRelease(ctx context.Context, w awaitingRelease, p *store.PR, fetched map[string]error) (prodLive, error) {
	merged, err := s.withMergeCommit(ctx, *p)
	if err != nil {
		return prodLive{}, err
	}
	*p = merged
	posts, err := s.botPosts(ctx, w.task.Ticket, p.MergedAt)
	if err != nil {
		return prodLive{}, err
	}
	contains, err := s.containing(ctx, w.repo.Path, *p, posts, fetched)
	if err != nil {
		return prodLive{}, err
	}
	return tallyProdLive(posts, p.URL, contains), nil
}

// botPosts are the deploy bot's prod-live and rollback comments on ticket
// since the merge, oldest first.
func (s *Service) botPosts(ctx context.Context, ticket string, since time.Time) ([]botPost, error) {
	rctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	comments, err := s.ticketComments(rctx, ticket, since)
	if err != nil {
		return nil, fmt.Errorf("read the comments on %s: %w", ticket, err)
	}
	var posts []botPost
	for _, c := range comments {
		if c.UserID != s.deployBotUser {
			continue
		}
		if b, ok := parseBotComment(c.Body); ok {
			posts = append(posts, botPost{botComment: b, URL: c.URL, CreatedAt: c.CreatedAt})
		}
	}
	return posts, nil
}

// containing says, for each commit posts name that could count, whether it
// contains p's merge commit, after one fetch of the checkout at dir.
func (s *Service) containing(ctx context.Context, dir string, p store.PR, posts []botPost, fetched map[string]error) (map[string]bool, error) {
	contains := map[string]bool{}
	for _, post := range posts {
		if post.Kind == botDeploy && !post.listsPR(p.URL) {
			continue
		}
		if _, ok := contains[post.Commit]; ok {
			continue
		}
		ferr, done := fetched[dir]
		if !done {
			ferr = s.gitFetch(ctx, dir)
			fetched[dir] = ferr
		}
		if ferr != nil {
			return nil, ferr
		}
		yes, err := s.isAncestor(ctx, dir, p.MergeSHA, post.Commit)
		if err != nil {
			return nil, err
		}
		contains[post.Commit] = yes
	}
	return contains, nil
}

// endProdLiveWait ends the task's prod-live wait and closes its 3-day card:
// its shipping is over.
// The card except, being answered, is left to its answer.
func endProdLiveWait(ctx context.Context, tx store.Tx, taskID, except string) error {
	if _, err := tx.UpdateWaits(ctx, taskID, map[store.WaitKind][]store.Wait{store.WaitProdLive: nil}); err != nil {
		return err
	}
	open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Held: true})
	if err != nil {
		return err
	}
	for _, r := range open {
		if _, ok := prodLiveCard(r); !ok || r.ID == except {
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

func prodLiveCard(r store.Request) (request.Question, bool) {
	if r.Type != store.RequestQuestion {
		return request.Question{}, false
	}
	shape, err := request.Decode(r.Type, r.Payload)
	if err != nil {
		return request.Question{}, false
	}
	q, ok := shape.(*request.Question)
	if !ok || q.Action != request.ActionProdLive {
		return request.Question{}, false
	}
	return *q, true
}

// maybeAskProdLive raises the 3-day card when the merge, or Ben's last Keep
// waiting on this attempt, is prodLiveWait old and no card is open.
func (s *Service) maybeAskProdLive(ctx context.Context, tx store.Tx, t store.Task, p store.PR, line string) error {
	key := prodLiveKey(t.ShipAttempt, p.URL)
	since := p.MergedAt
	all, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: t.ID, Type: store.RequestQuestion, IncludeClosed: true})
	if err != nil {
		return err
	}
	for _, r := range all {
		q, ok := prodLiveCard(r)
		if !ok || q.Key != key {
			continue
		}
		if r.State == store.RequestOpen || r.State == store.RequestHeld {
			return nil
		}
		if r.AnsweredAt.After(since) {
			since = r.AnsweredAt
		}
	}
	if since.IsZero() || s.now().Before(since.Add(prodLiveWait)) {
		return nil
	}
	q := request.Question{
		Text: request.QuestionWithin(fmt.Sprintf("PR #%d merged %s and the deploy bot has not said every service is live (%s). Keep waiting, or record the merge as the deploy?",
			p.Number, p.MergedAt.UTC().Format("Jan 2 15:04 UTC"), line)),
		Options: []string{"Keep waiting", "Record the merge as the deploy"},
		Context: request.ContextWithin("Keep waiting asks again in 3 days. Recording the merge ends shipping now: the checks due at the deploy, the retro and the close follow."),
		Action:  request.ActionProdLive,
		Key:     key,
	}
	_, err = createCard(ctx, tx, t.ID, store.RequestQuestion, &q)
	if err == nil {
		slog.Info("no full prod-live deploy after the merge; asking Ben", "task", t.ID, "pr", p.Number, "since", since)
	}
	return err
}

// prodLiveKey names a 3-day card's ship attempt and merged PR, which its
// answer acts on.
func prodLiveKey(attempt int, prURL string) string {
	return "prod_live:" + strconv.Itoa(attempt) + ":" + prURL
}

// answerProdLive carries out Ben's answer to the 3-day card, in the
// transaction that records it. Keep waiting does nothing: the card's answer
// time starts the next 3 days. Recording the merge ends shipping with it,
// and the next look at the PR brings the checks, the retro and the close.
// It does that only while the card is open and its attempt and PR are still
// the task's, with no deploy.
func (s *Service) answerProdLive(ctx context.Context, req store.Request, a request.Answer) (*store.Request, error) {
	q, err := questionOf(req)
	if err != nil {
		return nil, err
	}
	rest, _ := strings.CutPrefix(q.Key, "prod_live:")
	attemptText, prURL, ok := strings.Cut(rest, ":")
	attempt, err := strconv.Atoi(attemptText)
	if !ok || err != nil || prURL == "" {
		return nil, fmt.Errorf("%s names no ship attempt and PR: %q", req.ID, q.Key)
	}
	if a.Option != optionRecordMerge {
		return s.recordAnswer(ctx, req.ID, a, nil)
	}
	t, err := s.store.GetTask(ctx, req.TaskID)
	if err != nil {
		return nil, err
	}
	p, err := s.store.GetPR(ctx, req.TaskID)
	if err != nil {
		return nil, fmt.Errorf("record the merge of %s as its deploy: %w", req.TaskID, err)
	}
	if p.URL != prURL || p.State != store.PRMerged {
		return nil, validate.Errorf("%s asked about %s, and the task's PR is now %s (%s); nothing was recorded", req.ID, prURL, p.URL, p.State)
	}
	merged, err := s.withMergeCommit(ctx, *p)
	if err != nil {
		return nil, err
	}
	repo := s.prRepo(*t)
	answered, err := s.recordAnswer(ctx, req.ID, a, func(ctx context.Context, tx store.Tx) error {
		cur, err := tx.GetTask(ctx, req.TaskID)
		if err != nil {
			return err
		}
		now, err := tx.GetPR(ctx, req.TaskID)
		if err != nil {
			return err
		}
		if cur.ShipAttempt != attempt || !cur.ClosedAt.IsZero() || now.URL != prURL {
			return validate.Errorf("%s asked about attempt %d of %s, which is no longer the task's; nothing was recorded", req.ID, attempt, prURL)
		}
		d := store.Deploy{TaskID: req.TaskID, Repo: repo.Name, Kind: store.DeployMerge, SHA: merged.MergeSHA, Ref: merged.URL, At: merged.MergedAt,
			Note: prodLiveNoDeploy}
		if err := s.recordDeploy(ctx, tx, d); err != nil {
			return err
		}
		return endProdLiveWait(ctx, tx, req.TaskID, req.ID)
	})
	if err != nil {
		return nil, err
	}
	slog.Info("Ben recorded a merge with no full prod-live deploy as its deploy", "task", req.TaskID, "pr", prURL)
	s.wakeIngest()
	s.WakePlans()
	return answered, nil
}

// awaitsRelease reports whether a look at t's PR that finds it merged,
// with nothing left to roll out, leaves shipping to the deploy watcher: the
// repo ships on the prod-live comment, the task has a ticket for the bot to
// comment on, and the attempt has no deploy yet.
func (s *Service) awaitsRelease(ctx context.Context, t store.Task, repo config.Repo, now pr.Status, rollout string) (bool, error) {
	// A task with no ticket has no comments to wait for; its merge ships it.
	if !repo.ProdDeployComment || now.State != pr.Merged || rollout != "" || t.Ticket == "" {
		return false, nil
	}
	deployed, err := s.hasDeploy(ctx, t)
	return !deployed, err
}

// refuseBeforeRelease refuses to end a ticket whose merged PR waits for
// its prod-live deploy: hopper done, or Close on a done card. Ben's Close
// task is not refused.
func (s *Service) refuseBeforeRelease(ctx context.Context, t store.Task) error {
	if t.Stage != store.StagePR {
		return nil
	}
	p, err := s.store.GetPR(ctx, t.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if p.State != store.PRMerged {
		return nil
	}
	waiting, err := s.awaitsRelease(ctx, t, s.prRepo(t), pr.Status{State: pr.Merged}, "")
	if err != nil || !waiting {
		return err
	}
	return validate.Errorf("PR #%d merged and its shipping has not ended: hopper raises the close once the deploy bot comments on %s "+
		"that every service is live in prod, or Ben records the merge as the deploy after 3 days", p.Number, t.Ticket)
}

// rolloutShips reports whether the coder's hopper done at the end of a
// merged PR's rollout ends its shipping. It does, except for a ticket's
// app PR in a prod_deploy_comment repo: no terraform and no deploy command,
// so the prod-live deploy ends it, and the watcher records that. It reads
// the PR's files from GitHub, so it runs outside any transaction.
func (s *Service) rolloutShips(ctx context.Context, t store.Task, p *store.PR) (bool, error) {
	repo := s.prRepo(t)
	if !repo.ProdDeployComment || t.Ticket == "" || repo.DeployCommand != "" || p == nil {
		return true, nil
	}
	ref, ok := pr.ParseURL(p.URL)
	reads := s.ghRead
	if reads == nil {
		reads = s.gh
	}
	if !ok || reads == nil {
		return false, fmt.Errorf("read the files PR %s changes: no repo or no gh to ask", p.URL)
	}
	rctx, cancel := context.WithTimeout(ctx, ghCallTimeout)
	defer cancel()
	files, err := pr.Files(rctx, reads, ref.Repo, ref.Number)
	if err != nil {
		return false, fmt.Errorf("read the files PR %s changes, to see if terraform shipped it: %w", p.URL, err)
	}
	return len(terraformFiles(files)) > 0, nil
}

// linearTicketComments is the watcher's read of a ticket's comments, or nil
// without Linear.
func linearTicketComments(c *linear.Client) func(ctx context.Context, ticket string, since time.Time) ([]linear.IssueComment, error) {
	if c == nil {
		return nil
	}
	return c.TicketCommentsSince
}
