package workflow

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

// planPR is a plan's ticket in stage pr, in a repo with reviewbot.
type planPR struct {
	*livingPlan
	task *store.Task
	gh   *recordingGH
}

func newPlanPR(t *testing.T) *planPR {
	t.Helper()
	l := newLivingPlan(t)
	l.reconfigure("repos:\n  hopper: {path: %s, github: column/hopper, reviewbot: true}\n  trellis: {path: /src/trellis}\n", l.origin.Clone)
	g := &recordingGH{}
	l.flow.gh = g
	child, _ := l.child(0, store.StagePR)
	return &planPR{livingPlan: l, task: child, gh: g}
}

func (r *planPR) apply(now pr.Status) {
	r.t.Helper()
	if err := r.flow.ApplyPR(r.ctx, r.task.ID, now); err != nil {
		r.t.Fatalf("apply: %v", err)
	}
}

// asked is who hopper asked GitHub to review, call by call.
func (r *planPR) asked() []string {
	var out []string
	for _, c := range r.gh.calls {
		if i := slices.Index(c, "--add-reviewer"); i >= 0 {
			out = append(out, c[i+1])
		}
	}
	return out
}

// reviewersCards are the reviewers cards of the task, open or answered.
func (r *planPR) reviewersCards() (open []request.Why, answered []string) {
	r.t.Helper()
	all, err := r.store.ListRequests(r.ctx, store.RequestFilter{TaskID: r.task.ID, Type: store.RequestReviewers, IncludeClosed: true})
	if err != nil {
		r.t.Fatal(err)
	}
	for _, req := range all {
		var c request.Reviewers
		if err := json.Unmarshal(req.Payload, &c); err != nil {
			r.t.Fatal(err)
		}
		if req.State == store.RequestOpen {
			open = append(open, c.Why)
			continue
		}
		if req.State != store.RequestAnswered {
			continue
		}
		var a request.Answer
		if err := json.Unmarshal(req.Answer, &a); err != nil {
			r.t.Fatal(err)
		}
		answered = append(answered, string(c.Why)+" by "+a.By)
	}
	return open, answered
}

func botReview(state, commit string, at time.Duration) pr.Review {
	return pr.Review{Author: pr.ReviewbotLogin, State: state, Commit: commit, At: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC).Add(at)}
}

func TestAPlansTicketAsksOnlyReviewbotEachRoundUntilItIsStuck(t *testing.T) {
	t.Parallel()
	r := newPlanPR(t)
	now := openPR(func(s *pr.Status) { s.CI, s.ReviewDecision = pr.CIPassing, "REVIEW_REQUIRED" })
	r.apply(now)
	if got := r.asked(); !slices.Equal(got, []string{pr.ReviewbotLogin}) {
		t.Fatalf("first round asked %q; want reviewbot alone", got)
	}
	// GitHub shows reviewbot asked, then its first change request.
	now.Requested = []string{pr.ReviewbotLogin}
	r.apply(now)
	now.Requested, now.ReviewDecision = nil, "CHANGES_REQUESTED"
	now.Reviews = []pr.Review{botReview("CHANGES_REQUESTED", "abc", time.Minute)}
	r.apply(now)
	if got := r.asked(); len(got) != 1 {
		t.Fatalf("asked %q before the coder pushed", got)
	}
	// The coder answers twice; reviewbot is asked again each time and still
	// requests changes.
	for i, head := range []string{"def", "ghi"} {
		now.HeadSHA = head
		r.apply(now)
		if got := r.asked(); len(got) != i+2 || got[i+1] != pr.ReviewbotLogin {
			t.Fatalf("after push %d asked %q; want reviewbot again", i+1, got)
		}
		now.Reviews = append(now.Reviews, botReview("CHANGES_REQUESTED", head, time.Duration(i+2)*time.Minute))
		if open, _ := r.reviewersCards(); len(open) != 0 {
			t.Fatalf("a reviewers card is up after push %d: %v", i+1, open)
		}
	}
	r.apply(now)
	open, answered := r.reviewersCards()
	if !slices.Equal(open, []request.Why{request.WhyStuck}) {
		t.Fatalf("open reviewers cards = %v; want one, reviewbot stuck", open)
	}
	if want := []string{"first by auto", "reviewbot_again by auto", "reviewbot_again by auto"}; !slices.Equal(answered, want) {
		t.Fatalf("answered reviewers cards = %q, want %q", answered, want)
	}
	if got := r.asked(); len(got) != 3 {
		t.Fatalf("asked %q once stuck; want nobody more", got)
	}
}

