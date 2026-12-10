package pr

import (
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
// only when GitHub requires a review, and whether reviewbot reviews it.
type Policy struct {
	SkipReviewers bool
	Reviewbot     bool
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
		ask(AskCIFailed, CIFailedKey(now.HeadSHA), "")
	}
	if len(now.Requested) > 0 {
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

// reviewersWhy is why Ben should pick reviewers now, with a key for the
// occasion, or "" when he should not. Nobody is waited on here. A reviewbot
// deferral stands until someone reviews after it.
func reviewersWhy(now Status, p Policy) (Why, string) {
	required := now.ReviewDecision == "REVIEW_REQUIRED"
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
