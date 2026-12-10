package workflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
)

// toBensCard runs the harness's task through an agent review that approves,
// in a worktree with a change, and returns Ben's review card.
func (h *harness) toBensCard() (store.Request, *store.Session) {
	h.t.Helper()
	rev := h.inAgentReview()
	if _, err := h.flow.Approve(h.ctx, rev.ID, "Looks good."); err != nil {
		h.t.Fatalf("approve: %v", err)
	}
	open := h.open()
	if len(open) != 1 || open[0].Type != store.RequestReview {
		h.t.Fatalf("open = %+v, want Ben's review card", open)
	}
	return open[0], rev
}

func (h *harness) withDocs() string {
	h.t.Helper()
	dir := filepath.Join(h.t.TempDir(), "docs")
	h.flow.docsDir = dir
	return dir
}

func TestBensCardListsADiffSnapshot(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	docs := h.withDocs()
	o := h.inWorktree()
	h.change(o)

	card, _ := h.toBensCard()
	r := payloadOf[request.Review](t, card)
	if r.Checkpoint != request.CheckpointBeforePR || r.Round != 1 || r.Summary != "Looks good." {
		t.Errorf("review = %+v, want round 1 of before_pr with the reviewer's summary", r)
	}
	if len(r.Items) != 1 || r.Items[0].Kind != request.ItemDiff || r.Items[0].DocID == "" {
		t.Fatalf("items = %+v, want the diff", r.Items)
	}
	doc, data, err := h.flow.DocRaw(h.ctx, r.Items[0].DocID)
	if err != nil {
		t.Fatalf("raw: %v", err)
	}
	if doc.Kind != store.DocDiff || doc.Round != 1 || doc.TaskID != h.task.ID || filepath.Dir(doc.Path) != filepath.Join(docs, h.task.ID) {
		t.Errorf("doc = %+v", doc)
	}
	if !strings.Contains(string(data), "diff --git a/feature.txt b/feature.txt") || !strings.Contains(string(data), "+x") {
		t.Errorf("diff:\n%s", data)
	}
}

func TestBensCardWithoutADiffStillGoesOut(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withDocs()
	h.inWorktree()

	card, _ := h.toBensCard()
	if r := payloadOf[request.Review](t, card); len(r.Items) != 0 || r.Checkpoint != request.CheckpointBeforePR {
		t.Errorf("review = %+v, want a card with no items", r)
	}
}

func TestBenApprovesAndTheCoderOpensThePR(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withDocs()
	h.change(h.inWorktree())
	card, _ := h.toBensCard()

	h.answer(card.ID, 1)
	if len(h.sent) != 0 {
		t.Errorf("sent %q; the approval goes through the outbox, not a paste", h.sent)
	}
	if got := h.stage(); got != store.StagePR {
		t.Errorf("stage = %s, want pr", got)
	}
	pending := h.pending(store.SessionRoleMain)
	if len(pending) != 1 || pending[0].Kind != MessageOpenPR || !strings.Contains(pending[0].Body, "Ben approved the diff for") {
		t.Fatalf("pending = %+v, want the pr message", pending)
	}
	if got, _ := h.store.GetRequest(h.ctx, card.ID); got.State != store.RequestAnswered {
		t.Errorf("card state = %s, want answered", got.State)
	}

	h.coderTurn()
	if open := h.open(); len(open) != 0 {
		t.Errorf("open after the pr turn = %+v; an idle coder in stage pr raises nothing", open)
	}
	if got := h.stage(); got != store.StagePR {
		t.Errorf("stage after the pr turn = %s, want pr", got)
	}
}