func TestAPlansTicketAsksBenForAPersonOnlyWhenGitHubWantsOneAfterReviewbot(t *testing.T) {
	t.Parallel()
	r := newPlanPR(t)
	now := openPR(func(s *pr.Status) { s.CI, s.ReviewDecision = pr.CIPassing, "REVIEW_REQUIRED" })
	r.apply(now)
	now.Reviews = []pr.Review{botReview("APPROVED", "abc", time.Minute)}
	r.apply(now)
	if open, _ := r.reviewersCards(); !slices.Equal(open, []request.Why{request.WhyRequired}) {
		t.Fatalf("open reviewers cards = %v; want one, review required", open)
	}
	if got := r.asked(); !slices.Equal(got, []string{pr.ReviewbotLogin}) {
		t.Fatalf("asked %q; want reviewbot alone, and Ben picks the person", got)
	}
}

func TestAPlansTicketAsksBenWhenReviewbotDefers(t *testing.T) {
	t.Parallel()
	r := newPlanPR(t)
	now := openPR(func(s *pr.Status) { s.CI, s.ReviewDecision = pr.CIPassing, "REVIEW_REQUIRED" })
	r.apply(now)
	now.Reviews = []pr.Review{{Author: pr.ReviewbotLogin, State: "COMMENTED", Body: "Deferring: it moves money.", Commit: "abc", At: time.Now()}}
	r.apply(now)
	if open, _ := r.reviewersCards(); !slices.Equal(open, []request.Why{request.WhyDeferred}) {
		t.Fatalf("open reviewers cards = %v; want one, reviewbot deferred", open)
	}
}

func TestAPlansTicketSendsPRCommentsToTheCoderWithoutBen(t *testing.T) {
	t.Parallel()
	r := newPlanPR(t)
	comment := pr.Comment{ID: "review:501", Author: pr.ReviewbotLogin, Body: "Close the file on error.", URL: "https://github.com/column/hopper/pull/7#pullrequestreview-501"}
	now := openPR(func(s *pr.Status) {
		s.CI, s.ReviewDecision, s.Requested = pr.CIPassing, "CHANGES_REQUESTED", nil
		s.Reviews = []pr.Review{botReview("CHANGES_REQUESTED", "abc", time.Minute)}
		s.Comments = []pr.Comment{comment}
	})
	r.apply(now)
	msgs := r.pending(r.task.ID, MessagePRComments)
	if len(msgs) != 1 || !strings.Contains(msgs[0].Body, "hopper sent you a comment") || !strings.Contains(msgs[0].Body, "Close the file on error.") {
		t.Fatalf("pr_comments messages = %+v", msgs)
	}
	notes, err := r.store.ListNotes(r.ctx, store.NoteFilter{TaskID: r.task.ID})
	if err != nil || len(notes) != 1 || notes[0].State != store.NoteSent {
		t.Fatalf("notes = %+v, %v; want the comment, sent", notes, err)
	}
	all, err := r.store.ListRequests(r.ctx, store.RequestFilter{TaskID: r.task.ID, Type: store.RequestQuestion, IncludeClosed: true})
	if err != nil || len(all) != 1 || all[0].State != store.RequestAnswered || !strings.Contains(string(all[0].Answer), `"by":"auto"`) {
		t.Fatalf("questions = %+v, %v; want one pr_comments card answered by auto", all, err)
	}
	// The next look sends nothing more.
	r.apply(now)
	if msgs := r.pending(r.task.ID, MessagePRComments); len(msgs) != 1 {
		t.Fatalf("pr_comments messages after a second look = %d", len(msgs))
	}
}

func (r *planPR) merged() bool {
	return slices.ContainsFunc(r.gh.calls, func(c []string) bool { return len(c) > 1 && c[0] == "pr" && c[1] == "merge" })
}

