package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const (
	MessageCIFailed store.MessageKind = "ci_failed"
	MessageCardNote store.MessageKind = "card_note"
	MessageRollout  store.MessageKind = "rollout"

	ghCallTimeout = time.Minute
)

var errNoGH = errors.New("this daemon has no gh to call GitHub with")

// PRRepo is where the watcher looks for a task's PR: its repo on GitHub, as
// owner/name, and its branch.
type PRRepo struct {
	GitHub string
	Branch string
}

// PRRepoOf is the task's repo on GitHub and its branch, or false when the
// task's repo names none in the config.
func (s *Service) PRRepoOf(t store.Task) (PRRepo, bool) {
	if ref, ok := pr.ParseURL(t.PRURL); ok {
		return PRRepo{GitHub: ref.Repo, Branch: t.Branch}, true
	}
	name := t.Repo
	if name == "" {
		name = s.config().DefaultRepo
	}
	repo, ok := s.config().Repo(name)
	if !ok || repo.GitHub == "" || t.Branch == "" {
		return PRRepo{}, false
	}
	return PRRepo{GitHub: repo.GitHub, Branch: t.Branch}, true
}

// ApplyPR takes one look at a task's PR: now is GitHub's answer, zero when
// the branch has none. It records the PR, makes the task's ci, reviewers and
// merge waits the ones pr.Next wants, and raises the cards it wants that the
// task has not had. Only a task in stage pr is touched.
func (s *Service) ApplyPR(ctx context.Context, taskID string, now pr.Status) error {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if t.Stage != store.StagePR || !t.ClosedAt.IsZero() {
		return nil
	}
	if now.Number != 0 {
		old, err := s.shippedBefore(ctx, *t, now.URL)
		if err != nil {
			return err
		}
		if old {
			// The branch's merged PR shipped an earlier attempt; this one
			// has none until its coder opens it.
			now = pr.Status{}
		}
	}
	repo := s.prRepo(*t)
	settings, err := s.Settings(ctx, t.ID)
	if err != nil {
		return err
	}
	plan, err := s.store.PlanFor(ctx, t.ID)
	if err != nil {
		return err
	}
	policy := pr.Policy{SkipReviewers: repo.Reviewers == config.ReviewersSkip, Reviewbot: repo.Reviewbot, AutoMerge: !settings.BeforeMerge,
		InPlan: plan != ""}
	if err := s.countIdlePoll(ctx, t.ID, now); err != nil {
		return err
	}
	var headBefore string
	var storedRounds pr.Rounds
	if p, err := s.store.GetPR(ctx, t.ID); err == nil {
		headBefore, storedRounds = p.HeadSHA, pr.Rounds{Heads: p.ReviewbotRounds.Heads, Since: p.ReviewbotRounds.Since}
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	rounds := pr.ReviewbotRounds(storedRounds, now.Reviews)
	// Cards made moot go first, so Next sees them closed, and a held one is
	// not brought back.
	if err := s.store.InTx(ctx, func(tx store.Tx) error { return cancelStaleCards(ctx, tx, t.ID, now, policy, rounds) }); err != nil {
		return err
	}
	if err := s.releaseHeld(ctx, t.ID, &now); err != nil {
		return err
	}
	if err := s.refreshReviewersCard(ctx, *t, now, repo, policy.InPlan); err != nil {
		return err
	}
	prev, err := s.prStored(ctx, t.ID, now)
	if err != nil {
		return err
	}
	prev.ReviewbotRounds = storedRounds
	steps := pr.Next(prev, now, policy)
	rollout, err := s.rolloutOnMerge(ctx, *t, now)
	if err != nil {
		return err
	}
	awaitsRelease, err := s.awaitsRelease(ctx, *t, repo, now, rollout)
	if err != nil {
		return err
	}
	if rollout != "" || awaitsRelease {
		// The close comes once the rollout or the prod-live deploy is
		// recorded, at a later look.
		steps = slices.DeleteFunc(steps, func(st pr.Step) bool { return st.Kind == pr.AskClose })
	}
	cards, retry, err := s.prCards(ctx, *t, prev, now, repo, policy, steps)
	if err != nil {
		return err
	}
	merged := false
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		t, err := tx.GetTask(ctx, taskID)
		if err != nil || t.Stage != store.StagePR || !t.ClosedAt.IsZero() {
			return err
		}
		busy, err := coderBusy(ctx, tx, t.ID)
		if err != nil {
			return err
		}
		if now.Number != 0 {
			changed, err := tx.SavePR(ctx, storedPR(t.ID, now, rounds))
			if err != nil {
				return err
			}
			merged = changed && now.State == pr.Merged
			if t.PRURL != now.URL {
				if _, err := tx.UpdateTask(ctx, t.ID, func(t *store.Task) error {
					t.PRURL = now.URL
					return nil
				}); err != nil {
					return err
				}
			}
		}
		if _, err := tx.UpdateWaits(ctx, t.ID, prWaits(now, steps)); err != nil {
			return err
		}
		if err := s.githubLooked(ctx, tx, t.ID, now); err != nil {
			return err
		}
		for _, c := range cards {
			if err := c(ctx, tx); err != nil {
				return err
			}
		}
		if busy && headBefore != "" && now.HeadSHA != "" && now.HeadSHA != headBefore {
			if err := holdAll(ctx, tx, t.ID, "the PR's head moved while the coder works"); err != nil {
				return err
			}
		}
		if merged && rollout != "" {
			if err := toStage(ctx, tx, t.ID, store.StageRollout); err != nil {
				return err
			}
			return s.Queue(ctx, tx, store.Message{TaskID: t.ID, Role: store.SessionRoleMain, Kind: MessageRollout, Body: rolloutMessage(now.Number, rollout)})
		}
		if now.State == pr.Merged && rollout == "" && !awaitsRelease {
			return s.recordDeploy(ctx, tx, mergeDeploy(*t, repo, now))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if retry != nil {
		return fmt.Errorf("ask reviewbot again at the next look: %w", retry)
	}
	if merged && rollout != "" {
		slog.Info("PR merged with rollout left; the task waits for the coder's hopper done", "task", taskID, "pr", now.Number, "left", rollout)
		return nil
	}
	if merged {
		// A dependent held on this ticket can start now.
		select {
		case s.ingestWake <- struct{}{}:
		default:
		}
	}
	return nil
}

// rolloutOnMerge says what is left to roll out when this look is the one
// that finds the PR merged: the brief's open todos, terraform the PR
// changes, which merging does not apply, and the repo's deploy command,
// which merging does not run. It is empty when nothing is left,
// or the PR was merged before. When GitHub will not list the PR's files it
// fails, so the merge is not recorded and the next look tries again.
func (s *Service) rolloutOnMerge(ctx context.Context, t store.Task, now pr.Status) (string, error) {
	if now.State != pr.Merged {
		return "", nil
	}
	stored, err := s.store.GetPR(ctx, t.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return "", err
	case stored.State == store.PRMerged:
		return "", nil
	}
	b, err := s.briefOrEmpty(ctx, t.ID)
	if err != nil {
		return "", err
	}
	var left []string
	// A ticket's app PR in a prod_deploy_comment repo ships on its prod-live
	// deploy, which the watcher reads in stage pr; open todos don't hold it.
	if len(b.Todo) > 0 && !(s.prRepo(t).ProdDeployComment && t.Ticket != "") {
		left = append(left, "open todos ("+strings.Join(b.Todo, "; ")+")")
	}
	ref, ok := pr.ParseURL(now.URL)
	reads := s.ghRead
	if reads == nil {
		reads = s.gh
	}
	if !ok || reads == nil {
		return "", fmt.Errorf("read the files PR %s changes: no repo or no gh to ask", now.URL)
	}
	rctx, cancel := context.WithTimeout(ctx, ghCallTimeout)
	files, err := pr.Files(rctx, reads, ref.Repo, ref.Number)
	cancel()
	if err != nil {
		return "", fmt.Errorf("read the files PR %s changes, to see if terraform is left to apply: %w", now.URL, err)
	}
	if tf := terraformFiles(files); len(tf) > 0 {
		left = append(left, "terraform it changes, which merging does not apply ("+strings.Join(tf[:min(len(tf), 5)], ", ")+")")
	}
	if cmd := s.prRepo(t).DeployCommand; cmd != "" {
		left = append(left, "the deploy, which merging does not do (`"+cmd+"`)")
	}
	return strings.Join(left, "; and "), nil
}

// mergeDeploy is the deploy a merged PR with nothing left to roll out
// records: its merge.
func mergeDeploy(t store.Task, repo config.Repo, now pr.Status) store.Deploy {
	return store.Deploy{TaskID: t.ID, Repo: repo.Name, Kind: store.DeployMerge, SHA: now.MergeSHA, Ref: now.URL, At: now.MergedAt}
}

// terraformFiles are the files with a terraform directory in their path.
func terraformFiles(files []string) []string {
	var out []string
	for _, f := range files {
		dirs := strings.Split(f, "/")
		if slices.Contains(dirs[:len(dirs)-1], "terraform") {
			out = append(out, f)
		}
	}
	return out
}

// countIdlePoll counts the polls in a row that found no open PR while the
// coder was idle.
func (s *Service) countIdlePoll(ctx context.Context, taskID string, now pr.Status) error {
	noPR := now.Number == 0 || now.State == pr.Closed
	idle := false
	if noPR {
		var err error
		if idle, err = s.coderIdle(ctx, taskID); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if idle {
		s.idlePolls[taskID]++
	} else {
		delete(s.idlePolls, taskID)
	}
	return nil
}

// coderIdle is the coder having no turn running and nothing waiting for it
// in the outbox.
func (s *Service) coderIdle(ctx context.Context, taskID string) (bool, error) {
	busy, err := coderBusy(ctx, s.store, taskID)
	return !busy, err
}

// prStored is what pr.Next needs from what hopper recorded: the keys of the
// cards the task has had, the kinds open, whether Ben chose to merge this PR,
// and the no-PR counters.
func (s *Service) prStored(ctx context.Context, taskID string, now pr.Status) (pr.Stored, error) {
	reqs, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: taskID, IncludeClosed: true})
	if err != nil {
		return pr.Stored{}, err
	}
	st := pr.Stored{Asked: map[string]bool{}, Open: map[pr.StepKind]bool{}}
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return pr.Stored{}, err
	}
	if key := heldCloseKey(*t); key != "" {
		st.Asked[key] = true
	}
	for _, r := range reqs {
		kind, key, card := prCardOf(r)
		if card == nil {
			continue
		}
		st.Asked[key] = true
		if r.State == store.RequestOpen || r.State == store.RequestHeld {
			st.Open[kind] = true
		}
		var a request.Answer
		if r.State != store.RequestAnswered || json.Unmarshal(r.Answer, &a) != nil {
			continue
		}
		switch c := card.(type) {
		case *request.Merge:
			if a.Option == request.OptionMerge && c.PR.Number == now.Number {
				st.MergeChosen = true
			}
		case *request.Question:
			if c.Action == request.ActionNoPR && a.Option == optionSend {
				st.Sends++
			}
		}
	}
	notes, err := s.store.ListNotes(ctx, store.NoteFilter{TaskID: taskID})
	if err != nil {
		return pr.Stored{}, err
	}
	st.Noted = map[string]bool{}
	for _, n := range notes {
		if n.Source == store.NotePRComments || n.Source == store.NoteCIFailed {
			st.Noted[n.ExternalID] = true
		}
	}
	if now.Mergeable == pr.MergeableConflict {
		if st.CoderIdle, err = s.coderIdle(ctx, taskID); err != nil {
			return pr.Stored{}, err
		}
		if st.Rebased, err = s.store.RebasedHeads(ctx, taskID); err != nil {
			return pr.Stored{}, err
		}
		if t, err := s.store.GetTask(ctx, taskID); err == nil {
			st.LocalHead = localHead(ctx, t.Worktree)
		}
	}
	s.mu.Lock()
	st.IdlePolls = s.idlePolls[taskID]
	s.mu.Unlock()
	return st, nil
}

