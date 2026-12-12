package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/gh"
	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/validate"
)

// recordingGH records gh calls and fails the ones fail names.
type recordingGH struct {
	calls [][]string
	fail  string
	// list is what `gh pr list` prints; empty prints no PRs.
	list string
	// members is what reading a team's members prints.
	members string
	// files are the paths the PR changes.
	files []string
	// graphql is what a PR status query prints.
	graphql string
	// before runs ahead of each call.
	before func(ctx context.Context, args []string)
}

func (g *recordingGH) Run(ctx context.Context, _ string, args ...string) ([]byte, error) {
	if g.before != nil {
		g.before(ctx, args)
	}
	g.calls = append(g.calls, args)
	if g.fail != "" && strings.Contains(strings.Join(args, " "), g.fail) {
		return nil, &gh.Error{Args: args, Stderr: "GraphQL: Head branch was modified", Err: errors.New("exit status 1")}
	}
	if len(args) > 1 && args[0] == "pr" && args[1] == "list" {
		return []byte(cmp.Or(g.list, "[]")), nil
	}
	if len(args) > 1 && args[0] == "api" && strings.Contains(args[1], "/teams/") {
		return []byte(cmp.Or(g.members, "[]")), nil
	}
	if len(args) > 1 && args[0] == "api" && args[1] == "graphql" && g.graphql != "" {
		return []byte(g.graphql), nil
	}
	if len(args) > 1 && args[0] == "api" && strings.Contains(args[1], "/files?") {
		out := []map[string]string{}
		for _, f := range g.files {
			out = append(out, map[string]string{"filename": f})
		}
		return json.Marshal(out)
	}
	return nil, nil
}

// prRig is a started task in stage pr, in a repo on GitHub with reviewbot,
// with gh, Linear and the session stop faked.
type prRig struct {
	*startRig
	task    *store.Task
	gh      *recordingGH
	linear  *fakelinear.Server
	stopped []string
}

