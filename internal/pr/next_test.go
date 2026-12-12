package pr

import (
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestNext(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	open := func(f func(*Status)) Status {
		s := Status{Number: 7, URL: "https://github.com/column/hopper/pull/7", Author: "ben", State: Open, HeadSHA: "abc",
			MergeState: "BLOCKED", CI: CIPassing}
		if f != nil {
			f(&s)
		}
		return s
	}
	review := func(author, state, body string, at time.Duration) Review {
		return Review{Author: author, State: state, Body: body, At: t0.Add(at)}
	}
	ask := Policy{Reviewbot: true}
	skip := Policy{SkipReviewers: true}
	build := Check{ID: "check:1", Name: "build"}
	lint := Check{ID: "check:2", Name: "lint"}
	comment := Comment{ID: "comment:9", Author: "alice", Body: "Why not reuse the cursor?"}
	noted := func(ids ...string) Stored {
		s := Stored{Noted: map[string]bool{}}
		for _, id := range ids {
			s.Noted[id] = true
		}
		return s
	}
	asked := func(keys ...string) Stored {
		s := Stored{Asked: map[string]bool{}}
		for _, k := range keys {
			s.Asked[k] = true
		}
		return s
	}

	tests := []struct {
		name string
		prev Stored
		now  Status
		p    Policy
		want []Step
	}{
		{name: "no PR, coder busy", now: Status{}, p: ask},
		{name: "no PR, one idle poll", prev: Stored{IdlePolls: 1}, now: Status{}, p: ask},
		{
			name: "no PR, two idle polls", prev: Stored{IdlePolls: 2}, now: Status{}, p: ask,
			want: []Step{{Kind: AskNoPR, Key: "no_pr:0"}},
		},
		{name: "no PR, Ben said leave it", prev: Stored{IdlePolls: 5, Asked: map[string]bool{"no_pr:0": true}}, now: Status{}, p: ask},
		{
			name: "no PR after the coder was sent again", prev: Stored{IdlePolls: 2, Sends: 1, Asked: map[string]bool{"no_pr:0": true}}, p: ask,
			want: []Step{{Kind: AskNoPR, Key: "no_pr:1"}},
		},
		{
			name: "closed without merging is no PR", prev: Stored{IdlePolls: 2}, now: open(func(s *Status) { s.State = Closed }), p: ask,
			want: []Step{{Kind: AskNoPR, Key: "no_pr:0"}},
		},
		{
			name: "checks running, nobody asked", now: open(func(s *Status) { s.CI = CIPending }), p: ask,
			want: []Step{{Kind: WaitCI}, {Kind: AskReviewers, Key: "reviewers:7:first", Why: WhyFirst}},
		},
		{
			name: "checks running, repo skips reviewers", now: open(func(s *Status) { s.CI = CIPending }), p: skip,
			want: []Step{{Kind: WaitCI}},
		},
		{
			name: "a check failed", now: open(func(s *Status) { s.CI, s.Failing = CIFailing, []Check{build} }), p: skip,
			want: []Step{{Kind: AskCIFailed, Key: "ci_failed:abc"}},
		},
		{
			name: "a check failed that has a note", prev: noted("check:1"),
			now: open(func(s *Status) { s.CI, s.Failing = CIFailing, []Check{build} }), p: skip,
		},
		{
			name: "another check failed at the same head", prev: noted("check:1"),
			now: open(func(s *Status) { s.CI, s.Failing = CIFailing, []Check{build, lint} }), p: skip,
			want: []Step{{Kind: AskCIFailed, Key: "ci_failed:abc"}},
		},
		{
			name: "a check failed at a new head", prev: noted("check:1"),
			now: open(func(s *Status) {
				s.CI, s.HeadSHA, s.Failing = CIFailing, "def", []Check{{ID: "check:3", Name: "build"}}
			}), p: skip,
			want: []Step{{Kind: AskCIFailed, Key: "ci_failed:def"}},
		},
		{
			name: "a new comment", now: open(func(s *Status) { s.Comments = []Comment{comment} }), p: skip,
			want: []Step{{Kind: AskPRComments, Key: "pr_comments"}},
		},
		{
			name: "a comment that has a note", prev: noted("comment:9"),
			now: open(func(s *Status) { s.Comments = []Comment{comment} }), p: skip,
		},
		{
			name: "a conflict while the coder works", prev: Stored{LocalHead: "abc"},
			now: open(func(s *Status) { s.Mergeable = MergeableConflict }), p: skip,
		},
		{
			name: "a conflict with commits GitHub has not seen", prev: Stored{CoderIdle: true, LocalHead: "fff"},
			now: open(func(s *Status) { s.Mergeable = MergeableConflict }), p: skip,
		},
		{
			name: "a conflict, coder idle at the PR head", prev: Stored{CoderIdle: true, LocalHead: "abc"},
			now: open(func(s *Status) { s.Mergeable = MergeableConflict }), p: skip,
			want: []Step{{Kind: SendRebase, Key: "rebase:abc"}},
		},
		{
			name: "still in conflict at the head tried", prev: Stored{CoderIdle: true, LocalHead: "abc", Rebased: map[string]bool{"abc": true}},
			now: open(func(s *Status) { s.Mergeable = MergeableConflict }), p: skip,
			want: []Step{{Kind: AskConflict, Key: "conflict:abc"}},
		},
		{
			name: "still in conflict, Ben already asked", prev: Stored{CoderIdle: true, LocalHead: "abc", Rebased: map[string]bool{"abc": true},
				Asked: map[string]bool{"conflict:abc": true}},
			now: open(func(s *Status) { s.Mergeable = MergeableConflict }), p: skip,
		},
		{
			name: "in conflict at a new head after the rebase", prev: Stored{CoderIdle: true, LocalHead: "def", Rebased: map[string]bool{"abc": true}},
			now: open(func(s *Status) { s.Mergeable, s.HeadSHA = MergeableConflict, "def" }), p: skip,
			want: []Step{{Kind: SendRebase, Key: "rebase:def"}},
		},
		{
			name: "reviewers card already open", prev: Stored{Open: map[StepKind]bool{AskReviewers: true}}, now: open(nil), p: ask,
		},
		{
			name: "Ben picked nobody", prev: asked("reviewers:7:first"), now: open(nil), p: ask,
		},
		{
			name: "only CODEOWNERS asked: Ben picks", now: open(func(s *Status) {
				s.Requested, s.CodeOwners = []string{"column/core-eng"}, []string{"column/core-eng"}
			}), p: ask,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:first", Why: WhyFirst}},
		},
		{
			name: "Ben picked beside CODEOWNERS", prev: asked("reviewers:7:first"), now: open(func(s *Status) {
				s.Requested, s.CodeOwners = []string{"column/core-eng", "alice"}, []string{"column/core-eng"}
			}), p: ask,
			want: []Step{{Kind: WaitReviewers}},
		},
		{
			name: "someone asked has not answered", prev: asked("reviewers:7:first"),
			now: open(func(s *Status) { s.Requested = []string{ReviewbotLogin} }), p: ask,
			want: []Step{{Kind: WaitReviewers}},
		},
		{
			name: "reviewbot deferred", prev: asked("reviewers:7:first"),
			now: open(func(s *Status) {
				s.ReviewDecision = "REVIEW_REQUIRED"
				s.Reviews = []Review{review(ReviewbotLogin, "COMMENTED", "Deferring to a person: touches the ledger.", time.Minute)}
			}), p: ask,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:deferred:column-reviewbot@1796817660", Why: WhyDeferred}},
		},
		{
			name: "a person reviewed after the deferral, GitHub still wants a code owner",
			prev: asked("reviewers:7:first", "reviewers:7:deferred:column-reviewbot@1796817660"),
			now: open(func(s *Status) {
				s.ReviewDecision = "REVIEW_REQUIRED"
				s.Reviews = []Review{
					review(ReviewbotLogin, "COMMENTED", "Deferring to a person.", time.Minute),
					review("alice", "APPROVED", "", 2*time.Minute),
				}
			}), p: ask,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:required:alice@1796817720", Why: WhyRequired}},
		},
		{
			name: "a person approved after the deferral and that is enough",
			prev: asked("reviewers:7:first", "reviewers:7:deferred:column-reviewbot@1796817660"),
			now: open(func(s *Status) {
				s.ReviewDecision, s.MergeState = "APPROVED", "CLEAN"
				s.Reviews = []Review{
					review(ReviewbotLogin, "COMMENTED", "Deferring to a person.", time.Minute),
					review("alice", "APPROVED", "", 2*time.Minute),
				}
			}), p: ask,
			want: []Step{{Kind: AskMerge, Key: "merge:abc"}},
		},
		{
			name: "reviewbot deferred, repo skips reviewers, no review required",
			now: open(func(s *Status) {
				s.Reviews = []Review{review(ReviewbotLogin, "COMMENTED", "Deferring.", time.Minute)}
			}), p: skip,
		},
		{
			name: "reviewbot approved, GitHub still wants a code owner", prev: asked("reviewers:7:first"),
			now: open(func(s *Status) {
				s.ReviewDecision = "REVIEW_REQUIRED"
				s.Reviews = []Review{review(ReviewbotLogin, "APPROVED", "", time.Minute)}
			}), p: ask,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:required:column-reviewbot@1796817660", Why: WhyRequired}},
		},
		{
			name: "reviewbot approved and that is enough", prev: asked("reviewers:7:first"),
			now: open(func(s *Status) {
				s.ReviewDecision, s.MergeState = "APPROVED", "CLEAN"
				s.Reviews = []Review{review(ReviewbotLogin, "APPROVED", "", time.Minute)}
			}), p: ask,
			want: []Step{{Kind: AskMerge, Key: "merge:abc"}},
		},
		{
			name: "repo skips reviewers but GitHub requires one", now: open(func(s *Status) { s.ReviewDecision = "REVIEW_REQUIRED" }), p: skip,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:first", Why: WhyFirst}},
		},
		{
			name: "the author's own comment is not a review", now: open(func(s *Status) {
				s.Reviews = []Review{review("ben", "COMMENTED", "note to self", time.Minute)}
			}), p: ask,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:first", Why: WhyFirst}},
		},
		{
			name: "mergeable with no review required: no reviewers card beside the merge card", now: open(func(s *Status) { s.MergeState = "CLEAN" }), p: ask,
			want: []Step{{Kind: AskMerge, Key: "merge:abc"}},
		},
		{
			name: "approved by a code owner before anyone was picked", now: open(func(s *Status) {
				s.ReviewDecision, s.MergeState = "APPROVED", "BEHIND"
				s.Reviews = []Review{review("alice", "APPROVED", "", time.Minute)}
			}), p: ask,
		},
		{
			name: "mergeable, repo skips reviewers", now: open(func(s *Status) { s.MergeState = "CLEAN" }), p: skip,
			want: []Step{{Kind: AskMerge, Key: "merge:abc"}},
		},
		{
			name: "mergeable with a check that is not required failing", now: open(func(s *Status) { s.MergeState = "UNSTABLE" }), p: skip,
			want: []Step{{Kind: AskMerge, Key: "merge:abc"}},
		},
		{
			name: "behind the base branch", now: open(func(s *Status) { s.MergeState = "BEHIND" }), p: skip,
		},
		{
			name: "Ben said not yet at this head", prev: asked("merge:abc"), now: open(func(s *Status) { s.MergeState = "CLEAN" }), p: skip,
		},
		{
			name: "Ben said not yet, then a new head", prev: asked("merge:abc"),
			now: open(func(s *Status) { s.MergeState, s.HeadSHA = "CLEAN", "def" }), p: skip,
			want: []Step{{Kind: AskMerge, Key: "merge:def"}},
		},
		{
			name: "Ben chose merge, GitHub has not shown it", prev: Stored{MergeChosen: true, Asked: map[string]bool{"merge:abc": true}},
			now: open(func(s *Status) { s.MergeState = "CLEAN" }), p: skip,
			want: []Step{{Kind: WaitMerge}},
		},
		{
			name: "merged", prev: Stored{MergeChosen: true}, now: open(func(s *Status) { s.State, s.CI = Merged, CIPending }), p: ask,
			want: []Step{{Kind: AskClose, Key: "close:7"}},
		},
		{
			name: "merged, close card raised", prev: asked("close:7"), now: open(func(s *Status) { s.State = Merged }), p: ask,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Next(tt.prev, tt.now, tt.p)
			if !slices.Equal(got, tt.want) {
				t.Errorf("Next =\n  %+v\nwant\n  %+v", got, tt.want)
			}
		})
	}
}