// prCardOf reads a request as one of the PR cards, with its kind and key.
func prCardOf(r store.Request) (pr.StepKind, string, request.Shape) {
	switch r.Type {
	case store.RequestReviewers:
		var c request.Reviewers
		if json.Unmarshal(r.Payload, &c) == nil {
			return pr.AskReviewers, c.Key, &c
		}
	case store.RequestMerge:
		var c request.Merge
		if json.Unmarshal(r.Payload, &c) == nil {
			return pr.AskMerge, c.Key, &c
		}
	case store.RequestClose:
		var c request.Close
		if json.Unmarshal(r.Payload, &c) == nil {
			return pr.AskClose, c.Key, &c
		}
	case store.RequestQuestion:
		var q request.Question
		if json.Unmarshal(r.Payload, &q) != nil || q.Key == "" {
			return "", "", nil
		}
		switch q.Action {
		case request.ActionCIFailed:
			return pr.AskCIFailed, q.Key, &q
		case request.ActionPRComments:
			return pr.AskPRComments, q.Key, &q
		case request.ActionConflict:
			return pr.AskConflict, q.Key, &q
		case request.ActionNoPR:
			return pr.AskNoPR, q.Key, &q
		}
	}
	return "", "", nil
}

func storedPR(taskID string, now pr.Status, rounds pr.Rounds) store.PR {
	p := store.PR{
		TaskID:          taskID,
		Number:          now.Number,
		URL:             now.URL,
		HeadSHA:         now.HeadSHA,
		State:           store.PRState(now.State),
		CI:              string(now.CI),
		Mergeable:       string(now.Mergeable),
		Review:          now.ReviewDecision,
		ReviewbotRounds: store.ReviewbotRounds{Heads: rounds.Heads, Since: rounds.Since},
		MergeSHA:        now.MergeSHA,
		MergedAt:        now.MergedAt,
	}
	for _, c := range now.Failing {
		p.Failing = append(p.Failing, c.Name)
	}
	for _, r := range now.Verdicts() {
		p.Reviews = append(p.Reviews, store.PRReview{Login: r.Author, State: r.State})
	}
	p.Reviewers = slices.Clone(now.Requested)
	for _, r := range now.Reviews {
		if r.Author != now.Author && !slices.Contains(p.Reviewers, r.Author) {
			p.Reviewers = append(p.Reviewers, r.Author)
		}
	}
	return p
}

