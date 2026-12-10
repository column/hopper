package workflow

import (
	"strings"
	"testing"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

func TestAFinishedCritReviewSendsItsCommentsAsThreads(t *testing.T) {
	h := newHarness(t)
	h.withDocs()
	h.change(h.inWorktree())
	card, _ := h.toBensCard()
	diff := payloadOf[request.Review](t, card).Items[0].DocID

	target, err := h.flow.CritTarget(h.ctx, h.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if target.Card != card.ID || target.Dir == "" || len(target.Base) != 40 {
		t.Errorf("target = %+v, want the worktree, origin's head and card %s", target, card.ID)
	}

	long := strings.Repeat("é", ThreadLimit) + "the end"
	err = h.flow.FinishReview(h.ctx, h.task.ID, card.ID, []ReviewComment{
		{File: "feature.txt", From: 1, To: 1, Quote: "x", Body: "Why x?"},
		{File: "feature.txt", From: 7, To: 7, Quote: "q", Body: long},
		{File: "feature.txt", Side: "old", From: 2, To: 3, Body: "Keep these."},
		{File: "feature.txt", Side: "LEFT", From: 5, Body: "One line."},
		{File: "feature.txt", Body: "Rename the file."},
		{Body: "Split this into two PRs."},
	})
	if err != nil {
		t.Fatal(err)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v; the comments answer the card", open)
	}
	pending := h.pending(store.SessionRoleMain)
	if len(pending) != 1 || pending[0].Kind != MessageComments {
		t.Fatalf("pending = %+v, want one comments message", pending)
	}
	for _, want := range []string{
		"on feature.txt, line 1 of the new file:\n> x\nWhy x?",
		"on feature.txt, lines 2-3 of the old file:\nKeep these.",
		"on feature.txt, the whole file:\nRename the file.",
		"on the whole diff:\nSplit this into two PRs.",
		"on feature.txt, line 5 of the new file:\nOne line.",
		"on feature.txt, line 7 of the new file:\n> q\n" + strings.Repeat("é", ThreadLimit) + "\n",
		"on feature.txt, line 7 of the new file:\nthe end",
	} {
		if !strings.Contains(pending[0].Body, want) {
			t.Errorf("message lacks %q:\n%s", want, pending[0].Body)
		}
	}
	threads, err := h.flow.Threads(h.ctx, h.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 7 || threads[0].DocID != diff || threads[0].Round != 1 {
		t.Errorf("threads = %+v, want seven on the card's diff %s", threads, diff)
	}
}

func TestAFailedCritSendLeavesNoDraftsToSendTwice(t *testing.T) {
	h := newHarness(t)
	h.withDocs()
	h.change(h.inWorktree())
	card, _ := h.toBensCard()
	err := h.flow.FinishReview(h.ctx, h.task.ID, card.ID, []ReviewComment{
		{File: "feature.txt", From: 1, To: 1, Body: "Why x?"},
		{File: "feature.txt", From: 2, To: 2, Body: "   "},
	})
	if err == nil {
		t.Fatal("a comment with no text was sent")
	}
	threads, err := h.flow.Threads(h.ctx, h.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 0 || len(h.open()) != 1 {
		t.Errorf("threads = %+v, open = %+v; want the card open and no drafts", threads, h.open())
	}
}

func TestAFinishedCritReviewWithNoCommentsApproves(t *testing.T) {
	h := newHarness(t)
	h.withDocs()
	h.change(h.inWorktree())
	card, _ := h.toBensCard()
	if err := h.flow.FinishReview(h.ctx, h.task.ID, card.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got := h.stage(); got != store.StagePR {
		t.Errorf("stage = %s, want pr: no comments approves", got)
	}
	if err := h.flow.FinishReview(h.ctx, h.task.ID, card.ID, nil); err != nil {
		t.Errorf("approving a card already answered: %v", err)
	}
	wantInvalid(t, h.flow.FinishReview(h.ctx, h.task.ID, card.ID, []ReviewComment{{Body: "late"}}), "closed before its 1 crit comments were sent")
	wantInvalid(t, h.flow.FinishReview(h.ctx, "t-other", card.ID, nil), "is not a review card of task t-other")
}

func TestTheOpenCritReviewsPortIsReachable(t *testing.T) {
	h := newHarness(t)
	h.flow.critPort = func(taskID string) int {
		if taskID == h.task.ID {
			return 41234
		}
		return 0
	}
	if err := h.flow.CheckBoxPort(h.ctx, h.task.ID, 41234); err != nil {
		t.Errorf("the crit port: %v", err)
	}
	wantInvalid(t, h.flow.CheckBoxPort(h.ctx, h.task.ID, 41235), "has no link to box:41235")
}
