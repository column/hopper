package workflow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

func (h *harness) approvalOf() (request.OptionAction, string) {
	h.t.Helper()
	tk, err := h.store.GetTask(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	return request.OptionAction(tk.ApprovalAction), tk.ApprovalPatch
}

func (h *harness) patchNow() string {
	h.t.Helper()
	tk, err := h.store.GetTask(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	p, err := git.PatchID(h.ctx, tk.Worktree)
	if err != nil || p == "" {
		h.t.Fatalf("patch id = %q, %v", p, err)
	}
	return p
}

func (h *harness) checkApproval(want request.OptionAction, landed string) error {
	h.t.Helper()
	tk, err := h.store.GetTask(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.flow.checkApproval(h.ctx, *tk, want, landed)
}

func TestApprovingToLandGrantsTheLandOnTheDiffBenSaw(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsOnly)
	card, _ := h.toBensCard()
	if r := payloadOf[request.Review](t, card); r.Patch != h.patchNow() {
		t.Errorf("card patch = %q, want the diff's %q", r.Patch, h.patchNow())
	}
	h.answer(card.ID, 1)

	if action, patch := h.approvalOf(); action != request.DoLand || patch != h.patchNow() {
		t.Errorf("grant = %s %q, want land on %q", action, patch, h.patchNow())
	}
	pending := h.pending(store.SessionRoleMain)
	if len(pending) != 1 || pending[0].Kind != MessageLand ||
		!strings.HasPrefix(pending[0].Body, "Use the `land` skill for Linear issue ENG-1 (t). Follow that skill exactly.\n\nLand command: ") ||
		!strings.HasSuffix(pending[0].Body, "\n\nBen chose \"Approve → land on main\" (land) on your ben card.") {
		t.Fatalf("pending = %+v, want the land message, then Ben's choice", pending)
	}
	sha := landedAs(o, map[string]string{"feature.txt": "x\n"})
	wantInvalid(t, h.checkApproval(request.DoPR, sha), "Ben has not approved pr")
	if err := h.checkApproval(request.DoLand, sha); err != nil {
		t.Errorf("check the grant against the landed commit: %v", err)
	}
	other := landedAs(o, map[string]string{"feature.txt": "y\n"})
	wantInvalid(t, h.checkApproval(request.DoLand, other), "is not the change Ben approved")
}

func TestAChangeAfterTheCardWasRaisedIsNotGranted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsOnly)
	card, _ := h.toBensCard()
	seen := h.patchNow()
	if err := os.WriteFile(filepath.Join(o.Clone, "late.txt"), []byte("late\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.answer(card.ID, 1)

	if action, patch := h.approvalOf(); action != request.DoLand || patch != seen {
		t.Errorf("grant = %s %q, want land on the diff Ben saw, %q", action, patch, seen)
	}
	wantInvalid(t, h.checkApproval(request.DoLand, landedAs(o, map[string]string{"feature.txt": "x\n", "late.txt": "late\n"})),
		"is not the change Ben approved")
}

func TestBensWordsGrantAnyStepAndGoBackToTheCoder(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsOnly)
	card, _ := h.toBensCard()
	if _, _, err := h.flow.Answer(h.ctx, card.ID, request.Answer{Text: "push to main"}); err != nil {
		t.Fatal(err)
	}

	if action, patch := h.approvalOf(); action != request.DoAny || patch != h.patchNow() {
		t.Errorf("grant = %s %q, want any on %q", action, patch, h.patchNow())
	}
	if got := h.stage(); got != store.StageCoding {
		t.Errorf("stage = %s, want coding", got)
	}
	pending := h.pending(store.SessionRoleMain)
	if len(pending) != 1 || pending[0].Kind != MessageBenRedirect || !strings.HasPrefix(pending[0].Body, "Ben reviewed the diff and sent comments:\n\npush to main") {
		t.Fatalf("pending = %+v, want his words", pending)
	}
	sha := landedAs(o, map[string]string{"feature.txt": "x\n"})
	for _, step := range []request.OptionAction{request.DoLand, request.DoPR} {
		if err := h.checkApproval(step, sha); err != nil {
			t.Errorf("words grant %s: %v", step, err)
		}
	}
}

func TestAnOptionOfTheAgentsGoesBackAsBensChoice(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsOnly)
	card, _ := h.toBensCard()
	rv := payloadOf[request.Review](t, card)
	rv.Options = []request.Option{{Label: "Split it in two", Action: "split"}, {Label: "Send comments", Action: request.DoComments}}
	h.setPayload(card.ID, rv)
	h.answer(card.ID, 1)

	if action, _ := h.approvalOf(); action != "" {
		t.Errorf("grant = %s, want none", action)
	}
	if got := h.stage(); got != store.StageCoding {
		t.Errorf("stage = %s, want coding", got)
	}
	pending := h.pending(store.SessionRoleMain)
	if len(pending) != 1 || pending[0].Kind != MessageBenChose || pending[0].Body != `Ben chose "Split it in two" (split) on your ben card.` {
		t.Fatalf("pending = %+v, want Ben's choice", pending)
	}
	wantInvalid(t, h.checkApproval(request.DoLand, landedAs(o, map[string]string{"feature.txt": "x\n"})), "Ben has not approved land")
}

func TestWithTheCheckpointOffTheRepoStepIsGranted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landsOnMain(landsOnly)
	h.set(task.SettingBeforePR, false)
	rev := h.inAgentReview()
	if _, err := h.flow.Approve(h.ctx, rev.ID, "Looks good."); err != nil {
		t.Fatal(err)
	}

	if got := h.stage(); got != store.StageLanding {
		t.Errorf("stage = %s, want landing", got)
	}
	if auto := autoEvents(t, h.store, h.task.ID); len(auto) != 1 || auto[0].Did != "sent the coder to land the work" {
		t.Errorf("recorded = %+v", auto)
	}
	if action, patch := h.approvalOf(); action != request.DoLand || patch != h.patchNow() {
		t.Errorf("grant = %s %q, want land on %q", action, patch, h.patchNow())
	}
	if pending := h.pending(store.SessionRoleMain); len(pending) != 1 || !strings.HasPrefix(pending[0].Body, "Use the `land` skill for Linear issue ENG-1 (t). Follow that skill exactly.\n\nLand command: ") {
		t.Errorf("pending = %+v, want the land message alone", pending)
	}
}

func TestNoGrantNoStep(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsOnly)
	wantInvalid(t, h.checkApproval(request.DoLand, landedAs(o, map[string]string{"feature.txt": "x\n"})), "Ben has not approved land")
}

// landedAs commits files on origin's main, as a land would, and fetches it
// into the worktree.
func landedAs(o *gitorigin.Origin, files map[string]string) string {
	sha := o.Commit("main", "ENG-1: t", files)
	o.Git(o.Clone, "fetch", "--quiet")
	return sha
}

func (h *harness) setPayload(id string, rv request.Review) {
	h.t.Helper()
	if _, err := h.store.UpdateRequest(h.ctx, id, store.EventRequestUpdated, func(r *store.Request) error {
		var err error
		r.Payload, err = json.Marshal(rv)
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
}