func TestBenRedirectsAndTheLoopStartsAgain(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withDocs()
	h.change(h.inWorktree())
	card, rev := h.toBensCard()

	if _, _, err := h.flow.Answer(h.ctx, card.ID, request.Answer{Text: "Rename y to z too."}); err != nil {
		t.Fatalf("redirect: %v", err)
	}
	if got := h.stage(); got != store.StageCoding {
		t.Errorf("stage = %s, want coding", got)
	}
	if _, err := h.store.GetLoop(h.ctx, h.task.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("loop after the redirect: %v, want none", err)
	}
	pending := h.pending(store.SessionRoleMain)
	if len(pending) != 1 || pending[0].Kind != MessageBenRedirect || !strings.Contains(pending[0].Body, "Rename y to z too.") {
		t.Fatalf("pending = %+v, want Ben's text", pending)
	}

	h.coderTurn()
	if got := h.stage(); got != store.StageReview {
		t.Fatalf("stage after the coder's turn = %s, want review", got)
	}
	if l := h.loop(); l.Phase != store.LoopPhaseAgent || l.Round != 1 || l.WaitingOn != store.WaitingOnReviewer {
		t.Errorf("loop = %+v, want a new agent review at round one", l)
	}
	kickoff := h.pending(store.SessionRoleReview)
	if len(kickoff) != 1 || kickoff[0].Kind != MessageReviewKickoff {
		t.Fatalf("reviewer pending = %+v, want the kickoff", kickoff)
	}

	if err := h.deliver(); err != nil {
		t.Fatal(err)
	}
	h.startTurn(rev.ID)
	if _, err := h.flow.Approve(h.ctx, rev.ID, "Now z too."); err != nil {
		t.Fatalf("approve again: %v", err)
	}
	open := h.open()
	if len(open) != 1 {
		t.Fatalf("open = %+v, want Ben's second card", open)
	}
	r := payloadOf[request.Review](t, open[0])
	if r.Round != 2 || len(r.Items) != 1 {
		t.Fatalf("second card = %+v, want round 2 with a diff", r)
	}
	doc, _, err := h.flow.DocRaw(h.ctx, r.Items[0].DocID)
	if err != nil || doc.Round != 2 {
		t.Errorf("second diff = %+v, %v; want round 2", doc, err)
	}
}

func TestACheckpointAnswerAfterTheTaskMovedOnDoesNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.change(h.inWorktree())
	card, _ := h.toBensCard()
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.Stage = store.StagePR
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if _, _, err := h.flow.Answer(h.ctx, card.ID, request.Answer{Text: "too late"}); err != nil {
		t.Fatalf("answer: %v", err)
	}
	if got := h.stage(); got != store.StagePR {
		t.Errorf("stage = %s, want pr", got)
	}
	if pending := h.pending(store.SessionRoleMain); len(pending) != 0 {
		t.Errorf("pending = %+v, want nothing", pending)
	}
}

func TestAnUnusedDiffSnapshotIsRemoved(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	docs := h.withDocs()
	h.change(h.inWorktree())
	h.toBensCard()

	// Ben already has it, so turning agent review off takes a snapshot and
	// then uses none.
	if _, err := h.flow.SetSetting(h.ctx, SettingChange{TaskID: h.task.ID, Setting: task.SettingAgentReview}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(docs, h.task.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("docs dir has %d files, want the card's one", len(entries))
	}
}

func TestAnAgentReviewCannotSetTheDaemonsFields(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.started(h.sess.ID)
	for name, r := range map[string]request.Review{
		"an item of kind url":  {Summary: "s", Items: []request.Item{{Kind: request.ItemURL, URL: "https://example.com"}}},
		"an item of kind diff": {Summary: "s", Items: []request.Item{{Kind: request.ItemDiff, DocID: "d-x"}}},
		"round":                {Summary: "s", Round: 2},
		"checkpoint":           {Summary: "s", Checkpoint: request.CheckpointBeforePR},
	} {
		_, err := h.flow.Review(h.ctx, h.sess.ID, r)
		wantInvalid(t, err, name+" is set only on reviews the daemon raises")
	}
}

func TestCheckpointAsksOnlyWithItsSettingOn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	var asked, acted int
	ask := func(context.Context, store.Tx) error { asked++; return nil }
	act := func(context.Context, store.Tx) error { acted++; return nil }
	check := func(cp Checkpoint) error {
		return h.store.InTx(h.ctx, func(tx store.Tx) error {
			return h.flow.checkpoint(h.ctx, tx, h.task.ID, cp, ask, act)
		})
	}
	all := []Checkpoint{request.CheckpointBeforePR, request.CheckpointBeforeReviewers, request.CheckpointBeforeMerge}
	for _, cp := range all {
		if err := check(cp); err != nil {
			t.Errorf("%s: %v", cp, err)
		}
	}
	if asked != 3 || acted != 0 {
		t.Errorf("asked %d, acted %d; want 3 and 0", asked, acted)
	}

	h.flow.cfg.Checkpoints.BeforePR = config.CheckpointAuto
	if err := check(request.CheckpointBeforePR); err != nil || asked != 3 || acted != 1 {
		t.Errorf("auto by config: err %v, asked %d, acted %d", err, asked, acted)
	}
	h.set(task.SettingBeforePR, true)
	h.set(task.SettingBeforeMerge, false)
	for _, cp := range all {
		if err := check(cp); err != nil {
			t.Errorf("%s: %v", cp, err)
		}
	}
	if asked != 5 || acted != 2 {
		t.Errorf("asked %d, acted %d; want 5 and 2", asked, acted)
	}
	if auto := autoEvents(t, h.store, h.task.ID); len(auto) != 2 {
		t.Errorf("recorded %+v, want both acts", auto)
	}
}