// prWaits are the task's ci, reviewers and merge waits as steps want them;
// a kind not wanted is ended.
func prWaits(now pr.Status, steps []pr.Step) map[store.WaitKind][]store.Wait {
	waits := map[store.WaitKind][]store.Wait{store.WaitCI: nil, store.WaitReviewers: nil, store.WaitMerge: nil}
	key := strconv.Itoa(now.Number)
	for _, st := range steps {
		switch st.Kind {
		case pr.WaitCI:
			waits[store.WaitCI] = []store.Wait{{Key: key, Reason: fmt.Sprintf("CI running on PR #%d", now.Number)}}
		case pr.WaitReviewers:
			waits[store.WaitReviewers] = []store.Wait{{Key: key, Reason: request.ContextWithin("Waiting on reviewers: " + strings.Join(now.Requested, ", "))}}
		case pr.WaitMerge:
			waits[store.WaitMerge] = []store.Wait{{Key: key, Reason: fmt.Sprintf("Merging PR #%d", now.Number)}}
		}
	}
	return waits
}

// cancelStaleCards cancels the cards a look at GitHub has made moot: a
// no_pr question once there is a PR, every other PR card but close once the
// PR is merged or gone, a reviewers card once GitHub has the PR approved or
// mergeable without a review or someone picked its reviewers there, a merge
// card raised for a head the PR has moved on from, and a ci_failed question
// once that head is not failing.
func cancelStaleCards(ctx context.Context, tx store.Tx, taskID string, now pr.Status, p pr.Policy, rounds pr.Rounds) error {
	open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Held: true})
	if err != nil {
		return err
	}
	for _, r := range open {
		kind, key, card := prCardOf(r)
		stale := false
		switch {
		case card == nil || kind == pr.AskClose:
		case kind == pr.AskNoPR:
			stale = hasPR(now)
		case now.Number == 0 || now.State != pr.Open:
			stale = true
		case kind == pr.AskReviewers:
			stale = pr.ReviewSettled(now, p, rounds) || now.Picked()
			if p.InPlan && p.Reviewbot && !stale {
				// A plan ticket's card says why reviewbot cannot review; once
				// the reason changes, the card for the new one replaces it.
				_, want := pr.ReviewersAsk(now, p, rounds)
				stale = key != want
			}
		case kind == pr.AskMerge:
			stale = card.(*request.Merge).Head != now.HeadSHA
		case kind == pr.AskCIFailed:
			stale = now.CI != pr.CIFailing || key != pr.CIFailedKey(now.HeadSHA)
		case kind == pr.AskConflict:
			stale = now.Mergeable != pr.MergeableConflict || key != pr.ConflictKey(now.HeadSHA)
		}
		if !stale {
			continue
		}
		if _, err := tx.UpdateRequest(ctx, r.ID, store.EventRequestCancelled, func(r *store.Request) error {
			r.State = store.RequestCancelled
			return nil
		}); err != nil {
			return err
		}
		// The notes it showed are about a head or a PR that is gone.
		if _, err := settleNotes(ctx, tx, notesOfCard(r), store.NoteDismissed); err != nil {
			return err
		}
	}
	return nil
}