func newPRRig(t *testing.T, repo string) *prRig {
	t.Helper()
	r := &prRig{startRig: newStartRig(t, ""), gh: &recordingGH{}}
	r.reconfigure("repos:\n  hopper: {path: %s, github: column/hopper, %s}\n", r.origin.Clone, repo)
	r.linear = r.withLinear()
	r.linear.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Fix the thing", State: "In Progress"})
	r.flow.gh = r.gh
	r.flow.stopSessions = func(ctx context.Context, taskID string) error {
		r.stopped = append(r.stopped, taskID)
		sessions, err := r.store.ListSessions(ctx, store.SessionFilter{TaskID: taskID})
		for _, s := range sessions {
			if _, err := r.store.UpdateSession(ctx, s.ID, store.EventSessionEnded, func(s *store.Session) error {
				s.EndedAt = r.now
				return nil
			}); err != nil {
				return err
			}
		}
		return err
	}
	q := r.queue("ENG-1", "Fix the thing")
	r.poll()
	r.setStage(q.ID, store.StagePR)
	r.task = r.task0(q.ID)
	if _, err := r.store.UpdateBrief(r.ctx, q.ID, store.EventBriefUpdated, func(b *store.Brief) error {
		b.Status, b.Done = "Fixed the thing.", []string{"Fixed it", "Tested it"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// The coder took its kickoff and is idle, as it is once it opened the PR.
	r.deliverAll()
	return r
}

func (r *prRig) task0(id string) *store.Task { return r.startRig.task(id) }

func (r *prRig) apply(now pr.Status) {
	r.t.Helper()
	if err := r.flow.ApplyPR(r.ctx, r.task.ID, now); err != nil {
		r.t.Fatalf("apply: %v", err)
	}
}

func (r *prRig) waits() []string {
	r.t.Helper()
	waits, err := r.store.ListWaits(r.ctx, store.WaitFilter{TaskID: r.task.ID})
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, w := range waits {
		out = append(out, string(w.Kind)+":"+w.Key)
	}
	slices.Sort(out)
	return out
}

func (r *prRig) open() []store.Request { return r.openRequests(r.task.ID) }

func (r *prRig) only(typ store.RequestType) store.Request {
	r.t.Helper()
	open := r.open()
	if len(open) != 1 || open[0].Type != typ {
		r.t.Fatalf("open = %+v, want one %s card", open, typ)
	}
	return open[0]
}

func (r *prRig) answer(id string, a request.Answer) error {
	_, _, err := r.flow.Answer(r.ctx, id, a)
	return err
}

func openPR(f func(*pr.Status)) pr.Status {
	s := pr.Status{Number: 7, URL: "https://github.com/column/hopper/pull/7", Title: "ENG-1: Fix the thing", Author: "ben",
		State: pr.Open, HeadSHA: "abc", MergeState: "BLOCKED", CI: pr.CIPending, Mergeable: pr.MergeableClean}
	if f != nil {
		f(&s)
	}
	return s
}

func TestThePRIsFollowedFromCIToMerge(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewbot: true")

	r.apply(openPR(nil))
	if got := r.task0(r.task.ID).PRURL; got != "https://github.com/column/hopper/pull/7" {
		t.Errorf("pr_url = %q", got)
	}
	if got := r.waits(); !slices.Equal(got, []string{"ci:7"}) {
		t.Errorf("waits = %v, want ci", got)
	}
	card := r.only(store.RequestReviewers)
	rv := payloadOf[request.Reviewers](t, card)
	if rv.Why != request.WhyFirst || !rv.Reviewbot || !slices.Equal(rv.Suggested, []string{pr.ReviewbotLogin}) || rv.PR.Number != 7 {
		t.Errorf("reviewers card = %+v", rv)
	}
	r.apply(openPR(nil))
	if n := len(r.open()); n != 1 {
		t.Errorf("a second look raised again: %d open", n)
	}

	if err := r.answer(card.ID, request.Answer{Option: 1, Text: "x"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("text on a reviewers card: %v", err)
	}
	if err := r.answer(card.ID, request.Answer{Option: 1, Picks: []string{pr.ReviewbotLogin}}); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"pr", "edit", "https://github.com/column/hopper/pull/7", "--add-reviewer", "column-reviewbot"}}
	if !slices.EqualFunc(r.gh.calls, want, slices.Equal) {
		t.Errorf("gh calls = %q", r.gh.calls)
	}
	if got := r.waits(); !slices.Equal(got, []string{"ci:7", "reviewers:7"}) {
		t.Errorf("waits after the picks = %v", got)
	}

	at := time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC)
	r.apply(openPR(func(s *pr.Status) { s.CI, s.Requested = pr.CIPassing, []string{pr.ReviewbotLogin} }))
	if got := r.waits(); !slices.Equal(got, []string{"reviewers:7"}) {
		t.Errorf("waits with CI passed = %v", got)
	}

	deferred := func(s *pr.Status) {
		s.CI, s.ReviewDecision = pr.CIPassing, "REVIEW_REQUIRED"
		s.Reviews = []pr.Review{{Author: pr.ReviewbotLogin, State: "COMMENTED", Body: "Deferring to a person.", At: at}}
	}
	r.apply(openPR(deferred))
	again := r.only(store.RequestReviewers)
	if rv := payloadOf[request.Reviewers](t, again); rv.Why != request.WhyDeferred {
		t.Errorf("second reviewers card = %+v, want why deferred", rv)
	}
	if got := r.waits(); got != nil {
		t.Errorf("waits with nobody asked = %v", got)
	}
	if err := r.answer(again.ID, request.Answer{Option: 1, Picks: []string{"alice"}}); err != nil {
		t.Fatal(err)
	}

	approved := func(s *pr.Status) {
		deferred(s)
		s.ReviewDecision, s.MergeState = "APPROVED", "CLEAN"
		s.Reviews = append(s.Reviews, pr.Review{Author: "alice", State: "APPROVED", At: at.Add(time.Hour)})
	}
	r.apply(openPR(approved))
	merge := r.only(store.RequestMerge)
	m := payloadOf[request.Merge](t, merge)
	if m.Head != "abc" || !slices.Equal(m.Approvals, []string{"alice"}) || m.Summary != "Fixed the thing." || m.CI != "passing" {
		t.Errorf("merge card = %+v", m)
	}

	r.gh.fail = "pr merge"
	if err := r.answer(merge.ID, request.Answer{Option: request.OptionMerge}); err == nil || !strings.Contains(err.Error(), "the card is still open") {
		t.Errorf("a failed merge: %v", err)
	}
	if r.only(store.RequestMerge).ID != merge.ID {
		t.Error("a failed merge closed the card")
	}
	r.gh.fail = ""
	if err := r.answer(merge.ID, request.Answer{Option: request.OptionMerge}); err != nil {
		t.Fatal(err)
	}
	last := r.gh.calls[len(r.gh.calls)-1]
	if !slices.Equal(last, []string{"pr", "merge", "https://github.com/column/hopper/pull/7", "--squash", "--match-head-commit", "abc"}) {
		t.Errorf("merged with gh %q", last)
	}
	if got := r.waits(); !slices.Equal(got, []string{"merge:7"}) {
		t.Errorf("waits after merge = %v", got)
	}
	r.apply(openPR(approved))
	if got, open := r.waits(), r.open(); !slices.Equal(got, []string{"merge:7"}) || len(open) != 0 {
		t.Errorf("GitHub not showing the merge yet: waits %v, open %+v", got, open)
	}

	r.apply(openPR(func(s *pr.Status) {
		approved(s)
		s.State, s.MergedAt, s.MergeSHA = pr.Merged, at.Add(2*time.Hour), "m3rge"
	}))
	if got := r.waits(); got != nil {
		t.Errorf("waits once merged = %v", got)
	}
	wantDeploys(t, r.store, r.task.ID, store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployMerge, SHA: "m3rge",
		Ref: "https://github.com/column/hopper/pull/7", At: at.Add(2 * time.Hour)})
	takeRetro(t, r.store, r.flow, r.task.ID, nil)
	c := payloadOf[request.Close](t, r.only(store.RequestClose))
	wantComment := "Merged in https://github.com/column/hopper/pull/7.\n\nFixed the thing.\n\nDone:\n- Fixed it\n- Tested it"
	if c.Ticket != "ENG-1" || c.Comment != wantComment || c.CloseState != "Validation" || c.MergedAt.IsZero() {
		t.Errorf("close card = %+v", c)
	}
	p, err := r.store.GetPR(r.ctx, r.task.ID)
	if err != nil || p.State != store.PRMerged || !slices.Equal(p.Reviewers, []string{pr.ReviewbotLogin, "alice"}) {
		t.Errorf("pr = %+v, %v", p, err)
	}
}

// TestAMergeWithRolloutLeftWaitsForDone: a PR merged while the brief has
// an open todo moves the task to rollout, with a message to the coder and no
// retro or close card; once the todos are done, hopper done moves it on and
// the next look raises the retro and then the close card.
func TestAMergeWithRolloutLeftWaitsForDone(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	sess := r.sessionOf(r.task.ID)
	todo, err := r.flow.AddTodo(r.ctx, sess, "Apply the WAF rules", store.TodoNotStarted)
	if err != nil {
		t.Fatal(err)
	}
	merged := openPR(func(s *pr.Status) { s.State, s.MergeSHA = pr.Merged, "m3rge" })
	r.apply(merged)
	if got := r.task0(r.task.ID); got.Stage != store.StageRollout {
		t.Fatalf("stage = %s, want rollout", got.Stage)
	}
	if open := r.open(); len(open) != 0 {
		t.Errorf("open = %+v, want no close card in rollout", open)
	}
	wantDeploys(t, r.store, r.task.ID)
	msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: r.task.ID, Kind: MessageRollout})
	if err != nil || len(msgs) != 1 || !strings.Contains(msgs[0].Body, "rollout is left: open todos (Apply the WAF rules)") {
		t.Fatalf("rollout messages = %+v, %v", msgs, err)
	}
	if retros, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: r.task.ID, Kind: MessageRetro}); err != nil || len(retros) != 0 {
		t.Errorf("retro asked at the merge: %+v, %v", retros, err)
	}
	r.deliverAll()
	r.apply(merged)
	if got := r.task0(r.task.ID); got.Stage != store.StageRollout || len(r.open()) != 0 {
		t.Errorf("a later look moved it on: %s, %+v", got.Stage, r.open())
	}
	if _, err := r.flow.Done(r.ctx, sess, "Applied."); !errors.Is(err, validate.ErrInvalid) {
		t.Fatalf("done with a todo open: %v", err)
	}
	if _, err := r.flow.FinishTodo(r.ctx, sess, todo.ID, ""); err != nil {
		t.Fatal(err)
	}
	res, err := r.flow.Done(r.ctx, sess, "Applied.")
	if err != nil || !res.RolledOut || res.Request != nil {
		t.Fatalf("done = %+v, %v; want the rollout ended and no done card", res, err)
	}
	if got := r.task0(r.task.ID); got.Stage != store.StagePR {
		t.Errorf("stage after done = %s, want pr", got.Stage)
	}
	rollout := store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployRollout, SHA: "m3rge", Ref: "https://github.com/column/hopper/pull/7"}
	wantDeploys(t, r.store, r.task.ID, rollout)
	r.apply(merged)
	wantDeploys(t, r.store, r.task.ID, rollout)
	takeRetro(t, r.store, r.flow, r.task.ID, nil)
	if c := payloadOf[request.Close](t, r.only(store.RequestClose)); c.PR.Number != 7 {
		t.Errorf("close card = %+v", c)
	}
}

