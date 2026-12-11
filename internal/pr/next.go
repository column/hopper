package pr

import (
	"slices"
	"strconv"
	"strings"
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
)

// Step is one thing Next decided. Key names an ask, so the same card is
// raised once: hopper skips an ask whose key a card of the task already has.
type Step struct {
	Kind StepKind
	Key  string
	Why  Why
}

// Policy is the repo's settings: whether Ben picks reviewers on every PR or
// only when GitHub requires a review, and whether reviewbot reviews it; and
// the task's: whether hopper merges without asking Ben.
type Policy struct {
	SkipReviewers bool
	Reviewbot     bool
	AutoMerge     bool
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
	} else if why, key := reviewersWhy(now, p); why != "" {
		ask(AskReviewers, "reviewers:"+number+":"+key, why)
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

// reviewersWhy is why Ben should pick reviewers now, with a key for the
// occasion, or "" when he should not. Nobody is waited on here. A reviewbot
// deferral stands until someone reviews after it.
func reviewersWhy(now Status, p Policy) (Why, string) {
	required := now.ReviewDecision == "REVIEW_REQUIRED"
	if ReviewSettled(now, p) || p.SkipReviewers && !required {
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

// ReviewSettled is GitHub having the PR approved, or letting it merge now
// with no review asked of it while Ben decides the merge: there is nobody
// left for Ben to pick, and an open reviewers card is moot. Under an
// automatic merge an unreviewed PR still waits on Ben's pick.
func ReviewSettled(now Status, p Policy) bool {
	switch now.ReviewDecision {
	case "APPROVED":
		return true
	case "REVIEW_REQUIRED", "CHANGES_REQUESTED":
		return false
	}
	return !p.AutoMerge && CanMerge(now.MergeState)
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