// hasPR is whether the branch has a PR that is open or merged.
func hasPR(now pr.Status) bool {
	return now.Number != 0 && now.State != pr.Closed
}

// prCards builds the cards the steps ask for, reading what they show (the
// brief, CODEOWNERS) before the transaction that raises them.
//
// retry is GitHub refusing to request reviewbot on a plan's ticket: no card
// stands in for it, so the next look asks again, and ApplyPR returns it once
// the rest is recorded.
func (s *Service) prCards(
	ctx context.Context, t store.Task, prev pr.Stored, now pr.Status, repo config.Repo, p pr.Policy, steps []pr.Step,
) (cards []checkpointStep, retry error, err error) {
	link := request.PR{Number: now.Number, URL: now.URL, Title: request.PRTitleWithin(now.Title)}
	settings, err := s.Settings(ctx, t.ID)
	if err != nil {
		return nil, nil, err
	}
	for _, st := range steps {
		switch st.Kind {
		case pr.AskReviewers:
			people := pr.PeopleOnly(st.Why, p.InPlan)
			card := request.Reviewers{PR: link, CI: string(now.CI), Reviewbot: repo.Reviewbot, People: people, Why: request.Why(st.Why), Key: st.Key}
			reviewbotOnly := p.InPlan && p.Reviewbot
			if !settings.BeforeReviewers && !(reviewbotOnly && pr.ForBen(st.Why)) {
				card.Suggested = s.suggestReviewers(ctx, t, now, repo.Reviewbot, people)
				step, err := s.autoReviewers(ctx, t.ID, now, card, reviewbotOnly)
				if err != nil && reviewbotOnly {
					retry = errors.Join(retry, err)
					continue
				}
				if err != nil {
					slog.Warn("ask for reviewers is off, but requesting them failed; asking Ben", "task", t.ID, "pr", now.Number, "err", err)
				}
				if step != nil {
					cards = append(cards, step)
					continue
				}
			}
			card.Suggested = s.reviewerChoices(ctx, t, now, repo.Reviewbot, people)
			cards = append(cards, raiseCard(t.ID, store.RequestReviewers, &card))
		case pr.AskMerge:
			b, err := s.briefOrEmpty(ctx, t.ID)
			if err != nil {
				return nil, nil, err
			}
			card := request.Merge{PR: link, CI: string(now.CI), Approvals: now.Approvals(), Head: now.HeadSHA, Key: st.Key,
				Summary: request.MergeSummaryWithin(cmp.Or(strings.TrimSpace(b.Status), todoSummary(b), now.Title))}
			if !settings.BeforeMerge {
				if reviewersOutstanding(prev, now, steps, p) {
					slog.Info("ask before merging is off; waiting on reviewers before merging", "task", t.ID, "pr", now.Number)
					continue
				}
				if step := s.autoMerge(ctx, t.ID, now, card); step != nil {
					cards = append(cards, step)
					continue
				}
			}
			cards = append(cards, raiseCard(t.ID, store.RequestMerge, &card))
		case pr.AskClose:
			b, err := s.briefOrEmpty(ctx, t.ID)
			if err != nil {
				return nil, nil, err
			}
			card := request.Close{PR: link, Ticket: t.Ticket, MergedAt: now.MergedAt, Key: st.Key,
				Comment: closeComment(now, b), CloseState: s.config().Linear.CloseState}
			step, err := s.afterDeploy(ctx, t, &card)
			if err != nil {
				return nil, nil, err
			}
			cards = append(cards, step.step())
		case pr.AskCIFailed:
			key, notes := st.Key, checkNotes(now)
			cards = append(cards, func(ctx context.Context, tx store.Tx) error {
				return noteCard(ctx, tx, t.ID, request.ActionCIFailed, notes, func(shown []store.Note) request.Question {
					return ciFailedCard(now.Number, key, shown)
				})
			})
		case pr.AskPRComments:
			// PR comments are notes on the task's page, where Ben sends them to
			// the coder or dismisses them; they raise no card. A plan's ticket
			// sends them on its own.
			notes := commentNotes(now)
			if p.InPlan {
				cards = append(cards, s.autoSendComments(t.ID, now.Number, now.HeadSHA, notes))
				continue
			}
			cards = append(cards, func(ctx context.Context, tx store.Tx) error {
				return recordNotes(ctx, tx, t.ID, notes)
			})
		case pr.SendRebase:
			cards = append(cards, s.sendRebase(t.ID, now.Number, now.HeadSHA))
		case pr.AskConflict:
			q := conflictCard(now.Number, st.Key)
			cards = append(cards, raiseCard(t.ID, store.RequestQuestion, &q))
		case pr.AskNoPR:
			q := request.Question{
				Text:    "The coder is idle and its branch has no open PR. Send it to open the PR again?",
				Options: []string{"Send the coder to open the PR", "Leave it"},
				Context: request.ContextWithin("Branch " + t.Branch),
				Action:  request.ActionNoPR,
				Key:     st.Key,
			}
			cards = append(cards, raiseCard(t.ID, store.RequestQuestion, &q))
		}
	}
	return cards, retry, nil
}