// TestAMergeChangingTerraformWaitsForDone: with no todo open, a PR whose
// diff has a terraform directory still has its apply left.
func TestAMergeChangingTerraformWaitsForDone(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	// GitHub's list of the PR's files is what counts, not the worktree:
	// an adopted PR's branch may never have been checked out here.
	r.gh.files = []string{"README.md", "infra/terraform/waf/main.tf"}
	r.gh.fail = "/files?"
	merged := openPR(func(s *pr.Status) { s.State = pr.Merged })
	if err := r.flow.ApplyPR(r.ctx, r.task.ID, merged); err == nil {
		t.Fatal("a merge whose files GitHub would not list was applied")
	}
	if got := r.task0(r.task.ID); got.Stage != store.StagePR {
		t.Fatalf("stage = %s after the files failed, want pr", got.Stage)
	}
	if p, err := r.store.GetPR(r.ctx, r.task.ID); err == nil && p.State == store.PRMerged {
		t.Fatal("the merge was recorded though its files were not read; the next look would not retry")
	}
	r.gh.fail = ""
	r.apply(merged)
	if got := r.task0(r.task.ID); got.Stage != store.StageRollout {
		t.Fatalf("stage = %s, want rollout", got.Stage)
	}
	msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: r.task.ID, Kind: MessageRollout})
	if err != nil || len(msgs) != 1 || !strings.Contains(msgs[0].Body, "infra/terraform/waf/main.tf") {
		t.Fatalf("rollout messages = %+v, %v", msgs, err)
	}
	if close := r.open(); len(close) != 0 {
		t.Errorf("cards in rollout: %+v", close)
	}
}

func TestTerraformFiles(t *testing.T) {
	got := terraformFiles([]string{"terraform/a.tf", "infra/terraform/b.tf", "terraform.md", "docs/terraformish/c", "terraform"})
	if want := []string{"terraform/a.tf", "infra/terraform/b.tf"}; !slices.Equal(got, want) {
		t.Errorf("terraformFiles = %q, want %q", got, want)
	}
}

func TestNotYetHoldsTheMergeCardUntilANewHead(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	clean := func(s *pr.Status) { s.CI, s.MergeState = pr.CIPassing, "CLEAN" }
	r.apply(openPR(clean))
	card := r.only(store.RequestMerge)
	if err := r.answer(card.ID, request.Answer{Option: request.OptionNotYet}); err != nil {
		t.Fatal(err)
	}
	r.apply(openPR(clean))
	if open := r.open(); len(open) != 0 {
		t.Errorf("not yet at the same head raised %+v", open)
	}
	r.apply(openPR(func(s *pr.Status) { clean(s); s.HeadSHA = "def" }))
	if m := payloadOf[request.Merge](t, r.only(store.RequestMerge)); m.Head != "def" {
		t.Errorf("merge card at %s, want def", m.Head)
	}
	if len(r.gh.calls) != 0 {
		t.Errorf("gh called: %q", r.gh.calls)
	}
}

func TestAMergeCardForAnOldHeadIsCancelled(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	clean := func(s *pr.Status) { s.CI, s.MergeState = pr.CIPassing, "CLEAN" }
	r.apply(openPR(clean))
	old := r.only(store.RequestMerge)
	r.apply(openPR(func(s *pr.Status) { clean(s); s.HeadSHA = "def" }))
	card := r.only(store.RequestMerge)
	if card.ID == old.ID || payloadOf[request.Merge](t, card).Head != "def" {
		t.Errorf("merge card %+v, want a new one at def", card)
	}
	got, err := r.store.GetRequest(r.ctx, old.ID)
	if err != nil || got.State != store.RequestCancelled {
		t.Errorf("old card = %+v, %v", got, err)
	}
	if err := r.answer(old.ID, request.Answer{Option: request.OptionMerge}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("answering the cancelled card: %v", err)
	}
}

func TestReviewersSkipAsksOnlyWhenGitHubRequiresAReview(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(nil))
	if open := r.open(); len(open) != 0 {
		t.Errorf("skip raised %+v", open)
	}
	r.apply(openPR(func(s *pr.Status) { s.ReviewDecision = "REVIEW_REQUIRED" }))
	if rv := payloadOf[request.Reviewers](t, r.only(store.RequestReviewers)); rv.Reviewbot || len(rv.Suggested) != 0 {
		t.Errorf("reviewers card = %+v, want no reviewbot", rv)
	}
}

// TestAReviewersCardGoesOnceThePRCanMerge: a card raised while CI ran is
// cancelled once GitHub lets the PR merge with no review asked of it, or has
// it approved, so Ben is not asked to pick reviewers beside a merge card.
func TestAReviewersCardGoesOnceThePRCanMerge(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		now  func(*pr.Status)
	}{
		{"mergeable with no review required", func(s *pr.Status) { s.CI, s.MergeState = pr.CIPassing, "CLEAN" }},
		{"approved but behind its base", func(s *pr.Status) {
			s.CI, s.MergeState, s.ReviewDecision = pr.CIPassing, "BEHIND", "APPROVED"
			s.Reviews = []pr.Review{{Author: "alice", State: "APPROVED", At: time.Now()}}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newPRRig(t, "reviewers: ask")
			r.apply(openPR(nil))
			card := r.only(store.RequestReviewers)
			r.apply(openPR(tt.now))
			if got, err := r.store.GetRequest(r.ctx, card.ID); err != nil || got.State != store.RequestCancelled {
				t.Errorf("reviewers card = %+v, %v; want cancelled", got, err)
			}
			for _, o := range r.open() {
				if o.Type == store.RequestReviewers {
					t.Errorf("a reviewers card is open: %+v", o)
				}
			}
		})
	}
}

