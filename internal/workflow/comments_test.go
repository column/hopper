package workflow

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

func (h *harness) draft(d Draft) *store.Comment {
	h.t.Helper()
	c, err := h.flow.DraftComment(h.ctx, d)
	if err != nil {
		h.t.Fatalf("draft %+v: %v", d, err)
	}
	return c
}

func (h *harness) show(name string, data []byte) *store.Doc {
	h.t.Helper()
	path := filepath.Join(h.t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		h.t.Fatal(err)
	}
	doc, err := h.flow.Show(h.ctx, h.sess.ID, path, "")
	if err != nil {
		h.t.Fatalf("show %s: %v", name, err)
	}
	return doc
}

func (h *harness) reply(thread, body string) {
	h.t.Helper()
	if _, err := h.flow.ReplyThread(h.ctx, h.sess.ID, thread, body); err != nil {
		h.t.Fatalf("reply in %s: %v", thread, err)
	}
}

func (h *harness) comment(id string) *store.Comment {
	h.t.Helper()
	c, err := h.store.GetComment(h.ctx, id)
	if err != nil {
		h.t.Fatalf("get comment %s: %v", id, err)
	}
	return c
}

// commentedRound puts the task in Ben's review with two threads sent to the
// coder, one on the diff and one on a doc the coder showed, and returns them.
func (h *harness) commentedRound() (onDiff, onDoc *store.Comment) {
	h.t.Helper()
	h.withDocs()
	h.change(h.inWorktree())
	card, _ := h.toBensCard()
	r := payloadOf[request.Review](h.t, card)
	plan := h.show("plan.md", []byte("# Plan\n\nStep one.\nStep two.\n"))
	onDiff = h.draft(Draft{DocID: r.Items[0].DocID, Anchor: store.Anchor{File: "feature.txt", Side: "new", From: 1, To: 1}, Quote: "x", Body: "Why x?"})
	onDoc = h.draft(Draft{DocID: plan.ID, Anchor: store.Anchor{From: 3, To: 4}, Quote: "Step one.\nStep two.", Body: "Swap these."})
	if onDiff.State != store.CommentDraft || onDiff.Round != 1 || !onDiff.Root() {
		h.t.Fatalf("draft = %+v, want a round 1 draft that starts its thread", onDiff)
	}
	h.answer(card.ID, 2)
	return onDiff, onDoc
}