// autoReviewers asks GitHub for reviewers without Ben, because the task's
// before_reviewers setting is off: reviewbot first when the repo has it,
// otherwise the code owners it suggests; reviewbot only, every round, with
// reviewbotOnly. It returns the step that records it, nil when there is
// nobody to ask, or GitHub's refusal.
func (s *Service) autoReviewers(
	ctx context.Context,
	taskID string,
	now pr.Status,
	card request.Reviewers,
	reviewbotOnly bool,
) (checkpointStep, error) {
	picks := autoPicks(card, reviewbotOnly)
	if len(picks) == 0 {
		slog.Info("ask for reviewers is off, but there is nobody to ask; asking Ben", "task", taskID, "pr", now.Number)
		return nil, nil
	}
	if err := s.callGH(ctx, func(ctx context.Context) error { return pr.RequestReviewers(ctx, s.gh, now.URL, picks) }); err != nil {
		return nil, fmt.Errorf("request %s on PR #%d: %w", strings.Join(picks, ", "), now.Number, err)
	}
	a := request.Answer{Option: request.OptionRequestReviewers, Picks: picks}
	did := fmt.Sprintf("asked %s to review PR #%d", strings.Join(picks, ", "), now.Number)
	return s.autoAnswered(taskID, store.RequestReviewers, &card, a, request.CheckpointBeforeReviewers, did,
		s.awaitReviewers(taskID, now.Number, picks)), nil
}

// autoPicks is who hopper asks on its own: reviewbot for the first review
// when the repo has it, and for every review with reviewbotOnly; otherwise
// the suggested code owners.
func autoPicks(card request.Reviewers, reviewbotOnly bool) []string {
	if reviewbotOnly || card.Reviewbot && card.Why == request.Why(pr.WhyFirst) {
		return []string{pr.ReviewbotLogin}
	}
	var picks []string
	for _, login := range card.Suggested {
		if !strings.EqualFold(login, pr.ReviewbotLogin) {
			picks = append(picks, login)
		}
	}
	return picks
}

// autoMerge merges without Ben, because the task's before_merge setting is
// off, only when GitHub says every rule is met: the merge state is CLEAN (or
// only hooks are pending), checks pass and the review decision is approved
// or not required. The merge names the head, so a new commit stops it, and
// never uses admin rights. It returns the step that records it, or nil, and
// Ben gets the card instead.
func (s *Service) autoMerge(ctx context.Context, taskID string, now pr.Status, card request.Merge) checkpointStep {
	if !autoMergeable(now) {
		slog.Info("ask before merging is off, but GitHub does not show the PR clean, passing and approved; asking Ben",
			"task", taskID, "pr", now.Number, "merge_state", now.MergeState, "ci", now.CI, "review", now.ReviewDecision)
		return nil
	}
	if err := s.callGH(ctx, func(ctx context.Context) error { return pr.Merge(ctx, s.gh, now.URL, now.HeadSHA) }); err != nil {
		slog.Warn("ask before merging is off, but the merge failed; asking Ben", "task", taskID, "pr", now.Number, "err", err)
		return nil
	}
	did := fmt.Sprintf("merged PR #%d at %.7s", now.Number, now.HeadSHA)
	return s.autoAnswered(taskID, store.RequestMerge, &card, request.Answer{Option: request.OptionMerge}, request.CheckpointBeforeMerge, did,
		s.awaitMerge(taskID, now.Number))
}