func TestCIFailedSendsTheChecksToTheCoder(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	failing := func(s *pr.Status) {
		s.CI, s.Failing = pr.CIFailing, []pr.Check{{ID: "check:1", Name: "build"}, {ID: "check:2", Name: "lint"}}
	}
	r.apply(openPR(failing))
	q := payloadOf[request.Question](t, r.only(store.RequestQuestion))
	if q.Action != request.ActionCIFailed || q.Context != "Failing: build, lint." || q.Key != "ci_failed:abc" || len(q.Notes) != 2 {
		t.Errorf("question = %+v", q)
	}
	if err := r.answer(r.only(store.RequestQuestion).ID, request.Answer{Option: 1}); err != nil {
		t.Fatal(err)
	}
	msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: r.task.ID, State: store.MessagePending})
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(msgs, func(m store.Message) bool { return m.Kind == MessageCIFailed }); i < 0 ||
		!strings.Contains(msgs[i].Body, "Use the `pr` skill for PR #7 (https://github.com/column/hopper/pull/7). CI failed:\n- build\n- lint") {
		t.Errorf("messages = %+v", msgs)
	}
	r.apply(openPR(failing))
	if open := r.open(); len(open) != 0 {
		t.Errorf("the same failure asked again: %+v", open)
	}
}

func TestNoPRAfterTwoIdlePolls(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "")
	r.deliverAll()
	r.apply(pr.Status{})
	if open := r.open(); len(open) != 0 {
		t.Fatalf("one idle poll raised %+v", open)
	}
	r.apply(pr.Status{})
	card := r.only(store.RequestQuestion)
	if q := payloadOf[request.Question](t, card); q.Action != request.ActionNoPR || q.Key != "no_pr:0" {
		t.Errorf("question = %+v", q)
	}
	if err := r.answer(card.ID, request.Answer{Option: 1}); err != nil {
		t.Fatal(err)
	}
	msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: r.task.ID, State: store.MessagePending})
	if err != nil || len(msgs) != 1 || msgs[0].Kind != MessageOpenPR || !strings.Contains(msgs[0].Body, "has no open pull request") {
		t.Fatalf("messages = %+v, %v", msgs, err)
	}
	r.apply(pr.Status{})
	r.apply(pr.Status{})
	if open := r.open(); len(open) != 0 {
		t.Errorf("asked again while the message waits for the coder: %+v", open)
	}
	r.deliverAll()
	r.apply(pr.Status{})
	r.apply(pr.Status{})
	card = r.only(store.RequestQuestion)
	if q := payloadOf[request.Question](t, card); q.Key != "no_pr:1" {
		t.Errorf("second question = %+v", q)
	}
	if err := r.answer(card.ID, request.Answer{Option: 2}); err != nil {
		t.Fatal(err)
	}
	r.apply(pr.Status{})
	r.apply(pr.Status{})
	if open := r.open(); len(open) != 0 {
		t.Errorf("asked again after leave it: %+v", open)
	}
}

// deliverAll marks the task's pending messages delivered, as the outbox
// does once the coder takes them.
func (r *prRig) deliverAll() {
	r.t.Helper()
	msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: r.task.ID, State: store.MessagePending})
	if err != nil {
		r.t.Fatal(err)
	}
	for _, m := range msgs {
		if _, err := r.store.UpdateMessage(r.ctx, m.ID, store.EventMessageDelivered, func(m *store.Message) error {
			m.State = store.MessageDelivered
			m.DeliveredAt = r.now
			return nil
		}); err != nil {
			r.t.Fatal(err)
		}
	}
}

func TestKeepOpenNeedsAReasonAndDoesNothing(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(func(s *pr.Status) { s.CI = pr.CIFailing }))
	r.apply(openPR(func(s *pr.Status) { s.State = pr.Merged }))
	takeRetro(t, r.store, r.flow, r.task.ID, nil)
	open := r.open()
	if len(open) != 1 || open[0].Type != store.RequestClose {
		t.Fatalf("open = %+v, want the ci_failed question cancelled and the close card", open)
	}
	card := open[0]
	if err := r.answer(card.ID, request.Answer{Option: request.OptionKeepOpen}); !errors.Is(err, validate.ErrInvalid) {
		t.Fatalf("keep open with no reason: %v", err)
	}
	if err := r.answer(card.ID, request.Answer{Option: request.OptionKeepOpen, Text: "Waiting on the deploy."}); err != nil {
		t.Fatal(err)
	}
	if got := r.task0(r.task.ID); got.Stage != store.StagePR || len(r.stopped) != 0 || len(r.linear.Posted()) != 0 {
		t.Errorf("keep open closed something: %+v, stopped %v", got, r.stopped)
	}
}

