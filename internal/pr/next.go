package pr

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// StepKind is what Next decides: a wait the task holds, or a card for Ben.
type StepKind string

const (
	WaitCI        StepKind = "wait ci"
	AskCIFailed   StepKind = "ask ci_failed"
	AskReviewers  StepKind = "ask reviewers"
	WaitReviewers StepKind = "wait reviewers"
	AskMerge      StepKind = "ask merge"
	WaitMerge     StepKind = "wait merge"
	AskClose      StepKind = "ask close"
	AskNoPR       StepKind = "ask no_pr"
	AskPRComments StepKind = "ask pr_comments"
	SendRebase    StepKind = "send rebase"
	AskConflict   StepKind = "ask conflict"
)

// Why is why a reviewers card is raised.
type Why string

const (
	// WhyFirst: the PR is open and nobody has been asked.
	WhyFirst Why = "first"
	// WhyDeferred: reviewbot looked and deferred to a person.
	WhyDeferred Why = "reviewbot_deferred"
	// WhyRequired: GitHub still wants a review nobody has been asked for,
	// after reviewbot approved or someone else reviewed.
	WhyRequired Why = "review_required"
	// WhyAgain: on a plan's ticket, the coder pushed since reviewbot's last
	// verdict, and reviewbot is asked to review the new head.
	WhyAgain Why = "reviewbot_again"
	// WhyStuck: on a plan's ticket, reviewbot still requests changes after
	// the coder answered it StuckRounds times.
	WhyStuck Why = "reviewbot_stuck"
)

// StuckRounds is how many times the coder answers reviewbot's change
// requests, on a plan's ticket, before Ben is asked to pick a person.
const StuckRounds = 2

// ForBen is whether a reviewers card for why waits for Ben even when hopper
// picks reviewers on its own: on a plan's ticket, hopper asks only
// reviewbot, and these are the times it cannot.
func ForBen(why Why) bool {
	switch why {
	case WhyStuck, WhyDeferred, WhyRequired:
		return true
	}
	return false
}

// Step is one thing Next decided. Key names an ask, so the same card is
// raised once: hopper skips an ask whose key a card of the task already has.
type Step struct {
	Kind StepKind
	Key  string
	Why  Why
}

// Policy is the repo's settings: whether Ben picks reviewers on every PR or
// only when GitHub requires a review, and whether reviewbot reviews it; and
// the task's: whether hopper merges without asking Ben, and whether it is a
// plan's ticket, whose PR reviewbot alone reviews when the repo has it.
type Policy struct {
	SkipReviewers bool
	Reviewbot     bool
	AutoMerge     bool
	InPlan        bool
}

// Stored is what hopper has recorded about the task's PR.
type Stored struct {
	// Asked holds the key of every card raised for the task, open or answered.
	Asked map[string]bool
	// Open holds the kinds of the task's open cards.
	Open map[StepKind]bool
	// MergeChosen is Ben having answered a merge card with merge.
	MergeChosen bool
	// IdlePolls counts the polls in a row that found no PR while the coder
	// was idle; Sends counts the times the coder was sent to open one.
	IdlePolls int
	Sends     int
	// Noted holds the IDs of the comments and failing checks hopper has
	// made notes of.
	Noted map[string]bool
	// CoderIdle is the coder having no turn running and nothing queued, and
	// LocalHead the commit its worktree is at.
	CoderIdle bool
	LocalHead string
	// Rebased holds the PR heads the coder was sent to rebase at.
	Rebased map[string]bool
	// ReviewbotRounds are reviewbot's unsettled rounds as the last look
	// recorded them.
	ReviewbotRounds Rounds
}

// Rounds are the heads reviewbot requested changes on since it last
// approved, and when that approval was given: reviews before it never count
// again, though GitHub may since show it dismissed.
type Rounds struct {
	Heads []string
	Since time.Time
}

// IdlePollsForNoPR is how many idle polls without a PR raise no_pr.
const IdlePollsForNoPR = 2