func TestAnOpenStuckCardGivesWayToTheRequiredOne(t *testing.T) {
	t.Parallel()
	r := newPlanPR(t)
	now := openPR(func(s *pr.Status) { s.CI, s.ReviewDecision = pr.CIPassing, "CHANGES_REQUESTED" })
	for i, head := range []string{"abc", "def", "ghi"} {
		now.HeadSHA = head
		now.Reviews = append(now.Reviews, botReview("CHANGES_REQUESTED", head, time.Duration(i+1)*time.Minute))
	}
	r.apply(now)
	if open, _ := r.reviewersCards(); !slices.Equal(open, []request.Why{request.WhyStuck}) {
		t.Fatalf("open = %v; want reviewbot stuck", open)
	}
	// Ben leaves the card; reviewbot, asked again on GitHub, approves, and
	// GitHub still wants a person.
	now.ReviewDecision = "REVIEW_REQUIRED"
	now.Reviews = append(now.Reviews, botReview("APPROVED", "ghi", 4*time.Minute))
	r.apply(now)
	if open, _ := r.reviewersCards(); !slices.Equal(open, []request.Why{request.WhyRequired}) {
		t.Fatalf("open = %v; want the stuck card replaced by review required", open)
	}
	p, err := r.store.GetPR(r.ctx, r.task.ID)
	if err != nil || len(p.ReviewbotRounds.Heads) != 0 {
		t.Fatalf("stored rounds = %+v, %v; want none after the approval", p, err)
	}
}

func TestAPlansTicketRemembersReviewbotsRounds(t *testing.T) {
	t.Parallel()
	r := newPlanPR(t)
	now := openPR(func(s *pr.Status) {
		s.CI, s.ReviewDecision = pr.CIPassing, "CHANGES_REQUESTED"
		s.Reviews = []pr.Review{botReview("CHANGES_REQUESTED", "abc", time.Minute), botReview("CHANGES_REQUESTED", "def", 2*time.Minute)}
	})
	r.apply(now)
	// The first two rounds fall out of GitHub's window of reviews.
	now.HeadSHA = "ghi"
	now.Reviews = []pr.Review{botReview("CHANGES_REQUESTED", "ghi", 3*time.Minute)}
	r.apply(now)
	if open, _ := r.reviewersCards(); !slices.Equal(open, []request.Why{request.WhyStuck}) {
		t.Fatalf("open = %v; want reviewbot stuck from the stored rounds", open)
	}
}

func TestAFailedReviewbotRequestIsRetriedWithoutACard(t *testing.T) {
	t.Parallel()
	r := newPlanPR(t)
	r.gh.fail = "--add-reviewer"
	now := openPR(func(s *pr.Status) { s.CI, s.ReviewDecision = pr.CIPassing, "REVIEW_REQUIRED" })
	if err := r.flow.ApplyPR(r.ctx, r.task.ID, now); err == nil || !strings.Contains(err.Error(), "column-reviewbot") {
		t.Fatalf("apply = %v; want GitHub's refusal", err)
	}
	if open, answered := r.reviewersCards(); len(open)+len(answered) != 0 {
		t.Fatalf("reviewers cards = %v, %v; want none while reviewbot is retried", open, answered)
	}
	r.gh.fail = ""
	r.apply(now)
	if _, answered := r.reviewersCards(); !slices.Equal(answered, []string{"first by auto"}) {
		t.Fatalf("answered = %v; want reviewbot asked on the retry", answered)
	}
}

func TestAPlansTicketMergesOnReviewbotsVerdict(t *testing.T) {
	t.Parallel()
	clean := func(f func(*pr.Status)) pr.Status {
		return openPR(func(s *pr.Status) {
			s.CI, s.MergeState = pr.CIPassing, "CLEAN"
			f(s)
		})
	}
	t.Run("a person approved before reviewbot looked", func(t *testing.T) {
		t.Parallel()
		r := newPlanPR(t)
		r.apply(clean(func(s *pr.Status) {
			s.ReviewDecision = "APPROVED"
			s.Reviews = []pr.Review{{Author: "alice", State: "APPROVED", At: time.Now()}}
		}))
		if r.merged() || !slices.Equal(r.asked(), []string{pr.ReviewbotLogin}) {
			t.Fatalf("merged %v, asked %q; want no merge and reviewbot asked", r.merged(), r.asked())
		}
	})
	t.Run("reviewbot requests changes and no review is required", func(t *testing.T) {
		t.Parallel()
		r := newPlanPR(t)
		r.apply(clean(func(s *pr.Status) { s.Reviews = []pr.Review{botReview("CHANGES_REQUESTED", "abc", time.Minute)} }))
		if r.merged() {
			t.Fatal("merged over reviewbot's change request")
		}
	})
	t.Run("reviewbot approved and a code owner GitHub asked is pending", func(t *testing.T) {
		t.Parallel()
		r := newPlanPR(t)
		r.apply(clean(func(s *pr.Status) {
			s.Reviews = []pr.Review{botReview("APPROVED", "abc", time.Minute)}
			s.Requested, s.CodeOwners = []string{"column/core-eng"}, []string{"column/core-eng"}
		}))
		if !r.merged() {
			t.Fatal("did not merge once reviewbot approved")
		}
	})
}