// TestBensNoteOnAPRCardReachesTheCoder: text on an option hopper does not
// act on goes to the coder as a message, for the close, merge and reviewers
// cards alike; an option with no text sends nothing.
func TestBensNoteOnAPRCardReachesTheCoder(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "")
	r.apply(openPR(nil))
	if err := r.answer(r.only(store.RequestReviewers).ID, request.Answer{Option: request.OptionNoReviewers, Text: "Fix the flaky test first."}); err != nil {
		t.Fatal(err)
	}
	r.deliverAll()
	clean := func(s *pr.Status) { s.CI, s.MergeState, s.ReviewDecision = pr.CIPassing, "CLEAN", "APPROVED" }
	r.apply(openPR(clean))
	if err := r.answer(r.only(store.RequestMerge).ID, request.Answer{Option: request.OptionNotYet, Text: "Did you check the logs?"}); err != nil {
		t.Fatal(err)
	}
	r.deliverAll()
	r.apply(openPR(func(s *pr.Status) { clean(s); s.HeadSHA = "def" }))
	if err := r.answer(r.only(store.RequestMerge).ID, request.Answer{Option: request.OptionNotYet}); err != nil {
		t.Fatal(err)
	}
	r.apply(openPR(func(s *pr.Status) { s.State, s.HeadSHA = pr.Merged, "def" }))
	takeRetro(t, r.store, r.flow, r.task.ID, nil)
	if err := r.answer(r.only(store.RequestClose).ID, request.Answer{Option: request.OptionKeepOpen, Text: "Do we need to apply?"}); err != nil {
		t.Fatal(err)
	}
	msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: r.task.ID, Kind: MessageCardNote})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range msgs {
		got = append(got, m.Body)
	}
	want := []string{
		`Ben answered hopper's card "Pick reviewers for PR #7" with "Nobody for now", and wrote for you: Fix the flaky test first.`,
		`Ben answered hopper's card "Merge PR #7?" with "Not yet", and wrote for you: Did you check the logs?`,
		`Ben answered hopper's card "Close ENG-1: PR #7 merged" with "Keep open", and wrote for you: Do we need to apply?`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("notes to the coder =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCloseStopsRemovesPostsAndMoves(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(func(s *pr.Status) { s.State = pr.Merged }))
	takeRetro(t, r.store, r.flow, r.task.ID, nil)
	card := r.only(store.RequestClose)
	worktree := r.task.Worktree
	if _, err := os.Stat(worktree); err != nil {
		t.Fatalf("the worktree is not there to remove: %v", err)
	}
	if err := r.answer(card.ID, request.Answer{Option: request.OptionClose, Text: "Shipped in #7."}); err != nil {
		t.Fatal(err)
	}
	got := r.task0(r.task.ID)
	if got.Stage != store.StageClosed || got.ClosedAt.IsZero() {
		t.Errorf("task = %+v, want closed", got)
	}
	if !slices.Equal(r.stopped, []string{r.task.ID}) {
		t.Errorf("stopped %v", r.stopped)
	}
	if _, err := os.Stat(worktree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree still there: %v", err)
	}
	if out := r.origin.Git(r.origin.Clone, "branch", "--list", r.task.Branch); out != "" {
		t.Errorf("local branch still there: %q", out)
	}
	if got := r.linear.State("ENG-1"); got != "Validation" {
		t.Errorf("ENG-1 is %s", got)
	}
	posted := r.linear.Posted()
	if len(posted) != 1 || posted[0].Body != "Shipped in #7." || posted[0].Identifier != "ENG-1" {
		t.Errorf("posted = %+v", posted)
	}
	if live, err := r.store.ListSessions(r.ctx, store.SessionFilter{TaskID: r.task.ID}); err != nil || len(live) != 0 {
		t.Errorf("live sessions = %+v, %v", live, err)
	}
	if tasks, err := r.store.ListTasks(r.ctx, store.TaskFilter{}); err != nil || slices.ContainsFunc(tasks, func(t store.Task) bool { return t.ID == r.task.ID }) {
		t.Errorf("the closed task is still listed: %v", err)
	}
	r.apply(openPR(func(s *pr.Status) { s.State = pr.Merged }))
	if open := r.open(); len(open) != 0 {
		t.Errorf("a closed task got %+v", open)
	}
}

func TestACloseThatFailsPartWayCanBeTriedAgain(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(func(s *pr.Status) { s.State = pr.Merged }))
	takeRetro(t, r.store, r.flow, r.task.ID, nil)
	card := r.only(store.RequestClose)
	r.linear.RateLimit(1)
	if err := r.answer(card.ID, request.Answer{Option: request.OptionClose}); err == nil {
		t.Fatal("a close with Linear down went through")
	}
	if got := r.task0(r.task.ID); got.Stage != store.StagePR {
		t.Errorf("stage = %s after a failed close", got.Stage)
	}
	if err := r.answer(card.ID, request.Answer{Option: request.OptionClose}); err != nil {
		t.Fatal(err)
	}
	posted := r.linear.Posted()
	if len(posted) != 1 || !strings.HasPrefix(posted[0].Body, "Merged in https://github.com/column/hopper/pull/7.") {
		t.Errorf("posted = %+v, want the prefilled comment once", posted)
	}
	if got := r.task0(r.task.ID); got.Stage != store.StageClosed {
		t.Errorf("stage = %s", got.Stage)
	}
}

func TestANoPRQuestionIsRetiredOnceThereIsAPR(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.deliverAll()
	r.apply(pr.Status{})
	r.apply(pr.Status{})
	stale := r.only(store.RequestQuestion)
	if err := r.store.InTx(r.ctx, func(tx store.Tx) error {
		_, err := tx.SavePR(r.ctx, storedPR(r.task.ID, openPR(nil), pr.Rounds{}))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.answer(stale.ID, request.Answer{Option: 1}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("Send with a PR open: %v", err)
	}
	if msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: r.task.ID, State: store.MessagePending}); err != nil || len(msgs) != 0 {
		t.Errorf("messages = %+v, %v; want none", msgs, err)
	}
	r.apply(openPR(nil))
	if got, err := r.store.GetRequest(r.ctx, stale.ID); err != nil || got.State != store.RequestCancelled {
		t.Errorf("no_pr question after the PR appeared = %+v, %v", got, err)
	}
}

func TestACIFailedQuestionIsRetiredWhenItsHeadStopsFailing(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	failing := func(s *pr.Status) {
		s.CI, s.Failing = pr.CIFailing, []pr.Check{{ID: "check:" + s.HeadSHA, Name: "build"}}
	}
	r.apply(openPR(failing))
	first := r.only(store.RequestQuestion)
	r.apply(openPR(func(s *pr.Status) { s.CI = pr.CIPending }))
	if err := r.answer(first.ID, request.Answer{Option: 1}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("Send once CI reran: %v", err)
	}
	if got, err := r.store.GetRequest(r.ctx, first.ID); err != nil || got.State != store.RequestCancelled {
		t.Errorf("question once CI reran = %+v, %v", got, err)
	}

	r.apply(openPR(func(s *pr.Status) { s.HeadSHA = "def"; failing(s) }))
	second := r.only(store.RequestQuestion)
	r.apply(openPR(func(s *pr.Status) { s.HeadSHA = "fed"; failing(s) }))
	if got, err := r.store.GetRequest(r.ctx, second.ID); err != nil || got.State != store.RequestCancelled {
		t.Errorf("question for def once the head is fed = %+v, %v", got, err)
	}
	if q := payloadOf[request.Question](t, r.only(store.RequestQuestion)); q.Key != "ci_failed:fed" {
		t.Errorf("question = %+v, want one for fed", q)
	}
	msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: r.task.ID, State: store.MessagePending})
	if err != nil || slices.ContainsFunc(msgs, func(m store.Message) bool { return m.Kind == MessageCIFailed }) {
		t.Errorf("messages = %+v, %v; want no CI message", msgs, err)
	}
}