// Next is what follows from GitHub's answer, now, given what hopper
// recorded, prev. A zero now (no number) is a branch with no PR. Readiness is
// GitHub's (mergeStateStatus, reviewDecision): hopper keeps no copy of
// branch rules, code owners or what reviewbot may approve.
func Next(prev Stored, now Status, p Policy) []Step {
	var steps []Step
	ask := func(kind StepKind, key string, why Why) {
		if prev.Asked[key] || prev.Open[kind] {
			return
		}
		steps = append(steps, Step{Kind: kind, Key: key, Why: why})
	}
	if now.Number == 0 || now.State == Closed {
		if prev.IdlePolls >= IdlePollsForNoPR {
			ask(AskNoPR, "no_pr:"+strconv.Itoa(prev.Sends), "")
		}
		return steps
	}
	number := strconv.Itoa(now.Number)
	if now.State == Merged {
		ask(AskClose, "close:"+number, "")
		return steps
	}
	switch now.CI {
	case CIPending:
		steps = append(steps, Step{Kind: WaitCI})
	case CIFailing:
		// A note per failing check: the card is raised, or the new ones join
		// the open one, whenever a check fails that has no note yet.
		if slices.ContainsFunc(now.Failing, func(c Check) bool { return !prev.Noted[c.ID] }) {
			steps = append(steps, Step{Kind: AskCIFailed, Key: CIFailedKey(now.HeadSHA)})
		}
	}
	if slices.ContainsFunc(now.Comments, func(c Comment) bool { return !prev.Noted[c.ID] }) {
		steps = append(steps, Step{Kind: AskPRComments, Key: "pr_comments"})
	}
	// One rebase attempt per head, made only when the coder is idle and
	// GitHub has its branch as it is locally; still in conflict at a head
	// tried, Ben is asked.
	if now.Mergeable == MergeableConflict && prev.CoderIdle && prev.LocalHead == now.HeadSHA {
		if prev.Rebased[now.HeadSHA] {
			ask(AskConflict, ConflictKey(now.HeadSHA), "")
		} else {
			steps = append(steps, Step{Kind: SendRebase, Key: "rebase:" + now.HeadSHA})
		}
	}
	if now.Picked() {
		steps = append(steps, Step{Kind: WaitReviewers})
	} else if why, key := ReviewersAsk(now, p, ReviewbotRounds(prev.ReviewbotRounds, now.Reviews)); why != "" {
		ask(AskReviewers, key, why)
	}
	switch {
	case prev.MergeChosen:
		steps = append(steps, Step{Kind: WaitMerge})
	case CanMerge(now.MergeState):
		ask(AskMerge, "merge:"+now.HeadSHA, "")
	}
	return steps
}

// Picked reports whether someone was asked for a review beyond the code
// owners GitHub requests by itself: a CODEOWNERS rule such as
// `* @column/core-eng` must not read as Ben's pick and skip his card.
func (s Status) Picked() bool {
	return slices.ContainsFunc(s.Requested, func(who string) bool { return !slices.Contains(s.CodeOwners, who) })
}

// CanMerge reports whether GitHub's mergeStateStatus lets the PR merge
// now: CLEAN, or with only hooks or checks that are not required pending.
func CanMerge(mergeState string) bool {
	switch strings.ToUpper(mergeState) {
	case "CLEAN", "HAS_HOOKS", "UNSTABLE":
		return true
	}
	return false
}

// CIFailedKey is the ask key of the ci_failed question about head.
func CIFailedKey(head string) string { return "ci_failed:" + head }

// ConflictKey is the ask key of the conflict question about head.
func ConflictKey(head string) string { return "conflict:" + head }

// ReviewersAsk is why Ben should pick reviewers now, with the ask key of the
// occasion, or "" when he should not. Nobody is waited on here. A reviewbot
// deferral stands until someone reviews after it. rounds are reviewbot's
// unsettled rounds (ReviewbotRounds).
func ReviewersAsk(now Status, p Policy, rounds Rounds) (Why, string) {
	why, key := reviewersWhy(now, p, rounds)
	if why == "" {
		return "", ""
	}
	return why, "reviewers:" + strconv.Itoa(now.Number) + ":" + key
}

func reviewersWhy(now Status, p Policy, rounds Rounds) (Why, string) {
	required := now.ReviewDecision == "REVIEW_REQUIRED"
	if ReviewSettled(now, p, rounds) {
		return "", ""
	}
	if reviewbotOnly(p) {
		return reviewbotWhy(now, required, rounds)
	}
	if p.SkipReviewers && !required {
		return "", ""
	}
	var latest *Review
	others := 0
	for i, r := range now.Reviews {
		if r.Author == now.Author {
			continue
		}
		others++
		if latest == nil || !r.At.Before(latest.At) {
			latest = &now.Reviews[i]
		}
	}
	bot := lastBy(now.Reviews, ReviewbotLogin)
	switch {
	case bot != nil && deferred(*bot) && bot == latest:
		return WhyDeferred, "deferred:" + stamp(*bot)
	case others == 0:
		return WhyFirst, "first"
	case required:
		return WhyRequired, "required:" + stamp(*latest)
	}
	return "", ""
}

// reviewbotOnly is a plan's ticket in a repo with reviewbot: reviewbot alone
// reviews its PR unless it cannot.
func reviewbotOnly(p Policy) bool { return p.InPlan && p.Reviewbot }