func TestBenSendsCommentsAndTheCoderAnswersEveryThread(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	onDiff, onDoc := h.commentedRound()

	if got := h.loop(); got.Phase != store.LoopPhaseBen || got.WaitingOn != store.WaitingOnCoder {
		t.Errorf("loop = %+v, want Ben's phase waiting on the coder", got)
	}
	if got := h.stage(); got != store.StageReview {
		t.Errorf("stage = %s, want review", got)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v; sending answers the card", open)
	}
	for _, c := range []*store.Comment{onDiff, onDoc} {
		if got := h.comment(c.ID); got.State != store.CommentSent || got.Round != 1 {
			t.Errorf("%s = %+v, want sent in round 1", c.ID, got)
		}
	}
	pending := h.pending(store.SessionRoleMain)
	if len(pending) != 1 || pending[0].Kind != MessageComments {
		t.Fatalf("pending = %+v, want one comments message", pending)
	}
	body := pending[0].Body
	for _, want := range []string{
		"round 1",
		"Thread " + onDiff.ID + " on feature.txt, line 1 of the new file:\n> x\nWhy x?",
		"Thread " + onDoc.ID + ` on "plan.md" (doc `,
		"lines 3-4:\n> Step one.\n> Step two.\nSwap these.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("message lacks %q:\n%s", want, body)
		}
	}

	if err := h.deliver(); err != nil {
		t.Fatal(err)
	}
	h.startTurn(h.sess.ID)
	h.setBrief(briefFields("Answered Ben."))
	h.reply(onDiff.ID, "x is the flag.")
	h.reply(onDoc.ID, "Swapped.")
	if block := h.beforeTurnEnd(); block != "" {
		t.Errorf("block after both replies = %q", block)
	}
	if got := h.comment(onDoc.ID); got.State != store.CommentAnswered {
		t.Errorf("replied thread = %+v, want answered", got)
	}
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}

	open := h.open()
	if len(open) != 1 {
		t.Fatalf("open = %+v, want round 2's card", open)
	}
	r := payloadOf[request.Review](t, open[0])
	if r.Round != 2 || r.Checkpoint != request.CheckpointBeforePR || len(r.Items) != 1 || r.Items[0].Kind != request.ItemDiff {
		t.Errorf("round 2 = %+v, want a before_pr card with a new diff", r)
	}
	if r.Items[0].DocID == onDiff.DocID {
		t.Errorf("round 2 reuses round 1's snapshot %s", onDiff.DocID)
	}
	if got := h.loop(); got.WaitingOn != store.WaitingOnBen {
		t.Errorf("loop = %+v, want waiting on Ben", got)
	}

	threads, err := h.flow.Threads(h.ctx, h.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 2 || threads[0].ID != onDiff.ID || threads[0].Round != 1 || len(threads[0].Comments) != 2 ||
		threads[0].Comments[1].Author != store.AuthorCoder || threads[0].Comments[1].Body != "x is the flag." {
		t.Errorf("threads = %+v", threads)
	}
	if _, err := h.flow.ResolveThread(h.ctx, onDiff.ID); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got := h.comment(onDiff.ID); got.State != store.CommentResolved {
		t.Errorf("resolved thread = %+v", got)
	}

	h.answer(open[0].ID, 1)
	if got := h.stage(); got != store.StagePR {
		t.Errorf("stage after approving round 2 = %s, want pr", got)
	}
}

func TestACoderThatIgnoresThreadsIsNotHeldAndBenGetsTheRound(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	onDiff, onDoc := h.commentedRound()
	if err := h.deliver(); err != nil {
		t.Fatal(err)
	}
	h.startTurn(h.sess.ID)
	block := h.beforeTurnEnd()
	if strings.Contains(block, onDiff.ID) || strings.Contains(block, onDoc.ID) || !strings.Contains(block, "hopper brief set") {
		t.Errorf("block = %q, want the missing brief alone", block)
	}
	h.setBrief(briefFields("Done."))
	if block := h.beforeTurnEnd(); block != "" {
		t.Errorf("second block = %q", block)
	}
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if open := h.open(); len(open) != 1 || payloadOf[request.Review](t, open[0]).Round != 2 {
		t.Errorf("open = %+v, want round 2 with the threads unanswered", open)
	}
}