func TestTheTaskViewCarriesItsPRAndWaits(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewbot: true")
	if v, err := r.flow.TaskView(r.ctx, *r.task0(r.task.ID)); err != nil || v.PR != nil || v.OpeningSince.IsZero() {
		t.Fatalf("before a PR: pr = %+v, opening since %v, %v; want no PR and when the task moved to pr", v.PR, v.OpeningSince, err)
	}

	r.apply(openPR(func(s *pr.Status) {
		s.Requested = []string{"ana"}
		s.Reviews = []pr.Review{{Author: "bob", State: "APPROVED", At: time.Now()}, {Author: "ben", State: "APPROVED", At: time.Now()}}
	}))
	v, err := r.flow.TaskView(r.ctx, *r.task0(r.task.ID))
	if err != nil {
		t.Fatal(err)
	}
	if v.PR == nil || v.PR.Number != 7 || v.PR.CI != string(pr.CIPending) || v.PR.State != store.PROpen {
		t.Fatalf("pr = %+v", v.PR)
	}
	if !v.OpeningSince.IsZero() {
		t.Errorf("opening since = %v once the PR is open, want zero", v.OpeningSince)
	}
	if want := []store.PRReview{{Login: "bob", State: "APPROVED"}}; !slices.Equal(v.PR.Reviews, want) {
		t.Errorf("reviews = %+v, want %+v: the author's own approval is not one", v.PR.Reviews, want)
	}
	if !slices.Equal(v.PR.Waits, []store.WaitKind{store.WaitCI, store.WaitReviewers}) {
		t.Errorf("waits = %v, want ci and reviewers", v.PR.Waits)
	}
	if want := v.PR.CheckedAt.Add(prStaleMin); !v.PR.StaleAfter.Equal(want) {
		t.Errorf("stale after = %v, want %v: three 30s polls are under the minimum", v.PR.StaleAfter, want)
	}
}

// TestTheReviewersCardListsTheReviewTeam: with github.review_team set, Ben's
// card lists reviewbot, then the team by login, without the PR's author.
func TestTheReviewersCardListsTheReviewTeam(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewbot: true")
	r.reconfigure("repos:\n  hopper: {path: %s, github: column/hopper, reviewbot: true}\ngithub: {poll: 30s, review_team: column/core-eng}\n", r.origin.Clone)
	r.gh.members = `[{"login":"zed"},{"login":"ben"},{"login":"Alice"},{"login":"column-reviewbot"},{"login":"carol"}]`
	r.apply(openPR(nil))
	rv := payloadOf[request.Reviewers](t, r.only(store.RequestReviewers))
	if want := []string{pr.ReviewbotLogin, "Alice", "carol", "zed"}; !slices.Equal(rv.Suggested, want) {
		t.Errorf("suggested = %v, want %v", rv.Suggested, want)
	}
	if len(r.gh.calls) != 1 || !slices.Equal(r.gh.calls[0], []string{"api", "orgs/column/teams/core-eng/members?per_page=100"}) {
		t.Errorf("gh calls = %q", r.gh.calls)
	}
}

func TestAReviewTeamGitHubWillNotReadFallsBackToCodeOwners(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewbot: true")
	r.reconfigure("repos:\n  hopper: {path: %s, github: column/hopper, reviewbot: true}\ngithub: {poll: 30s, review_team: column/core-eng}\n", r.origin.Clone)
	r.gh.fail = "/teams/"
	r.apply(openPR(nil))
	if rv := payloadOf[request.Reviewers](t, r.only(store.RequestReviewers)); !slices.Equal(rv.Suggested, []string{pr.ReviewbotLogin}) {
		t.Errorf("suggested = %v, want the code-owner suggestions", rv.Suggested)
	}
}

// TestAnOpenReviewersCardTakesUpTheReviewTeam: a card raised before
// review_team was set gets the team's list at the next look, and the team is
// read from GitHub once for both looks.
func TestAnOpenReviewersCardTakesUpTheReviewTeam(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewbot: true")
	r.apply(openPR(nil))
	card := r.only(store.RequestReviewers)
	if rv := payloadOf[request.Reviewers](t, card); !slices.Equal(rv.Suggested, []string{pr.ReviewbotLogin}) {
		t.Fatalf("before the team, suggested = %v", rv.Suggested)
	}
	r.reconfigure("repos:\n  hopper: {path: %s, github: column/hopper, reviewbot: true}\ngithub: {poll: 30s, review_team: column/core-eng}\n", r.origin.Clone)
	r.gh.members = `[{"login":"zed"},{"login":"ben"},{"login":"alice"}]`
	r.apply(openPR(nil))
	r.apply(openPR(nil))
	got := r.only(store.RequestReviewers)
	if got.ID != card.ID {
		t.Errorf("the card was raised again as %s, want %s refreshed", got.ID, card.ID)
	}
	if rv := payloadOf[request.Reviewers](t, got); !slices.Equal(rv.Suggested, []string{pr.ReviewbotLogin, "alice", "zed"}) {
		t.Errorf("after the team, suggested = %v", rv.Suggested)
	}
	reads := 0
	for _, c := range r.gh.calls {
		if strings.Contains(strings.Join(c, " "), "/teams/") {
			reads++
		}
	}
	if reads != 1 {
		t.Errorf("the team was read %d times, want once", reads)
	}
}