// reviewersOutstanding is a review still to come: reviewers being picked
// now or on Ben's open card, or asked and not yet answered. An automatic
// merge waits for them, even when GitHub's rules would let it through; the
// merge is asked again at the next poll.
//
// On a plan's ticket the review must have passed as well (pr.ReviewPassed),
// and a code owner GitHub asked on its own is not waited on: when its review
// is required, GitHub's review decision says so.
func reviewersOutstanding(prev pr.Stored, now pr.Status, steps []pr.Step, p pr.Policy) bool {
	if prev.Open[pr.AskReviewers] || slices.ContainsFunc(steps, func(st pr.Step) bool { return st.Kind == pr.AskReviewers }) {
		return true
	}
	if p.InPlan && p.Reviewbot {
		return now.Picked() || !pr.ReviewPassed(now, p, pr.ReviewbotRounds(prev.ReviewbotRounds, now.Reviews))
	}
	return len(now.Requested) > 0
}

// autoMergeable is GitHub saying the PR may merge with nothing outstanding:
// stricter than CanMerge, which lets Ben choose to merge an UNSTABLE PR.
func autoMergeable(now pr.Status) bool {
	switch strings.ToUpper(now.MergeState) {
	case "CLEAN", "HAS_HOOKS":
	default:
		return false
	}
	switch now.ReviewDecision {
	case "APPROVED", "":
	default:
		return false
	}
	return now.State == pr.Open && now.CI == pr.CIPassing && now.HeadSHA != ""
}

// raiseCard raises a daemon card for the task in the caller's transaction.
func raiseCard(taskID string, typ store.RequestType, shape request.Shape) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		_, err := createCard(ctx, tx, taskID, typ, shape)
		return err
	}
}

// createCard raises a daemon card and returns its ID.
func createCard(ctx context.Context, tx store.Tx, taskID string, typ store.RequestType, shape request.Shape) (string, error) {
	if err := shape.Validate(); err != nil {
		return "", fmt.Errorf("raise %s on %s: %w", typ, taskID, err)
	}
	payload, err := json.Marshal(shape)
	if err != nil {
		return "", fmt.Errorf("encode %s: %w", typ, err)
	}
	r, err := tx.CreateRequest(ctx, store.Request{TaskID: taskID, Type: typ, Payload: payload, RaisedBy: store.RaisedByDaemon})
	if err != nil {
		return "", err
	}
	if holdable(*r) {
		if err := holdIfBusy(ctx, tx, taskID, r.ID); err != nil {
			return "", err
		}
	}
	return r.ID, nil
}

// reviewerChoices is who Ben's reviewers card lists: the review team, when
// the config names one and GitHub answers, else the suggested code owners.
// reviewbot is the repo having it; a people-only card leaves it out, and
// turns to the code owners when the team has nobody else to offer.
// hopper's own picks never come from the team: it would ask all of it.
func (s *Service) reviewerChoices(ctx context.Context, t store.Task, now pr.Status, reviewbot, people bool) []string {
	if choices, ok := s.teamChoices(ctx, now, reviewbot && !people); ok && (len(choices) > 0 || !people) {
		return choices
	}
	return s.suggestReviewers(ctx, t, now, reviewbot, people)
}

// teamReadEvery is how long the review team's members are kept before
// GitHub is asked again.
const teamReadEvery = 10 * time.Minute

// teamChoices is the review team's list for a card, and false when the config
// names no team or GitHub will not say who is on it.
func (s *Service) teamChoices(ctx context.Context, now pr.Status, reviewbot bool) ([]string, bool) {
	team := s.config().GitHub.ReviewTeam
	reads := s.ghRead
	if reads == nil {
		reads = s.gh
	}
	if team == "" || reads == nil {
		return nil, false
	}
	s.mu.Lock()
	members, fresh := s.team, !s.teamAt.IsZero() && s.now().Sub(s.teamAt) < teamReadEvery
	s.mu.Unlock()
	if !fresh {
		rctx, cancel := context.WithTimeout(ctx, ghCallTimeout)
		read, err := pr.TeamMembers(rctx, reads, team)
		cancel()
		if err != nil {
			slog.Warn("read the review team; the reviewers card suggests code owners", "team", team, "err", err)
			return nil, false
		}
		members = read
		s.mu.Lock()
		s.team, s.teamAt = read, s.now()
		s.mu.Unlock()
	}
	choices := pr.TeamChoices(members, now.Author, reviewbot)
	return choices[:min(len(choices), request.MaxSuggestions)], true
}