func TestApprovals(t *testing.T) {
	t0 := time.Now()
	s := Status{Reviews: []Review{
		{Author: "a", State: "CHANGES_REQUESTED", At: t0},
		{Author: "a", State: "APPROVED", At: t0.Add(time.Minute)},
		{Author: "a", State: "COMMENTED", At: t0.Add(2 * time.Minute)},
		{Author: "b", State: "APPROVED", At: t0},
		{Author: "b", State: "CHANGES_REQUESTED", At: t0.Add(time.Minute)},
		{Author: "c", State: "COMMENTED", At: t0},
	}}
	if got := s.Approvals(); !slices.Equal(got, []string{"a"}) {
		t.Errorf("Approvals = %v, want [a]", got)
	}
	s.Author = "c"
	s.Reviews = append(s.Reviews, Review{Author: "c", State: "APPROVED", At: t0.Add(time.Hour)}, Review{Author: "d", State: "DISMISSED", At: t0})
	want := []Review{{Author: "a", State: "APPROVED"}, {Author: "b", State: "CHANGES_REQUESTED"}}
	if got := s.Verdicts(); !slices.Equal(got, want) {
		t.Errorf("Verdicts = %v, want %v", got, want)
	}
}

func TestNextPlanReviewbot(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	open := func(head, decision string, reviews ...Review) Status {
		return Status{Number: 7, Author: "ben", State: Open, HeadSHA: head, MergeState: "BLOCKED", CI: CIPassing,
			ReviewDecision: decision, Reviews: reviews}
	}
	bot := func(state, commit string, at time.Duration) Review {
		return Review{Author: ReviewbotLogin, State: state, Commit: commit, At: t0.Add(at)}
	}
	person := func(state string, at time.Duration) Review {
		return Review{Author: "alice", State: state, At: t0.Add(at)}
	}
	plan := Policy{Reviewbot: true, InPlan: true, AutoMerge: true}
	stamp3 := "column-reviewbot@" + strconv.FormatInt(t0.Add(3*time.Minute).Unix(), 10)
	withRounds := func(s Stored, heads ...string) Stored {
		s.ReviewbotRounds = Rounds{Heads: heads}
		return s
	}

	tests := []struct {
		name string
		prev Stored
		now  Status
		p    Policy
		want []Step
	}{
		{
			name: "nobody asked yet", now: open("a", "REVIEW_REQUIRED"), p: plan,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:first", Why: WhyFirst}},
		},
		{
			name: "a person approved before reviewbot looked: reviewbot is still asked", now: open("a", "APPROVED", person("APPROVED", 0)), p: plan,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:first", Why: WhyFirst}},
		},
		{
			name: "reviewbot requested changes, coder not pushed yet", prev: asked("reviewers:7:first"),
			now: open("a", "CHANGES_REQUESTED", bot("CHANGES_REQUESTED", "a", time.Minute)), p: plan,
		},
		{
			name: "coder pushed an answer: reviewbot again", prev: asked("reviewers:7:first"),
			now: open("b", "CHANGES_REQUESTED", bot("CHANGES_REQUESTED", "a", time.Minute)), p: plan,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:again:b", Why: WhyAgain}},
		},
		{
			name: "a comment after its change request does not hide it", prev: asked("reviewers:7:first"),
			now: open("b", "CHANGES_REQUESTED", bot("CHANGES_REQUESTED", "a", time.Minute), bot("COMMENTED", "a", 2*time.Minute)), p: plan,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:again:b", Why: WhyAgain}},
		},
		{
			name: "second round still changes requested, coder pushed again", prev: asked("reviewers:7:first", "reviewers:7:again:b"),
			now: open("c", "CHANGES_REQUESTED", bot("CHANGES_REQUESTED", "a", time.Minute), bot("CHANGES_REQUESTED", "b", 2*time.Minute)), p: plan,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:again:c", Why: WhyAgain}},
		},
		{
			name: "two answered rounds and still changes requested: stuck", prev: asked("reviewers:7:first", "reviewers:7:again:b", "reviewers:7:again:c"),
			now: open("c", "CHANGES_REQUESTED", bot("CHANGES_REQUESTED", "a", time.Minute), bot("CHANGES_REQUESTED", "b", 2*time.Minute),
				bot("CHANGES_REQUESTED", "c", 3*time.Minute)), p: plan,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:stuck:c", Why: WhyStuck}},
		},
		{
			name: "rounds GitHub no longer shows still count", prev: withRounds(asked("reviewers:7:first"), "a", "b"),
			now: open("c", "CHANGES_REQUESTED", bot("CHANGES_REQUESTED", "c", 3*time.Minute)), p: plan,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:stuck:c", Why: WhyStuck}},
		},
		{
			name: "an approval starts the count again", prev: withRounds(asked("reviewers:7:first"), "a", "b"),
			now: open("d", "CHANGES_REQUESTED", bot("CHANGES_REQUESTED", "a", time.Minute), bot("CHANGES_REQUESTED", "b", 2*time.Minute),
				bot("APPROVED", "c", 3*time.Minute), bot("CHANGES_REQUESTED", "d", 4*time.Minute)), p: plan,
		},
		{
			name: "a dismissed approval does not bring the rounds before it back",
			prev: Stored{Asked: map[string]bool{"reviewers:7:first": true}, ReviewbotRounds: Rounds{Since: t0.Add(3 * time.Minute)}},
			now: open("d", "CHANGES_REQUESTED", bot("CHANGES_REQUESTED", "a", time.Minute), bot("CHANGES_REQUESTED", "b", 2*time.Minute),
				bot("DISMISSED", "c", 3*time.Minute), bot("CHANGES_REQUESTED", "d", 4*time.Minute)), p: plan,
		},
		{
			name: "two reviews of one head are one round", prev: asked("reviewers:7:first", "reviewers:7:again:b"),
			now: open("b", "CHANGES_REQUESTED", bot("CHANGES_REQUESTED", "a", time.Minute), bot("CHANGES_REQUESTED", "b", 2*time.Minute),
				bot("CHANGES_REQUESTED", "b", 3*time.Minute)), p: plan,
		},
		{
			name: "reviewbot deferred", prev: asked("reviewers:7:first"),
			now: open("a", "REVIEW_REQUIRED", Review{Author: ReviewbotLogin, State: "COMMENTED", Body: "Deferring: ledger code.", Commit: "a", At: t0.Add(3 * time.Minute)}), p: plan,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:deferred:" + stamp3, Why: WhyDeferred}},
		},
		{
			name: "reviewbot approved, GitHub wants a person", prev: asked("reviewers:7:first"),
			now: open("a", "REVIEW_REQUIRED", bot("APPROVED", "a", 3*time.Minute)), p: plan,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:required:" + stamp3, Why: WhyRequired}},
		},
		{
			name: "a push dismissed reviewbot's approval: reviewbot again, not a person", prev: asked("reviewers:7:first"),
			now: open("b", "REVIEW_REQUIRED", bot("DISMISSED", "a", 3*time.Minute)), p: plan,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:again:b:dismissed:" + stamp3, Why: WhyAgain}},
		},
		{
			name: "an approval dismissed at a head reviewbot was asked about: reviewbot again", prev: asked("reviewers:7:first", "reviewers:7:again:b"),
			now: open("b", "REVIEW_REQUIRED", bot("DISMISSED", "b", 3*time.Minute)), p: plan,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:again:b:dismissed:" + stamp3, Why: WhyAgain}},
		},
		{
			name: "the same dismissal is asked about once", prev: asked("reviewers:7:first", "reviewers:7:again:b:dismissed:"+stamp3),
			now: open("b", "REVIEW_REQUIRED", bot("DISMISSED", "b", 3*time.Minute)), p: plan,
		},
		{
			name: "an approval of an older head GitHub wants renewed: reviewbot again", prev: asked("reviewers:7:first"),
			now: open("b", "REVIEW_REQUIRED", bot("APPROVED", "a", 3*time.Minute)), p: plan,
			want: []Step{{Kind: AskReviewers, Key: "reviewers:7:again:b", Why: WhyAgain}},
		},
		{
			name: "reviewbot approved and that is enough", prev: asked("reviewers:7:first"),
			now: open("a", "APPROVED", bot("APPROVED", "a", 3*time.Minute)), p: plan,
		},
		{
			name: "outside a plan, a push after changes requested asks nobody", prev: asked("reviewers:7:first"),
			now: open("b", "CHANGES_REQUESTED", bot("CHANGES_REQUESTED", "a", time.Minute)), p: Policy{Reviewbot: true, AutoMerge: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Next(tt.prev, tt.now, tt.p)
			if !slices.Equal(got, tt.want) {
				t.Errorf("Next =\n  %+v\nwant\n  %+v", got, tt.want)
			}
		})
	}
}