func TestAFollowUpDraftedBeforeTheCodersReplyStillNeedsOne(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	onDiff, onDoc := h.commentedRound()
	if err := h.deliver(); err != nil {
		t.Fatal(err)
	}
	h.startTurn(h.sess.ID)
	followUp := h.draft(Draft{ThreadID: onDiff.ID, Body: "And rename it."})
	h.setBrief(briefFields("Answered Ben."))
	h.reply(onDiff.ID, "x is the flag.")
	h.reply(onDoc.ID, "Swapped.")
	if block := h.beforeTurnEnd(); block != "" {
		t.Fatalf("block = %q; both threads have a reply", block)
	}
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.SendComments(h.ctx, h.task.ID); err != nil {
		t.Fatalf("send round 2: %v", err)
	}
	if got := h.comment(followUp.ID); got.State != store.CommentSent || got.Round != 2 {
		t.Errorf("follow-up = %+v, want sent in round 2", got)
	}

	h.startTurn(h.sess.ID)
	h.setBrief(briefFields("Renamed."))
	threads, err := h.flow.Threads(h.ctx, h.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if threads[0].State != store.CommentSent || threads[1].State != store.CommentAnswered {
		t.Errorf("thread states = %s, %s; want sent, answered", threads[0].State, threads[1].State)
	}
}

func TestSendingNeedsDrafts(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withDocs()
	h.change(h.inWorktree())
	card, _ := h.toBensCard()
	_, err := h.flow.SendComments(h.ctx, h.task.ID)
	wantInvalid(t, err, "no draft comments to send")
	if got, _ := h.store.GetRequest(h.ctx, card.ID); got.State != store.RequestOpen {
		t.Errorf("card = %s; a refused send leaves it open", got.State)
	}
}

func TestCommentsWithNoCardGoToTheAgentAsAMessage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withDocs()
	plan := h.show("plan.md", []byte("one\ntwo\n"))
	_, err := h.flow.SendComments(h.ctx, h.task.ID)
	wantInvalid(t, err, "no draft comments to send")

	c := h.draft(Draft{DocID: plan.ID, Anchor: store.Anchor{From: 2, To: 2}, Quote: "two", Body: "Say three."})
	req, err := h.flow.SendComments(h.ctx, h.task.ID)
	if err != nil || req != nil {
		t.Fatalf("send = %v, %v; want sent with no card", req, err)
	}
	if got := h.comment(c.ID); got.State != store.CommentSent {
		t.Errorf("comment = %s, want sent", got.State)
	}
	pending := h.pending(store.SessionRoleMain)
	if len(pending) != 1 || pending[0].Kind != MessageComments ||
		!strings.Contains(pending[0].Body, "Thread "+c.ID) || !strings.Contains(pending[0].Body, "Say three.") {
		t.Fatalf("pending = %+v, want one comments message with the thread", pending)
	}

	h.reply(c.ID, "Done.")
	if got := h.comment(c.ID); got.State != store.CommentAnswered {
		t.Errorf("thread = %s after the reply, want answered", got.State)
	}
}

func TestDraftsAreEditedDeletedAndCheckedAgainstTheirDoc(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withDocs()
	h.change(h.inWorktree())
	card, _ := h.toBensCard()
	diff := payloadOf[request.Review](t, card).Items[0].DocID
	plan := h.show("plan.md", []byte("one\ntwo\n"))
	pic := h.show("shot.png", append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 32)...))
	if pic.Kind != store.DocImage || !strings.HasSuffix(pic.Path, ".png") || pic.Title != "shot.png" {
		t.Errorf("image doc = %+v", pic)
	}

	for name, d := range map[string]Draft{
		"a file on markdown":   {DocID: plan.ID, Anchor: store.Anchor{File: "a", From: 1, To: 1}, Body: "b"},
		"no lines on markdown": {DocID: plan.ID, Body: "b"},
		"backwards lines":      {DocID: plan.ID, Anchor: store.Anchor{From: 2, To: 1}, Body: "b"},
		"no side on the diff":  {DocID: diff, Anchor: store.Anchor{File: "a", From: 1, To: 1}, Body: "b"},
		"lines on an image":    {DocID: pic.ID, Anchor: store.Anchor{From: 1, To: 1}, Body: "b"},
		"an empty body":        {DocID: plan.ID, Anchor: store.Anchor{From: 1, To: 1}},
		"a long body":          {DocID: plan.ID, Anchor: store.Anchor{From: 1, To: 1}, Body: strings.Repeat("x", ThreadLimit+1)},
	} {
		if _, err := h.flow.DraftComment(h.ctx, d); err == nil {
			t.Errorf("%s: drafted", name)
		}
	}

	onPic := h.draft(Draft{DocID: pic.ID, Body: "Crop it."})
	if _, err := h.flow.EditDraft(h.ctx, onPic.ID, "Crop it more."); err != nil {
		t.Fatalf("edit: %v", err)
	}
	if got := h.comment(onPic.ID); got.Body != "Crop it more." {
		t.Errorf("edited = %+v", got)
	}
	_, err := h.flow.DraftComment(h.ctx, Draft{ThreadID: onPic.ID, Body: "and more"})
	wantInvalid(t, err, "reply in an open thread that was sent")
	_, err = h.flow.ResolveThread(h.ctx, onPic.ID)
	wantInvalid(t, err, "only an open thread that was sent can be resolved")
	_, err = h.flow.ReplyThread(h.ctx, h.sess.ID, onPic.ID, "ok")
	wantInvalid(t, err, "has not been sent")
	if _, err := h.flow.DeleteDraft(h.ctx, onPic.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}

	sent := h.draft(Draft{DocID: plan.ID, Anchor: store.Anchor{From: 1, To: 2}, Quote: "one\ntwo", Body: "Why?"})
	h.answer(card.ID, 2)
	_, err = h.flow.EditDraft(h.ctx, sent.ID, "x")
	wantInvalid(t, err, "only a draft can be edited")
	_, err = h.flow.DeleteDraft(h.ctx, sent.ID)
	wantInvalid(t, err, "only a draft can be deleted")
	reply := h.draft(Draft{ThreadID: sent.ID, Body: "Also this."})
	if reply.ThreadID != sent.ID || reply.DocID != plan.ID || reply.Root() {
		t.Errorf("Ben's reply = %+v", reply)
	}
}