func TestADismissedApprovalKeepsReviewbotsCountReset(t *testing.T) {
	t.Parallel()
	r := newPlanPR(t)
	now := openPR(func(s *pr.Status) {
		s.CI, s.ReviewDecision, s.HeadSHA = pr.CIPassing, "REVIEW_REQUIRED", "ccc"
		s.Reviews = []pr.Review{botReview("CHANGES_REQUESTED", "aaa", time.Minute), botReview("CHANGES_REQUESTED", "bbb", 2*time.Minute),
			botReview("APPROVED", "ccc", 3*time.Minute)}
	})
	r.apply(now)
	// The approval is dismissed, the coder pushes, and reviewbot requests
	// changes on the new head: the first round of a new count.
	now.HeadSHA, now.ReviewDecision = "ddd", "CHANGES_REQUESTED"
	now.Reviews[2].State = "DISMISSED"
	now.Reviews = append(now.Reviews, botReview("CHANGES_REQUESTED", "ddd", 4*time.Minute))
	r.apply(now)
	if open, _ := r.reviewersCards(); slices.Contains(open, request.WhyStuck) {
		t.Fatalf("open = %v; one round after an approval is not stuck", open)
	}
	p, err := r.store.GetPR(r.ctx, r.task.ID)
	if err != nil || !slices.Equal(p.ReviewbotRounds.Heads, []string{"ddd"}) {
		t.Fatalf("stored rounds = %+v, %v; want ddd alone", p.ReviewbotRounds, err)
	}
}

// stuckReviewersCard drives the plan's ticket until reviewbot has requested
// changes StuckRounds times past the first, and returns the card Ben gets.
func (r *planPR) stuckReviewersCard() request.Reviewers {
	r.t.Helper()
	_, rv := r.stuck()
	return rv
}

func (r *planPR) stuck() (pr.Status, request.Reviewers) {
	r.t.Helper()
	now := openPR(func(s *pr.Status) { s.CI, s.ReviewDecision = pr.CIPassing, "CHANGES_REQUESTED" })
	now.Reviews = []pr.Review{botReview("CHANGES_REQUESTED", "abc", time.Minute)}
	r.apply(now)
	for i, head := range []string{"def", "ghi"} {
		now.HeadSHA = head
		r.apply(now)
		now.Reviews = append(now.Reviews, botReview("CHANGES_REQUESTED", head, time.Duration(i+2)*time.Minute))
	}
	r.apply(now)
	return now, payloadOf[request.Reviewers](r.t, r.onlyOpenReviewers())
}

func (r *planPR) onlyOpenReviewers() store.Request {
	r.t.Helper()
	open, err := r.store.ListRequests(r.ctx, store.RequestFilter{TaskID: r.task.ID, Type: store.RequestReviewers})
	if err != nil {
		r.t.Fatal(err)
	}
	if len(open) != 1 {
		r.t.Fatalf("open reviewers cards = %d, want 1", len(open))
	}
	return open[0]
}

// TestAPlansStuckCardWithNobodyToSuggestSaysSo: the card is there because
// reviewbot cannot settle the PR, so it does not offer reviewbot, and with no
// review team or code owners it says Ben types a login.
func TestAPlansStuckCardWithNobodyToSuggestSaysSo(t *testing.T) {
	t.Parallel()
	r := newPlanPR(t)
	rv := r.stuckReviewersCard()
	if rv.Why != request.WhyStuck || !rv.People || len(rv.Suggested) != 0 {
		t.Fatalf("card = why %s, people %v, suggested %v; want stuck, people only, nobody", rv.Why, rv.People, rv.Suggested)
	}
	if got := rv.Title(); !strings.Contains(got, "type a login") {
		t.Errorf("title = %q, want it to say to type a login", got)
	}
	if err := request.ValidateAnswer(&rv, request.Answer{Option: request.OptionRequestReviewers, Picks: []string{"alice"}}); err != nil {
		t.Errorf("a typed login: %v", err)
	}
}