func TestTrimDiff(t *testing.T) {
	t.Parallel()
	file := func(name string, lines int) string {
		var b strings.Builder
		fmt.Fprintf(&b, "diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n@@ -0,0 +1,%d @@\n", name, name, name, name, lines)
		for i := range lines {
			fmt.Fprintf(&b, "+line %d\n", i)
		}
		return b.String()
	}
	a, b, c := file("a", 2), file("b", 2), file("c", 50)
	whole := a + b + c
	for _, tc := range []struct {
		name      string
		diff      string
		limit     int
		want      string
		wantTitle string
	}{
		{"one file", a, 1 << 20, a, "Diff (1 file)"},
		{"fits", whole, 1 << 20, whole, "Diff (3 files)"},
		{"drops the files past the limit", whole, len(a) + len(b) + 10, a + b, "Diff (first 2 of 3 files)"},
		{"cuts a first file too big alone", c + a, 100, c[:strings.LastIndexByte(c[:100], '\n')+1], "Diff (the first of 2 files, cut short)"},
	} {
		got, title := trimDiff([]byte(tc.diff), tc.limit)
		if string(got) != tc.want || title != tc.wantTitle {
			t.Errorf("%s: got %q %q, want %q %q", tc.name, got, title, tc.want, tc.wantTitle)
		}
	}
}

// TestARestartedLoopDoesNotReuseTheOldLoopsNotes: after Ben's redirect the
// new loop's round one is answered without a note, and the reviewer is not
// sent the first loop's round-one note.
func TestARestartedLoopDoesNotReuseTheOldLoopsNotes(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.change(h.inWorktree())
	rev := h.inAgentReview()
	h.feedback(rev, "Rename x.")
	if _, err := h.flow.Ready(h.ctx, h.sess.ID, "old note from the first loop"); err != nil {
		t.Fatalf("ready: %v", err)
	}
	h.coderTurn()
	h.reviewerTurn(rev)
	if _, err := h.flow.Approve(h.ctx, rev.ID, "Fine."); err != nil {
		t.Fatalf("approve: %v", err)
	}
	card := h.open()[0]
	if _, _, err := h.flow.Answer(h.ctx, card.ID, request.Answer{Text: "One more thing."}); err != nil {
		t.Fatalf("redirect: %v", err)
	}
	h.coderTurn()
	h.reviewerTurn(rev)
	h.feedback(rev, "And this.")
	h.coderTurn()

	var rereview *store.Message
	for _, m := range h.pending(store.SessionRoleReview) {
		if m.Kind == MessageLoopRereview {
			rereview = &m
		}
	}
	if rereview == nil {
		t.Fatalf("pending for the reviewer = %+v, want the re-review", h.pending(store.SessionRoleReview))
	}
	if strings.Contains(rereview.Body, "old note") {
		t.Errorf("the re-review carries the first loop's note:\n%s", rereview.Body)
	}
}

// TestACheckpointAnswerIsCheckedInItsTransaction: a card answered after
// Answer read it is refused, and nothing moves.
func TestACheckpointAnswerIsCheckedInItsTransaction(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.change(h.inWorktree())
	card, _ := h.toBensCard()
	if _, err := h.store.UpdateRequest(h.ctx, card.ID, store.EventRequestAnswered, func(r *store.Request) error {
		r.State = store.RequestAnswered
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	_, err := h.flow.answerCheckpoint(h.ctx, card.ID, payloadOf[request.Review](t, card), request.Answer{Option: 1})
	wantInvalid(t, err, "is already answered")
	if got := h.stage(); got != store.StageReview {
		t.Errorf("stage = %s, want review", got)
	}
	if pending := h.pending(store.SessionRoleMain); len(pending) != 0 {
		t.Errorf("pending = %+v, want nothing", pending)
	}
}

func TestApprovingDoesNotHandBensNextStepToTheAgent(t *testing.T) {
	t.Parallel()
	if got := reviewApproved("r-1", "Ben: Move ENG-1 to Done in Linear"); strings.Contains(got, "Move ENG-1") ||
		!strings.Contains(got, "Carry on with the next step in your brief") {
		t.Errorf("approved with Ben's step: %q", got)
	}
	if got := reviewApproved("r-1", "Open the PR"); !strings.HasSuffix(got, "Go ahead with your proposed next step: Open the PR") {
		t.Errorf("approved with the agent's step: %q", got)
	}
}