// codeowners gives the task a worktree whose branch changes a file and
// carries a CODEOWNERS with rule.
func (r *startRig) codeowners(taskID, rule string) {
	r.t.Helper()
	r.origin.Commit("eng-owners", "owners", map[string]string{".github/CODEOWNERS": rule + "\n", "x.go": "package x\n"})
	dir := r.t.TempDir()
	r.origin.Git(dir, "clone", "--quiet", "--branch", "eng-owners", r.origin.Bare, ".")
	if _, err := r.store.UpdateTask(r.ctx, taskID, func(t *store.Task) error {
		t.Worktree = dir
		return nil
	}); err != nil {
		r.t.Fatal(err)
	}
}

// TestAStandaloneCardKeepsAnEmptyTeamAndCodeOwnersReviewbot: the people-only
// fallback and exclusion are a plan's; a standalone task's card lists what
// the team gives, and offers reviewbot when CODEOWNERS names it.
func TestAStandaloneCardKeepsAnEmptyTeamAndCodeOwnersReviewbot(t *testing.T) {
	t.Parallel()
	team := newPRRig(t, "reviewers: ask")
	team.reconfigure("repos:\n  hopper: {path: %s, github: column/hopper}\ngithub: {poll: 30s, review_team: column/core-eng}\n", team.origin.Clone)
	team.gh.members = `[{"login":"ben"}]`
	team.codeowners(team.task.ID, "* @alice")
	team.apply(openPR(func(s *pr.Status) { s.ReviewDecision = "REVIEW_REQUIRED" }))
	if rv := payloadOf[request.Reviewers](t, team.only(store.RequestReviewers)); len(rv.Suggested) != 0 || rv.People {
		t.Errorf("with an empty team, suggested = %v, people %v; want nobody, as before", rv.Suggested, rv.People)
	}

	owners := newPRRig(t, "reviewers: ask")
	owners.codeowners(owners.task.ID, "* @column-reviewbot")
	owners.apply(openPR(func(s *pr.Status) { s.ReviewDecision = "REVIEW_REQUIRED" }))
	if rv := payloadOf[request.Reviewers](t, owners.only(store.RequestReviewers)); !slices.Equal(rv.Suggested, []string{pr.ReviewbotLogin}) {
		t.Errorf("with CODEOWNERS naming reviewbot, suggested = %v, want it", rv.Suggested)
	}
}

// TestAnOpenReviewersCardFollowsTheRepoTurningReviewbotOff: a standalone
// task's open card drops reviewbot when the repo's setting does.
func TestAnOpenReviewersCardFollowsTheRepoTurningReviewbotOff(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewbot: true")
	r.reconfigure("repos:\n  hopper: {path: %s, github: column/hopper, reviewbot: true}\ngithub: {poll: 30s, review_team: column/core-eng}\n", r.origin.Clone)
	r.gh.members = `[{"login":"zed"},{"login":"alice"}]`
	r.apply(openPR(nil))
	card := r.only(store.RequestReviewers)
	if rv := payloadOf[request.Reviewers](t, card); !slices.Equal(rv.Suggested, []string{pr.ReviewbotLogin, "alice", "zed"}) {
		t.Fatalf("suggested = %v", rv.Suggested)
	}
	r.reconfigure("repos:\n  hopper: {path: %s, github: column/hopper}\ngithub: {poll: 30s, review_team: column/core-eng}\n", r.origin.Clone)
	r.apply(openPR(nil))
	got := r.only(store.RequestReviewers)
	if rv := payloadOf[request.Reviewers](t, got); got.ID != card.ID || !slices.Equal(rv.Suggested, []string{"alice", "zed"}) {
		t.Errorf("card %s suggested = %v, want %s with alice, zed", got.ID, rv.Suggested, card.ID)
	}
}

// TestAPRRepoWithADeployCommandRollsOutAtTheMerge: merging does not deploy
// it, so the merge goes to rollout naming the command, and the coder's
// hopper done records the rollout as the deploy.
func TestAPRRepoWithADeployCommandRollsOutAtTheMerge(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip, land_command: make land, deploy_command: make deploy-app")
	merged := openPR(func(s *pr.Status) { s.State, s.MergeSHA = pr.Merged, "m3rge" })
	r.apply(merged)
	if got := r.task0(r.task.ID); got.Stage != store.StageRollout {
		t.Fatalf("stage = %s, want rollout", got.Stage)
	}
	msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: r.task.ID, Kind: MessageRollout})
	if err != nil || len(msgs) != 1 || !strings.Contains(msgs[0].Body, "`make deploy-app`") {
		t.Fatalf("rollout messages = %+v, %v", msgs, err)
	}
	wantDeploys(t, r.store, r.task.ID)
	if _, err := r.flow.Done(r.ctx, r.sessionOf(r.task.ID), "Deployed the app."); err != nil {
		t.Fatal(err)
	}
	wantDeploys(t, r.store, r.task.ID, store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployRollout, SHA: "m3rge", Ref: "https://github.com/column/hopper/pull/7"})
}

// TestAShippedPRsFixIsTheNextAttemptWithItsOwnPR: a merged PR's task goes
// back to coding as attempt 2, which sets the merged PR aside. GitHub still
// lists that PR for the branch; it ships nothing for attempt 2, whose own
// PR's merge is its deploy.
func TestAShippedPRsFixIsTheNextAttemptWithItsOwnPR(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	sess := r.sessionOf(r.task.ID)
	first := openPR(func(s *pr.Status) { s.State, s.MergeSHA = pr.Merged, "m3rge" })
	r.apply(first)
	if _, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess, Stage: request.StageMerge, Summary: "x"}); err == nil {
		t.Error("ready merge on a merged PR")
	}
	if _, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess, Stage: request.StageCoding}); err != nil {
		t.Fatalf("ready coding after the merge shipped: %v", err)
	}
	tk := r.task0(r.task.ID)
	if tk.ShipAttempt != 2 || tk.PRURL != "" || tk.Stage != store.StageCoding {
		t.Fatalf("after ready coding: attempt %d, pr %q, stage %s", tk.ShipAttempt, tk.PRURL, tk.Stage)
	}
	if _, err := r.store.GetPR(r.ctx, r.task.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the merged PR is still the task's: %v", err)
	}
	r.setStage(r.task.ID, store.StagePR)
	r.apply(first)
	if _, err := r.store.GetPR(r.ctx, r.task.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the last attempt's PR was taken up again: %v", err)
	}
	if v, err := r.flow.TaskView(r.ctx, *r.task0(r.task.ID)); err != nil || v.Step != task.StepShipping {
		t.Errorf("attempt 2 with only the old PR: step %q, %v", v.Step, err)
	}
	second := openPR(func(s *pr.Status) {
		s.Number, s.URL, s.HeadSHA = 8, "https://github.com/column/hopper/pull/8", "def"
		s.State, s.MergeSHA = pr.Merged, "f1x"
	})
	r.apply(second)
	wantDeploys(t, r.store, r.task.ID,
		store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployMerge, SHA: "m3rge", Ref: "https://github.com/column/hopper/pull/7"},
		store.Deploy{Attempt: 2, Repo: "hopper", Kind: store.DeployMerge, SHA: "f1x", Ref: "https://github.com/column/hopper/pull/8"})
}