func TestReviewPassedOnAPlansTicket(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	plan := Policy{Reviewbot: true, InPlan: true, AutoMerge: true}
	r := func(who, state, body string, at time.Duration) Review {
		return Review{Author: who, State: state, Body: body, Commit: "a", At: t0.Add(at)}
	}
	tests := []struct {
		name    string
		reviews []Review
		rounds  []string
		want    bool
	}{
		{name: "nobody reviewed"},
		{name: "a person approved, reviewbot never looked", reviews: []Review{r("alice", "APPROVED", "", 0)}},
		{name: "reviewbot approved", reviews: []Review{r(ReviewbotLogin, "APPROVED", "", 0)}, want: true},
		{name: "reviewbot approved, then commented", reviews: []Review{r(ReviewbotLogin, "APPROVED", "", 0), r(ReviewbotLogin, "COMMENTED", "Nice.", time.Minute)}, want: true},
		{name: "reviewbot's standing change request", reviews: []Review{r(ReviewbotLogin, "CHANGES_REQUESTED", "", 0)}},
		{name: "reviewbot approved, a person requests changes",
			reviews: []Review{r(ReviewbotLogin, "APPROVED", "", 0), r("alice", "CHANGES_REQUESTED", "", time.Minute)}},
		{name: "reviewbot deferred, a person approved",
			reviews: []Review{r(ReviewbotLogin, "COMMENTED", "Deferring.", 0), r("alice", "APPROVED", "", time.Minute)}, want: true},
		{name: "a person approved, then reviewbot deferred",
			reviews: []Review{r("alice", "APPROVED", "", 0), r(ReviewbotLogin, "COMMENTED", "Deferring.", time.Minute)}},
		{name: "stuck, its change request dismissed, a person approved", rounds: []string{"a", "b", "c"},
			reviews: []Review{r(ReviewbotLogin, "DISMISSED", "", 0), r("alice", "APPROVED", "", time.Minute)}, want: true},
		{name: "stuck, change request standing, a person approved", rounds: []string{"a", "b", "c"},
			reviews: []Review{r(ReviewbotLogin, "CHANGES_REQUESTED", "", 0), r("alice", "APPROVED", "", time.Minute)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := Status{Number: 7, Author: "ben", HeadSHA: "a", Reviews: tt.reviews}
			if got := ReviewPassed(now, plan, Rounds{Heads: tt.rounds}); got != tt.want {
				t.Errorf("ReviewPassed = %v, want %v", got, tt.want)
			}
		})
	}
	if !ReviewPassed(Status{}, Policy{Reviewbot: true}, Rounds{}) {
		t.Error("outside a plan GitHub's rules alone decide")
	}
}

func asked(keys ...string) Stored {
	s := Stored{Asked: map[string]bool{}}
	for _, k := range keys {
		s.Asked[k] = true
	}
	return s
}
