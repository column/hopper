package workflow

import (
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/testkit/fakelinear"
)

// newAdoptRig is a coding task in hopper, a repo that lands on main and asks
// for no reviewers, beside column, a repo whose PRs ask Ben for reviewers.
func newAdoptRig(t *testing.T) (*prRig, *store.Session) {
	t.Helper()
	r := newPRRig(t, "")
	r.reconfigure("repos:\n  hopper: {path: %s, github: column/hopper, reviewers: skip, land: main, land_command: make land}\n"+
		"  column: {path: %s, github: column/column, reviewers: ask}\n", r.origin.Clone, r.origin.Clone)
	r.setStage(r.task.ID, store.StageCoding)
	return r, r.liveSession(r.task.ID)
}

func TestAPRTheCoderLinksIsAdoptedWithItsReposPolicy(t *testing.T) {
	t.Parallel()
	r, sess := newAdoptRig(t)
	review, err := r.store.CreateRequest(r.ctx, store.Request{TaskID: r.task.ID, SessionID: sess.ID, Type: store.RequestReview,
		Payload: []byte(`{"summary":"PR is blocked on a review"}`), RaisedBy: store.RaisedByDaemon})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := r.flow.SetLink(r.ctx, sess.ID, "https://github.com/column/column/issues/3", ""); err != nil {
		t.Fatal(err)
	}
	if got := r.task0(r.task.ID); got.Stage != store.StageCoding || got.PRURL != "" {
		t.Fatalf("an issue link adopted: %+v", got)
	}

	if _, err := r.flow.SetLink(r.ctx, sess.ID, "https://github.com/column/column/pull/40298/files", "PR"); err != nil {
		t.Fatal(err)
	}
	got := r.task0(r.task.ID)
	if got.Stage != store.StagePR || got.PRURL != "https://github.com/column/column/pull/40298" {
		t.Fatalf("after the PR link: stage %s, pr_url %q", got.Stage, got.PRURL)
	}
	if msgs := r.pending(MessagePRAdopted); len(msgs) != 1 || !strings.Contains(msgs[0].Body, "column/column/pull/40298") {
		t.Errorf("adopted messages = %+v", msgs)
	}
	if rq, err := r.store.GetRequest(r.ctx, review.ID); err != nil || rq.State != store.RequestCancelled {
		t.Errorf("the review card after adoption = %+v, %v; want cancelled", rq, err)
	}
	if repo, ok := r.flow.PRRepoOf(*got); !ok || repo.GitHub != "column/column" {
		t.Errorf("PRRepoOf = %+v, %v; want column/column", repo, ok)
	}
	if _, ok := r.flow.landRepo(*got); ok {
		t.Error("a task with a PR would land on main")
	}

	if _, err := r.flow.SetLink(r.ctx, sess.ID, "https://github.com/column/column/pull/1", ""); err != nil {
		t.Fatal(err)
	}
	if url := r.task0(r.task.ID).PRURL; url != "https://github.com/column/column/pull/40298" {
		t.Errorf("a second PR link replaced the first: %q", url)
	}

	r.deliverAll()
	r.apply(openPR(func(s *pr.Status) {
		s.Number, s.URL, s.Title = 40298, "https://github.com/column/column/pull/40298", "jpow schedule post location"
	}))
	card := r.only(store.RequestReviewers)
	if rv := payloadOf[request.Reviewers](t, card); rv.PR.Number != 40298 {
		t.Errorf("reviewers card = %+v", rv)
	}
}

func TestLinkingAPRAgainAdoptsOneLinkedBefore(t *testing.T) {
	t.Parallel()
	r, sess := newAdoptRig(t)
	r.setStage(r.task.ID, store.StageLanding)
	const url = "https://github.com/column/column/pull/9"
	if _, err := r.flow.SetLink(r.ctx, sess.ID, url, "PR"); err != nil {
		t.Fatal(err)
	}
	if got := r.task0(r.task.ID); got.PRURL != "" {
		t.Fatalf("a task in landing adopted: %+v", got)
	}
	r.setStage(r.task.ID, store.StageCoding)
	before := r.linkEventsOf(r.task.ID)
	if _, err := r.flow.SetLink(r.ctx, sess.ID, url, "PR"); err != nil {
		t.Fatal(err)
	}
	if got := r.task0(r.task.ID); got.Stage != store.StagePR || got.PRURL != url {
		t.Errorf("linking again: stage %s, pr_url %q", got.Stage, got.PRURL)
	}
	if after := r.linkEventsOf(r.task.ID); after != before {
		t.Errorf("linking again recorded %d link events", after-before)
	}
}

func TestAPRLinkedInReviewIsRecordedButTheStageStays(t *testing.T) {
	t.Parallel()
	r, sess := newAdoptRig(t)
	r.setStage(r.task.ID, store.StageReview)
	if _, err := r.flow.SetLink(r.ctx, sess.ID, "https://github.com/column/column/pull/9", ""); err != nil {
		t.Fatal(err)
	}
	got := r.task0(r.task.ID)
	if got.Stage != store.StageReview || got.PRURL != "https://github.com/column/column/pull/9" {
		t.Errorf("in review: stage %s, pr_url %q", got.Stage, got.PRURL)
	}
	if msgs := r.pending(MessagePRAdopted); len(msgs) != 0 {
		t.Errorf("told the coder in review: %+v", msgs)
	}
	opts := r.flow.defaultOptions(*got, request.StageBen)
	if len(opts) == 0 || opts[0].Action != request.DoPR {
		t.Errorf("Ben's options = %+v, want approve → PR", opts)
	}
}

func TestAChatWithALinkedPRIsPromotedIntoStagePR(t *testing.T) {
	t.Parallel()
	r := newChatRig(t, "default_repo: hopper\n")
	fake := r.withLinear()
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Parent", State: "In Progress"})
	chat, err := r.flow.NewChat(r.ctx, "hopper")
	if err != nil {
		t.Fatal(err)
	}
	sess := r.liveSession(chat.ID)
	if _, err := r.flow.SetLink(r.ctx, sess.ID, "https://github.com/column/column/pull/40298", "PR"); err != nil {
		t.Fatal(err)
	}
	if got := r.task(chat.ID); got.PRURL != "" {
		t.Fatalf("a chat adopted its PR: %+v", got)
	}
	promoted, err := r.flow.Promote(r.ctx, Promotion{SessionID: sess.ID, Title: "jpow schedule post location", Parent: "ENG-1"})
	if err != nil {
		t.Fatal(err)
	}
	if promoted.Stage != store.StagePR || promoted.PRURL != "https://github.com/column/column/pull/40298" {
		t.Errorf("promoted = stage %s, pr_url %q", promoted.Stage, promoted.PRURL)
	}
	msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: chat.ID, State: store.MessagePending})
	if err != nil {
		t.Fatal(err)
	}
	var kinds []store.MessageKind
	for _, m := range msgs {
		kinds = append(kinds, m.Kind)
	}
	if !slices.Equal(kinds, []store.MessageKind{MessagePromoted, MessagePRAdopted}) {
		t.Errorf("pending messages = %v", kinds)
	}
}

func (r *startRig) linkEventsOf(taskID string) int {
	r.t.Helper()
	events, err := r.store.LinkEvents(r.ctx, taskID)
	if err != nil {
		r.t.Fatal(err)
	}
	return len(events)
}