// refreshReviewersCard keeps an open reviewers card's list the review team's,
// as the team or the config changes after the card is raised, and people
// only when the task's plan and the card's reason call for it, as for a card
// raised before cards knew that.
func (s *Service) refreshReviewersCard(ctx context.Context, t store.Task, now pr.Status, repo config.Repo, inPlan bool) error {
	if now.Number == 0 {
		return nil
	}
	open, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: t.ID})
	if err != nil {
		return err
	}
	for _, r := range open {
		if r.Type != store.RequestReviewers || r.State != store.RequestOpen {
			continue
		}
		var card request.Reviewers
		if err := json.Unmarshal(r.Payload, &card); err != nil {
			return fmt.Errorf("decode reviewers card %s: %w", r.ID, err)
		}
		people := pr.PeopleOnly(pr.Why(card.Why), inPlan)
		changed := card.People != people
		choices, ok := s.teamChoices(ctx, now, repo.Reviewbot && !people)
		switch {
		case ok && (len(choices) > 0 || !people):
		case people && ok, changed:
			// A team with nobody to offer a people-only card, or a card whose
			// kind changed: the code owners, as a new card would list.
			choices = s.suggestReviewers(ctx, t, now, repo.Reviewbot, people)
		default:
			// No team, or GitHub will not say who is on it: the list stands.
			continue
		}
		if !changed && slices.Equal(card.Suggested, choices) {
			continue
		}
		card.People = people
		card.Suggested = choices
		payload, err := json.Marshal(&card)
		if err != nil {
			return fmt.Errorf("encode reviewers card %s: %w", r.ID, err)
		}
		if _, err := s.store.UpdateRequest(ctx, r.ID, store.EventRequestUpdated, func(r *store.Request) error {
			if r.State != store.RequestOpen {
				return nil
			}
			r.Payload = payload
			return nil
		}); err != nil {
			return err
		}
		slog.Info("reviewers card's list refreshed", "task", t.ID, "request", r.ID, "team", s.config().GitHub.ReviewTeam, "people_only", people)
	}
	return nil
}

// suggestReviewers is reviewbot, when the repo has it, then the code owners
// of the files the PR changes, without the PR's author. A people-only card
// never offers reviewbot, even when CODEOWNERS names it.
func (s *Service) suggestReviewers(ctx context.Context, t store.Task, now pr.Status, reviewbot, people bool) []string {
	var out []string
	if reviewbot && !people {
		out = append(out, pr.ReviewbotLogin)
	}
	except := append([]string{now.Author}, out...)
	if people {
		except = append(except, pr.ReviewbotLogin)
	}
	if t.Worktree != "" {
		owners, err := pr.Suggest(ctx, t.Worktree, except...)
		if err != nil {
			slog.Warn("read code owners for the reviewers card", "task", t.ID, "err", err)
		}
		out = append(out, owners...)
	}
	return out[:min(len(out), 10)]
}

func closeComment(now pr.Status, b *store.Brief) string {
	var c strings.Builder
	fmt.Fprintf(&c, "Merged in %s.", now.URL)
	if status := strings.TrimSpace(b.Status); status != "" {
		c.WriteString("\n\n" + status)
	}
	if len(b.Done) > 0 {
		c.WriteString("\n\nDone:")
		for _, d := range b.Done {
			c.WriteString("\n- " + d)
		}
	}
	return request.CommentWithin(c.String())
}

func checkNames(checks []pr.Check) string {
	names := make([]string, 0, len(checks))
	for _, c := range checks {
		names = append(names, c.Name)
	}
	if len(names) == 0 {
		return "(GitHub named none)"
	}
	return strings.Join(names, ", ")
}

// awaitReviewers is before_reviewers' act once the reviewers are requested:
// the task waits on them.
func (s *Service) awaitReviewers(taskID string, number int, picks []string) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		reason := "Waiting on reviewers"
		if len(picks) > 0 {
			reason = request.ContextWithin("Waiting on reviewers: " + strings.Join(picks, ", "))
		}
		_, err := tx.UpdateWaits(ctx, taskID, map[store.WaitKind][]store.Wait{
			store.WaitReviewers: {{Key: strconv.Itoa(number), Reason: reason}},
		})
		return err
	}
}

// awaitMerge is before_merge's act once the merge is asked of GitHub: the
// task waits until GitHub shows it merged.
func (s *Service) awaitMerge(taskID string, number int) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		_, err := tx.UpdateWaits(ctx, taskID, map[store.WaitKind][]store.Wait{
			store.WaitMerge: {{Key: strconv.Itoa(number), Reason: fmt.Sprintf("Merging PR #%d", number)}},
		})
		return err
	}
}