// TestARolloutFromBeforeTheUpgradeReadsItsMergeCommit: a PR merged before
// hopper stored merge commits has none; hopper done reads it from GitHub
// before it records the rollout, and refuses while GitHub won't say.
func TestARolloutFromBeforeTheUpgradeReadsItsMergeCommit(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	sess := r.sessionOf(r.task.ID)
	todo, err := r.flow.AddTodo(r.ctx, sess, "Apply the WAF rules", store.TodoNotStarted)
	if err != nil {
		t.Fatal(err)
	}
	r.apply(openPR(func(s *pr.Status) { s.State = pr.Merged }))
	if _, err := r.flow.FinishTodo(r.ctx, sess, todo.ID, ""); err != nil {
		t.Fatal(err)
	}
	r.gh.fail = "graphql"
	if _, err := r.flow.Done(r.ctx, sess, "Applied."); !errors.Is(err, validate.ErrInvalid) {
		t.Fatalf("done with GitHub failing: %v", err)
	}
	wantDeploys(t, r.store, r.task.ID)
	r.gh.fail = ""
	r.gh.graphql = `{"data":{"p0":{"pullRequest":{"number":7,"url":"https://github.com/column/hopper/pull/7","state":"MERGED",` +
		`"headRefOid":"abc","mergedAt":"2026-12-09T12:00:00Z","mergeCommit":{"oid":"0ld"},"commits":{"nodes":[]}}}}}`
	if _, err := r.flow.Done(r.ctx, sess, "Applied."); err != nil {
		t.Fatal(err)
	}
	wantDeploys(t, r.store, r.task.ID, store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployRollout, SHA: "0ld", Ref: "https://github.com/column/hopper/pull/7"})
}

// TestTheRolloutNamesTheDeployBesideOtherWork: open todos and terraform
// don't hide the repo's deploy command from the rollout message.
func TestTheRolloutNamesTheDeployBesideOtherWork(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip, land_command: make land, deploy_command: make deploy-app")
	if _, err := r.flow.AddTodo(r.ctx, r.sessionOf(r.task.ID), "Apply the WAF rules", store.TodoNotStarted); err != nil {
		t.Fatal(err)
	}
	r.gh.files = []string{"infra/terraform/waf/main.tf"}
	r.apply(openPR(func(s *pr.Status) { s.State = pr.Merged }))
	msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: r.task.ID, Kind: MessageRollout})
	if err != nil || len(msgs) != 1 {
		t.Fatalf("rollout messages = %+v, %v", msgs, err)
	}
	for _, want := range []string{"open todos (Apply the WAF rules)", "infra/terraform/waf/main.tf", "`make deploy-app`"} {
		if !strings.Contains(msgs[0].Body, want) {
			t.Errorf("rollout message lacks %q:\n%s", want, msgs[0].Body)
		}
	}
}

// TestAStaleMergeAnswerDoesNotMerge: a ready that cancels the merge card
// after Answer read it open, and finishes before the merge takes the claim,
// leaves the answer stale: it is refused before GitHub is asked, and the
// card the ready raised stays open for Ben.
func TestAStaleMergeAnswerDoesNotMerge(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(func(s *pr.Status) { s.CI, s.MergeState = pr.CIPassing, "CLEAN" }))
	card := r.only(store.RequestMerge)
	shape, err := request.Decode(card.Type, card.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: r.sessionOf(r.task.ID), Stage: request.StageMerge, Summary: "Not this one yet."}); err != nil {
		t.Fatal(err)
	}
	_, err = r.flow.answerPRCard(r.ctx, card, shape, request.Answer{Option: request.OptionMerge})
	wantInvalid(t, err, "already cancelled")
	for _, c := range r.gh.calls {
		if len(c) > 1 && c[0] == "pr" && c[1] == "merge" {
			t.Errorf("the stale answer merged: gh %q", c)
		}
	}
	if got := r.waits(); len(got) != 0 {
		t.Errorf("waits = %v, want none", got)
	}
	if again := r.only(store.RequestMerge); again.ID == card.ID {
		t.Errorf("open merge card = %s, want the one the ready raised", again.ID)
	}
}

// TestReadyWaitsWhileBensMergeCardMerges: the coder's hopper ready while
// Ben's merge answer is asking GitHub is refused, so no card replaces the
// one whose merge is in flight.
func TestReadyWaitsWhileBensMergeCardMerges(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(func(s *pr.Status) { s.CI, s.MergeState = pr.CIPassing, "CLEAN" }))
	card := r.only(store.RequestMerge)
	var readyErr error
	r.gh.before = func(ctx context.Context, args []string) {
		if len(args) > 1 && args[0] == "pr" && args[1] == "merge" {
			_, readyErr = r.flow.ReadyFor(ctx, ReadyCall{SessionID: r.sessionOf(r.task.ID), Stage: request.StageMerge, Summary: "Again."})
		}
	}
	if err := r.answer(card.ID, request.Answer{Option: request.OptionMerge}); err != nil {
		t.Fatal(err)
	}
	wantInvalid(t, readyErr, "a merge of "+r.task.ID+"'s PR is in flight")
	if got := r.waits(); !slices.Equal(got, []string{"merge:7"}) {
		t.Errorf("waits = %v, want the merge", got)
	}
	if got, err := r.store.GetRequest(r.ctx, card.ID); err != nil || got.State != store.RequestAnswered {
		t.Errorf("the merge card = %+v, %v; want answered", got, err)
	}
}