func TestCommentsOnAReviewAnAgentRaised(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withDocs()
	h.ready(h.sess.ID)
	plan := h.show("plan.md", []byte("one\ntwo\n"))

	other := newHarness(t)
	other.withDocs()
	other.ready(other.sess.ID)
	theirs := other.show("theirs.md", []byte("x\n"))
	if _, err := h.flow.Review(h.ctx, h.sess.ID, request.Review{Summary: "s", Items: []request.Item{{Kind: request.ItemDoc, DocID: theirs.ID}}}); err == nil {
		t.Error("a review listed a doc another task showed")
	}

	req, err := h.flow.Review(h.ctx, h.sess.ID, request.Review{Summary: "Plan ready.", Items: []request.Item{{Kind: request.ItemDoc, DocID: plan.ID}}})
	if err != nil {
		t.Fatalf("review: %v", err)
	}
	if r := payloadOf[request.Review](t, *req); r.Items[0].Title != "plan.md" {
		t.Errorf("item = %+v, want the doc's title", r.Items[0])
	}
	c := h.draft(Draft{DocID: plan.ID, Anchor: store.Anchor{From: 2, To: 2}, Quote: "two", Body: "Drop this."})
	var editErr error
	var during store.CommentState
	var heldDuring string
	h.duringSend = func() {
		_, editErr = h.flow.EditDraft(h.ctx, c.ID, "Keep this.")
		during = h.comment(c.ID).State
		heldDuring = h.beforeTurnEnd()
	}
	answered, err := h.flow.SendComments(h.ctx, h.task.ID)
	h.duringSend = nil
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	wantInvalid(t, editErr, "only a draft can be edited")
	if during != store.CommentSending || strings.Contains(heldDuring, c.ID) {
		t.Errorf("while pasting: comment %s, turn end %q; want sending, and the turn that raised the review not held for it", during, heldDuring)
	}
	if answered.ID != req.ID || answered.State != store.RequestAnswered {
		t.Errorf("answered = %+v", answered)
	}
	if len(h.sent) != 1 || !strings.Contains(h.sent[0], "Ben commented on your review "+req.ID) || !strings.Contains(h.sent[0], "Drop this.") {
		t.Errorf("sent = %q", h.sent)
	}
	if got := h.comment(c.ID); got.State != store.CommentSent || got.Body != "Drop this." {
		t.Errorf("comment = %+v, want sent as delivered", got)
	}

	h.startTurn(h.sess.ID)
	h.setBrief(briefFields("Dropped it."))
	h.reply(c.ID, "Dropped.")
	if got := h.comment(c.ID); got.State != store.CommentAnswered {
		t.Errorf("comment = %+v, want answered", got)
	}

	again, err := h.flow.Review(h.ctx, h.sess.ID, request.Review{Summary: "Plan v2.", Items: []request.Item{{Kind: request.ItemDoc, DocID: plan.ID}}})
	if err != nil {
		t.Fatalf("review: %v", err)
	}
	lost := h.draft(Draft{DocID: plan.ID, Anchor: store.Anchor{From: 1, To: 1}, Quote: "one", Body: "And this."})
	h.sendErr = errors.New("session gone")
	if _, err := h.flow.SendComments(h.ctx, h.task.ID); err == nil || !strings.Contains(err.Error(), "drafts again") {
		t.Errorf("send to a gone session: %v", err)
	}
	h.sendErr = nil
	if got := h.comment(lost.ID); got.State != store.CommentDraft {
		t.Errorf("undelivered comment = %+v, want a draft again", got)
	}
	if got, _ := h.store.GetRequest(h.ctx, again.ID); got.State != store.RequestOpen {
		t.Errorf("review = %s, want still open", got.State)
	}
}