// TestAPlansDeferredCardListsTheReviewTeamWithoutReviewbot: the team's
// people, kept so when the team is read again for the open card.
func TestAPlansDeferredCardListsTheReviewTeamWithoutReviewbot(t *testing.T) {
	t.Parallel()
	r := newPlanPR(t)
	r.reconfigure("repos:\n  hopper: {path: %s, github: column/hopper, reviewbot: true}\n  trellis: {path: /src/trellis}\ngithub: {poll: 30s, review_team: column/core-eng}\n", r.origin.Clone)
	r.gh.members = `[{"login":"zed"},{"login":"column-reviewbot"},{"login":"alice"}]`
	now := openPR(func(s *pr.Status) { s.CI, s.ReviewDecision = pr.CIPassing, "REVIEW_REQUIRED" })
	r.apply(now)
	now.Reviews = []pr.Review{{Author: pr.ReviewbotLogin, State: "COMMENTED", Body: "Deferring: it moves money.", Commit: "abc", At: time.Now()}}
	r.apply(now)
	rv := payloadOf[request.Reviewers](t, r.onlyOpenReviewers())
	if want := []string{"alice", "zed"}; rv.Why != request.WhyDeferred || !slices.Equal(rv.Suggested, want) {
		t.Fatalf("card = why %s, suggested %v; want deferred, %v", rv.Why, rv.Suggested, want)
	}
	if strings.Contains(rv.Title(), "type a login") {
		t.Errorf("title = %q with people to suggest", rv.Title())
	}
	r.gh.members = `[{"login":"zed"},{"login":"column-reviewbot"},{"login":"bob"}]`
	r.flow.mu.Lock()
	r.flow.teamAt = time.Time{}
	r.flow.mu.Unlock()
	r.apply(now)
	if rv := payloadOf[request.Reviewers](t, r.onlyOpenReviewers()); !slices.Equal(rv.Suggested, []string{"bob", "zed"}) {
		t.Errorf("refreshed suggested = %v, want bob, zed without reviewbot", rv.Suggested)
	}
}

// TestAPlansStuckCardLeavesReviewbotOutOfTheCodeOwners: a CODEOWNERS rule
// naming reviewbot does not put it back on the card.
func TestAPlansStuckCardLeavesReviewbotOutOfTheCodeOwners(t *testing.T) {
	t.Parallel()
	r := newPlanPR(t)
	r.codeowners(r.task.ID, "* @column-reviewbot @alice")
	if rv := r.stuckReviewersCard(); !slices.Equal(rv.Suggested, []string{"alice"}) {
		t.Errorf("suggested = %v, want alice alone", rv.Suggested)
	}
}

// TestAPlansStuckCardWithNobodyOnTheTeamListsTheCodeOwners: a team with
// only the author and reviewbot on it has nobody to offer.
func TestAPlansStuckCardWithNobodyOnTheTeamListsTheCodeOwners(t *testing.T) {
	t.Parallel()
	r := newPlanPR(t)
	r.reconfigure("repos:\n  hopper: {path: %s, github: column/hopper, reviewbot: true}\n  trellis: {path: /src/trellis}\ngithub: {poll: 30s, review_team: column/core-eng}\n", r.origin.Clone)
	r.gh.members = `[{"login":"ben"},{"login":"column-reviewbot"}]`
	r.codeowners(r.task.ID, "* @alice")
	now, rv := r.stuck()
	if !slices.Equal(rv.Suggested, []string{"alice"}) {
		t.Fatalf("suggested = %v, want the code owner alice", rv.Suggested)
	}
	r.apply(now)
	if rv := payloadOf[request.Reviewers](t, r.onlyOpenReviewers()); !slices.Equal(rv.Suggested, []string{"alice"}) {
		t.Errorf("after a refresh, suggested = %v, want alice", rv.Suggested)
	}
}

// TestAPlansStuckCardRaisedBeforePeopleOnlyIsRefreshed: a card raised by
// the release before offers reviewbot, with no review team to refresh from.
func TestAPlansStuckCardRaisedBeforePeopleOnlyIsRefreshed(t *testing.T) {
	t.Parallel()
	r := newPlanPR(t)
	now, rv := r.stuck()
	card := r.onlyOpenReviewers()
	rv.People, rv.Suggested = false, []string{pr.ReviewbotLogin}
	payload, err := json.Marshal(&rv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.UpdateRequest(r.ctx, card.ID, store.EventRequestUpdated, func(q *store.Request) error {
		q.Payload = payload
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r.apply(now)
	got := r.onlyOpenReviewers()
	rv = payloadOf[request.Reviewers](t, got)
	if got.ID != card.ID || !rv.People || len(rv.Suggested) != 0 || !strings.Contains(rv.Title(), "type a login") {
		t.Errorf("card %s = people %v, suggested %v, title %q; want %s refreshed to people only, nobody", got.ID, rv.People, rv.Suggested, rv.Title(), card.ID)
	}
}