// answerPRCard takes Ben's answer to a reviewers, merge or close card. What
// it asks of GitHub, Linear or the box runs first; the answer is recorded,
// with what follows from it, in one transaction after. A failure leaves the
// card open.
func (s *Service) answerPRCard(ctx context.Context, req store.Request, shape request.Shape, a request.Answer) (*store.Request, error) {
	var step checkpointStep
	switch c := shape.(type) {
	case *request.Reviewers:
		if a.Option != request.OptionRequestReviewers {
			break
		}
		if err := s.callGH(ctx, func(ctx context.Context) error { return pr.RequestReviewers(ctx, s.gh, c.PR.URL, a.Picks) }); err != nil {
			return nil, fmt.Errorf("request reviewers on PR #%d (the card is still open): %w", c.PR.Number, err)
		}
		step = s.awaitReviewers(req.TaskID, c.PR.Number, a.Picks)
	case *request.Merge:
		if a.Option != request.OptionMerge {
			break
		}
		if !s.claim(mergeClaim(req.TaskID)) {
			return nil, validate.Errorf("%s is busy: a merge of PR #%d is in flight; try again", req.TaskID, c.PR.Number)
		}
		defer s.release(mergeClaim(req.TaskID))
		// A ready may have replaced the card before the claim was ours;
		// merging on the stale one would act on what the coder withdrew.
		if err := s.refuseUnlessOpen(ctx, req.ID); err != nil {
			return nil, err
		}
		if err := s.callGH(ctx, func(ctx context.Context) error { return pr.Merge(ctx, s.gh, c.PR.URL, c.Head) }); err != nil {
			return nil, fmt.Errorf("merge PR #%d (the card is still open): %w", c.PR.Number, err)
		}
		step = s.awaitMerge(req.TaskID, c.PR.Number)
	case *request.Close:
		if a.Option != request.OptionClose {
			break
		}
		if !s.claim(closeClaim(req.TaskID)) {
			return nil, validate.Errorf("%s is busy: a check is being added or it is closing; try again", req.TaskID)
		}
		defer s.release(closeClaim(req.TaskID))
		// A ready may have cancelled the card and moved the task on before
		// the claim was ours; closing on the stale card would tear it down.
		if err := s.refuseUnlessOpen(ctx, req.ID); err != nil {
			return nil, err
		}
		if err := s.refuseWhileValidating(ctx, req.TaskID); err != nil {
			return nil, err
		}
		var err error
		if step, err = s.closeTask(ctx, req.TaskID, closeOptions{card: req.ID, comment: c.CommentFor(a)}); err != nil {
			return nil, fmt.Errorf("close %s (the card is still open): %w", req.TaskID, err)
		}
	}
	if note := cardNote(shape, a); note != "" {
		body := cardNoteMessage(shape.Title(), shape.Choices()[a.Option-1], note)
		send := func(ctx context.Context, tx store.Tx) error {
			return s.Queue(ctx, tx, store.Message{TaskID: req.TaskID, Role: store.SessionRoleMain, Kind: MessageCardNote, Body: body})
		}
		if step == nil {
			step = send
		} else {
			step = then(step, send)
		}
	}
	answered, err := s.recordAnswer(ctx, req.ID, a, step)
	if err != nil {
		return nil, err
	}
	slog.Info("Ben answered a PR card", "task", req.TaskID, "type", req.Type, "option", a.Option, "picks", a.Picks)
	return answered, nil
}

// refuseUnlessOpen refuses a card that is no longer open, read afresh: one
// a ready cancelled after Answer read it.
func (s *Service) refuseUnlessOpen(ctx context.Context, id string) error {
	cur, err := s.store.GetRequest(ctx, id)
	if err != nil {
		return err
	}
	if cur.State != store.RequestOpen {
		return validate.Errorf("%s is already %s", id, cur.State)
	}
	return nil
}

// mergeClaim is held while Ben's merge answer re-reads its card and asks
// GitHub to merge; a ready waits for it.
func mergeClaim(taskID string) string { return "merge:" + taskID }

// cardNote is what Ben wrote on a PR card for the coder: his text on any
// option but the one hopper acts on. A close card's text with Close is the
// comment for the ticket, not a note.
func cardNote(shape request.Shape, a request.Answer) string {
	text := strings.TrimSpace(a.Text)
	switch shape.(type) {
	case *request.Reviewers:
		if a.Option == request.OptionRequestReviewers {
			return ""
		}
	case *request.Merge:
		if a.Option == request.OptionMerge {
			return ""
		}
	case *request.Close:
		if a.Option == request.OptionClose {
			return ""
		}
	}
	return text
}

func (s *Service) callGH(ctx context.Context, call func(context.Context) error) error {
	if s.gh == nil {
		return errNoGH
	}
	ctx, cancel := context.WithTimeout(ctx, ghCallTimeout)
	defer cancel()
	return call(ctx)
}

// recordAnswer records a as the answer to request id, with then's writes, in
// one transaction. A request answered meanwhile is refused.
func (s *Service) recordAnswer(ctx context.Context, id string, a request.Answer, then checkpointStep) (*store.Request, error) {
	answer, err := json.Marshal(a)
	if err != nil {
		return nil, fmt.Errorf("encode answer: %w", err)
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
		if then != nil {
			if err := then(ctx, tx); err != nil {
				return err
			}
		}
		now := s.now()
		answered, err = tx.UpdateRequest(ctx, id, store.EventRequestAnswered, func(r *store.Request) error {
			r.State = store.RequestAnswered
			r.Answer = answer
			r.AnsweredAt = now
			return nil
		})
		return err
	})
	return answered, err
}

// answerNoPR sends the coder to open the PR again on Send, and starts the
// count of idle polls over.
func (s *Service) answerNoPR(ctx context.Context, taskID string, option int) error {
	if option != optionSend {
		return nil
	}
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if p, err := s.store.GetPR(ctx, taskID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	} else if p != nil && p.State != store.PRClosed {
		return fmt.Errorf("%w: PR #%d is %s; nothing was sent, and the next look at GitHub retires the question",
			validate.ErrInvalid, p.Number, p.State)
	}
	s.mu.Lock()
	delete(s.idlePolls, taskID)
	s.mu.Unlock()
	return s.store.InTx(ctx, func(tx store.Tx) error {
		return s.Queue(ctx, tx, store.Message{
			TaskID: taskID, Role: store.SessionRoleMain, Kind: MessageOpenPR, Body: openPRAgainMessage(s.ticketFor(ctx, *t)),
		})
	})
}