func TestShowRefusesWhatItCannotShow(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withDocs()
	h.ready(h.sess.ID)
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	_, err := h.flow.Show(h.ctx, h.sess.ID, "plan.md", "")
	wantInvalid(t, err, "not an absolute path")
	_, err = h.flow.Show(h.ctx, h.sess.ID, write("notes.txt", []byte("hi")), "")
	wantInvalid(t, err, "only those can be shown")
	_, err = h.flow.Show(h.ctx, h.sess.ID, write("big.md", bytes.Repeat([]byte("x"), MaxShowBytes+1)), "")
	wantInvalid(t, err, "at most 10 MB")
	_, err = h.flow.Show(h.ctx, h.sess.ID, write("bad.md", []byte{0xff, 0xfe}), "")
	wantInvalid(t, err, "not UTF-8")

	md := write("plan.md", []byte("# Plan\n"))
	for i := range MaxShownDocs {
		if _, err := h.flow.Show(h.ctx, h.sess.ID, md, ""); err != nil {
			t.Fatalf("show %d: %v", i+1, err)
		}
	}
	_, err = h.flow.Show(h.ctx, h.sess.ID, md, "")
	wantInvalid(t, err, "already shows 50 documents")
	entries, err := os.ReadDir(filepath.Join(h.flow.docsDir, h.task.ID))
	if err != nil || len(entries) != MaxShownDocs {
		t.Errorf("docs dir has %d files, %v; the refused one is removed", len(entries), err)
	}
}

func briefFields(status string) brief.Fields {
	return brief.Fields{Goal: "g", Status: status}
}

func TestCommentsADaemonStoppedSendingAreDraftsAgain(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withDocs()
	h.ready(h.sess.ID)
	plan := h.show("plan.md", []byte("one\n"))
	if _, err := h.flow.Review(h.ctx, h.sess.ID, request.Review{Summary: "Plan.", Items: []request.Item{{Kind: request.ItemDoc, DocID: plan.ID}}}); err != nil {
		t.Fatalf("review: %v", err)
	}
	c := h.draft(Draft{DocID: plan.ID, Anchor: store.Anchor{From: 1, To: 1}, Quote: "one", Body: "Say more."})
	err := h.store.InTx(h.ctx, func(tx store.Tx) error {
		return moveComments(h.ctx, tx, []string{c.ID}, store.CommentDraft, store.CommentSending, 0)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.flow.RecoverComments(h.ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if got := h.comment(c.ID); got.State != store.CommentDraft {
		t.Fatalf("comment = %+v, want a draft again", got)
	}
	if _, err := h.flow.SendComments(h.ctx, h.task.ID); err != nil {
		t.Fatalf("send again: %v", err)
	}
	if got := h.comment(c.ID); got.State != store.CommentSent {
		t.Errorf("comment = %+v, want sent", got)
	}
}
