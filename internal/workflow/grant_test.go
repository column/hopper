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
)

func (h *harness) grantOf() (request.OptionAction, string) {
	h.t.Helper()
	tk, err := h.store.GetTask(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	return request.OptionAction(tk.GrantAction), tk.GrantPatch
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

func (h *harness) checkGrant(want request.OptionAction, landed string) error {
	h.t.Helper()
	tk, err := h.store.GetTask(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.flow.checkGrant(h.ctx, *tk, want, landed)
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

	if action, patch := h.grantOf(); action != request.DoLand || patch != h.patchNow() {
		t.Errorf("grant = %s %q, want land on %q", action, patch, h.patchNow())
	}
	pending := h.pending(store.SessionRoleMain)
	if len(pending) != 1 || pending[0].Kind != MessageLand ||
		!strings.HasPrefix(pending[0].Body, "Land ENG-1: t on main") ||
		!strings.HasSuffix(pending[0].Body, "\n\nBen chose \"Approve → land on main\" (land) on your ben card.") {
		t.Fatalf("pending = %+v, want the land message, then Ben's choice", pending)
	}
	if err := h.checkGrant(request.DoLand, ""); err != nil {
		t.Errorf("check the land grant: %v", err)
	}
	wantInvalid(t, h.checkGrant(request.DoPR, ""), "Ben has not approved pr")

	sha := o.Commit("main", "ENG-1: t", map[string]string{"feature.txt": "x\n"})
	o.Git(o.Clone, "fetch", "--quiet")
	if err := h.checkGrant(request.DoLand, sha); err != nil {
		t.Errorf("check the grant against the landed commit: %v", err)
	}
	other := o.Commit("main", "ENG-1: more", map[string]string{"feature.txt": "y\n"})
	o.Git(o.Clone, "fetch", "--quiet")
	wantInvalid(t, h.checkGrant(request.DoLand, other), "the diff changed since Ben approved it; re-raise with `hopper ready ben`")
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

	if action, patch := h.grantOf(); action != request.DoLand || patch != seen {
		t.Errorf("grant = %s %q, want land on the diff Ben saw, %q", action, patch, seen)
	}
	wantInvalid(t, h.checkGrant(request.DoLand, ""), "the diff changed since Ben approved it")
	if err := os.Remove(filepath.Join(o.Clone, "late.txt")); err != nil {
		t.Fatal(err)
	}
	if err := h.checkGrant(request.DoLand, ""); err != nil {
		t.Errorf("the diff is back to the one Ben saw: %v", err)
	}
}

func TestBensWordsGrantAnyStepAndGoBackToTheCoder(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landsOnMain(landsOnly)
	card, _ := h.toBensCard()
	if _, _, err := h.flow.Answer(h.ctx, card.ID, request.Answer{Text: "push to main"}); err != nil {
		t.Fatal(err)
	}

	if action, patch := h.grantOf(); action != request.DoAny || patch != h.patchNow() {
		t.Errorf("grant = %s %q, want any on %q", action, patch, h.patchNow())
	}
	if got := h.stage(); got != store.StageCoding {
		t.Errorf("stage = %s, want coding", got)
	}
	pending := h.pending(store.SessionRoleMain)
	if len(pending) != 1 || pending[0].Kind != MessageBenRedirect || pending[0].Body != benRedirect("push to main") {
		t.Fatalf("pending = %+v, want his words", pending)
	}
	for _, step := range []request.OptionAction{request.DoLand, request.DoPR} {
		if err := h.checkGrant(step, ""); err != nil {
			t.Errorf("words grant %s: %v", step, err)
		}
	}
}

func TestAnOptionOfTheAgentsGoesBackAsBensChoice(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landsOnMain(landsOnly)
	card, _ := h.toBensCard()
	rv := payloadOf[request.Review](t, card)
	rv.Options = []request.Option{{Label: "Split it in two", Action: "split"}, {Label: "Send comments", Action: request.DoComments}}
	h.setPayload(card.ID, rv)
	h.answer(card.ID, 1)

	if action, _ := h.grantOf(); action != "" {
		t.Errorf("grant = %s, want none", action)
	}
	if got := h.stage(); got != store.StageCoding {
		t.Errorf("stage = %s, want coding", got)
	}
	pending := h.pending(store.SessionRoleMain)
	if len(pending) != 1 || pending[0].Kind != MessageBenChose || pending[0].Body != `Ben chose "Split it in two" (split) on your ben card.` {
		t.Fatalf("pending = %+v, want Ben's choice", pending)
	}
	wantInvalid(t, h.checkGrant(request.DoLand, ""), "Ben has not approved land")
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
	if action, patch := h.grantOf(); action != request.DoLand || patch != h.patchNow() {
		t.Errorf("grant = %s %q, want land on %q", action, patch, h.patchNow())
	}
	if pending := h.pending(store.SessionRoleMain); len(pending) != 1 || !strings.HasPrefix(pending[0].Body, "Land ENG-1: t on main") {
		t.Errorf("pending = %+v, want the land message alone", pending)
	}
}

func TestNoGrantNoStep(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landsOnMain(landsOnly)
	wantInvalid(t, h.checkGrant(request.DoLand, ""), "Ben has not approved land")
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