// reviewbotWhy is reviewersWhy under reviewbotOnly: reviewbot reviews every
// head the coder pushes, and Ben is asked only when it defers, is stuck, or
// approved and GitHub still wants a person. Its standing verdict counts, not
// a comment it left after it; others' reviews do not count, since their
// comments reach the coder all the same.
func reviewbotWhy(now Status, required bool, rounds Rounds) (Why, string) {
	latest := lastBy(now.Reviews, ReviewbotLogin)
	if latest == nil {
		return WhyFirst, "first"
	}
	if deferred(*latest) {
		return WhyDeferred, "deferred:" + stamp(*latest)
	}
	verdict := verdictOf(now.Reviews, ReviewbotLogin)
	if verdict == nil {
		return "", ""
	}
	if len(rounds.Heads) > StuckRounds && verdict.State != "APPROVED" {
		// Stuck stands, a dismissal of reviewbot's change request among it,
		// until reviewbot approves: Ben's pick reviews from here.
		return WhyStuck, "stuck:" + rounds.Heads[len(rounds.Heads)-1]
	}
	moved := verdict.Commit != "" && verdict.Commit != now.HeadSHA
	switch verdict.State {
	case "CHANGES_REQUESTED":
		if moved {
			return WhyAgain, "again:" + now.HeadSHA
		}
	case "DISMISSED":
		// A push, or a person, dismissed reviewbot's verdict: it reviews
		// again, once per dismissal, even at a head it was asked about.
		return WhyAgain, "again:" + now.HeadSHA + ":dismissed:" + stamp(*verdict)
	case "APPROVED":
		if moved && required {
			return WhyAgain, "again:" + now.HeadSHA
		}
		if required {
			return WhyRequired, "required:" + stamp(*verdict)
		}
	}
	return "", ""
}

// ReviewbotRounds are reviewbot's unsettled rounds: stored, what earlier
// looks recorded, with the change requests reviews show since its last
// approval. An approval newer than the stored one starts the count again.
func ReviewbotRounds(stored Rounds, reviews []Review) Rounds {
	rounds := Rounds{Heads: slices.Clone(stored.Heads), Since: stored.Since}
	sorted := slices.Clone(reviews)
	slices.SortStableFunc(sorted, func(a, b Review) int { return a.At.Compare(b.At) })
	for _, r := range sorted {
		if !strings.EqualFold(r.Author, ReviewbotLogin) || !r.At.After(rounds.Since) {
			continue
		}
		switch r.State {
		case "APPROVED":
			rounds = Rounds{Since: r.At}
		case "CHANGES_REQUESTED":
			if head := cmp.Or(r.Commit, stamp(r)); !slices.Contains(rounds.Heads, head) {
				rounds.Heads = append(rounds.Heads, head)
			}
		}
	}
	return rounds
}

// ReviewPassed is the review a plan's ticket needs before hopper merges it,
// under reviewbotOnly: nobody's standing verdict requests changes, and
// reviewbot approved, or a person approved after reviewbot deferred or got
// stuck, later than reviewbot's last review. GitHub's own rules still decide
// whether the PR can merge. Outside reviewbotOnly, GitHub's rules alone
// decide, and it is always true.
func ReviewPassed(now Status, p Policy, rounds Rounds) bool {
	if !reviewbotOnly(p) {
		return true
	}
	latest := lastBy(now.Reviews, ReviewbotLogin)
	handedOver := false
	for author, r := range latestReviews(now.Reviews, true) {
		switch {
		case author == now.Author:
		case r.State == "CHANGES_REQUESTED":
			return false
		case r.State == "APPROVED" && !strings.EqualFold(author, ReviewbotLogin):
			handedOver = handedOver || latest != nil && r.At.After(latest.At)
		}
	}
	if v := verdictOf(now.Reviews, ReviewbotLogin); v != nil && v.State == "APPROVED" {
		return true
	}
	exception := latest != nil && deferred(*latest) || len(rounds.Heads) > StuckRounds
	return exception && handedOver
}

// ReviewSettled is GitHub having the PR approved, or letting it merge now
// with no review asked of it while Ben decides the merge: there is nobody
// left for Ben to pick, and an open reviewers card is moot. Under an
// automatic merge an unreviewed PR still waits on Ben's pick. Under
// reviewbotOnly, the review must also have passed: a person's approval
// before reviewbot looked does not settle it.
func ReviewSettled(now Status, p Policy, rounds Rounds) bool {
	if !ReviewPassed(now, p, rounds) {
		return false
	}
	switch now.ReviewDecision {
	case "APPROVED":
		return true
	case "REVIEW_REQUIRED", "CHANGES_REQUESTED":
		return false
	}
	return !p.AutoMerge && CanMerge(now.MergeState)
}

// verdictOf is author's standing verdict: their last review that approves,
// requests changes or was dismissed, leaving out comments.
func verdictOf(reviews []Review, author string) *Review {
	var last *Review
	for i, r := range reviews {
		if !strings.EqualFold(r.Author, author) || r.State == "COMMENTED" || r.State == "PENDING" {
			continue
		}
		if last == nil || !r.At.Before(last.At) {
			last = &reviews[i]
		}
	}
	return last
}

func lastBy(reviews []Review, author string) *Review {
	var last *Review
	for i, r := range reviews {
		if strings.EqualFold(r.Author, author) && (last == nil || !r.At.Before(last.At)) {
			last = &reviews[i]
		}
	}
	return last
}

// deferred is reviewbot's comment that hands the PR to a person.
func deferred(r Review) bool {
	return r.State == "COMMENTED" && strings.HasPrefix(strings.TrimSpace(r.Body), "Deferring")
}

func stamp(r Review) string {
	return r.Author + "@" + strconv.FormatInt(r.At.Unix(), 10)
}
