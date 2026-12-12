package workflow

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// landsOnMain makes the harness's task a ticket in repo hopper, set by repo
// (YAML flow mapping fields after the path), in a worktree with a change.
func (h *harness) landsOnMain(repo string) *gitorigin.Origin {
	h.t.Helper()
	h.withDocs()
	o := h.inWorktree()
	h.change(o)
	cfg, err := config.Parse([]byte(fmt.Sprintf("worktrees_dir: %s\nrepos:\n  hopper: {path: %s, github: column/hopper%s}\n",
		h.t.TempDir(), o.Clone, repo)))
	if err != nil {
		h.t.Fatalf("parse config: %v", err)
	}
	h.flow.cfg = cfg
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.Repo = "hopper"
		t.Ticket = "ENG-1"
		return nil
	}); err != nil {
		h.t.Fatalf("set repo: %v", err)
	}
	return o
}

const (
	landsAndDeploys = `, land: main, land_command: 'WAIT=1 make land TITLE="{title}"', deploy_command: make deploy-local`
	landsOnly       = `, land: main, land_command: make land`
)

// toLanding has Ben approve the task's work.
func (h *harness) toLanding() {
	h.t.Helper()
	card, _ := h.toBensCard()
	r := payloadOf[request.Review](h.t, card)
	lands := h.stageAfterApproval() == store.StageLanding
	if r.Lands != lands {
		h.t.Errorf("Ben's card lands = %v, want it set only for a repo that lands on main", r.Lands)
	}
	approve := request.Option{Label: "Approve → open PR", Action: request.DoPR}
	if lands {
		approve = request.Option{Label: "Approve → land on main", Action: request.DoLand}
	}
	want := []request.Option{approve, {Label: "Send comments", Action: request.DoComments}}
	if r.Stage != request.StageBen || !slices.Equal(r.Options, want) {
		h.t.Errorf("Ben's card is stage %q with options %+v, want ben with %+v", r.Stage, r.Options, want)
	}
	h.answer(card.ID, 1)
}

func (h *harness) stageAfterApproval() store.Stage {
	h.t.Helper()
	task, err := h.store.GetTask(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	if _, ok := h.flow.landRepo(*task); ok {
		return store.StageLanding
	}
	return store.StagePR
}

func TestBenApprovesALandOnMainRepoAndTheCoderLands(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landsOnMain(landsAndDeploys)
	h.toLanding()

	if got := h.stage(); got != store.StageLanding {
		t.Errorf("stage = %s, want landing", got)
	}
	pending := h.pending(store.SessionRoleMain)
	if len(pending) != 1 || pending[0].Kind != MessageLand {
		t.Fatalf("pending = %+v, want the land message and no pr one", pending)
	}
	body := pending[0].Body
	for _, want := range []string{"Use the `land` skill for Linear issue ENG-1 (t). Follow that skill exactly.", "Land command: `WAIT=1 make land TITLE=\"ENG-1: t\"`", "Deploy command: `make deploy-local`"} {
		if !strings.Contains(body, want) {
			t.Errorf("land message does not say %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "`pr` skill") {
		t.Errorf("land message sends the coder to the pr skill:\n%s", body)
	}

	h.coderTurn()
	if open := h.open(); len(open) != 0 {
		t.Errorf("open after the land turn = %+v; an idle coder in stage landing raises nothing", open)
	}
}

func TestAPRRepoStillOpensThePR(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landsOnMain("")
	h.toLanding()

	if got := h.stage(); got != store.StagePR {
		t.Errorf("stage = %s, want pr", got)
	}
	if pending := h.pending(store.SessionRoleMain); len(pending) != 1 || pending[0].Kind != MessageOpenPR {
		t.Errorf("pending = %+v, want the pr message", pending)
	}
	_, err := h.flow.Landed(h.ctx, h.sess.ID, "abc1234")
	wantInvalid(t, err, "has no land_command; it lands through a PR")
}

func TestLandedThenDeployedRaisesTheCloseCard(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsAndDeploys)

	early := o.Commit("main", "ENG-1: early", map[string]string{"early.txt": "e\n"})
	_, err := h.flow.Landed(h.ctx, h.sess.ID, early)
	wantInvalid(t, err, "Ben has not approved land")
	_, err = h.flow.Deployed(h.ctx, h.sess.ID)
	wantInvalid(t, err, "run hopper landed first")

	h.toLanding()
	h.setBrief(brief.Fields{Goal: "g", Status: "Landed it", Done: []string{"Renamed x"}})
	aside := o.Commit("aside", "not on main", map[string]string{"b.txt": "b\n"})
	_, err = h.flow.Landed(h.ctx, h.sess.ID, aside[:9])
	wantInvalid(t, err, "is not on origin's default branch")
	_, err = h.flow.Landed(h.ctx, h.sess.ID, "HEAD")
	wantInvalid(t, err, "is not a commit ID")

	sha := o.Commit("main", "ENG-1: t", map[string]string{"feature.txt": "x\n"})
	landed, err := h.flow.Landed(h.ctx, h.sess.ID, sha[:7])
	if err != nil {
		t.Fatalf("landed: %v", err)
	}
	if landed.Stage != store.StageLanded || landed.LandedSHA != sha {
		t.Errorf("task = %s %q, want landed as %s", landed.Stage, landed.LandedSHA, sha)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open after landing a repo that deploys = %+v, want none until it is deployed", open)
	}
	wantDeploys(t, h.store, h.task.ID)
	if again, err := h.flow.Landed(h.ctx, h.sess.ID, sha); err != nil || again.LandedSHA != sha {
		t.Errorf("landed again = %v, %v; want the same task", again, err)
	}
	fix := o.Commit("main", "ENG-1: fix the deploy", map[string]string{"feature.txt": "y\n"})
	_, err = h.flow.Landed(h.ctx, h.sess.ID, fix)
	wantInvalid(t, err, "a fix forward is a new change to approve")

	deployed, err := h.flow.Deployed(h.ctx, h.sess.ID)
	if err != nil {
		t.Fatalf("deployed: %v", err)
	}
	if deployed.Stage != store.StageLanded {
		t.Errorf("task = %s, want landed", deployed.Stage)
	}
	wantDeploys(t, h.store, h.task.ID, store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployDeploy, SHA: sha,
		Ref: "https://github.com/column/hopper/commit/" + sha})
	takeRetro(t, h.store, h.flow, h.task.ID, nil)
	open := h.open()
	if len(open) != 1 || open[0].Type != store.RequestClose {
		t.Fatalf("open = %+v, want the close card", open)
	}
	c := payloadOf[request.Close](t, open[0])
	url := "https://github.com/column/hopper/commit/" + sha
	if c.Landed == nil || *c.Landed != (request.Landed{SHA: sha, URL: url, Deployed: true}) || c.PR != (request.PR{}) {
		t.Errorf("card = %+v %+v, want the landed commit, deployed", c, c.Landed)
	}
	if c.Ticket != "ENG-1" || c.CloseState != "Validation" || !strings.HasPrefix(c.Comment, "Landed on main in "+url+". Deployed.\n\nLanded it") {
		t.Errorf("card = %+v", c)
	}
	if got := c.Title(); got != "Close ENG-1: landed "+sha[:7]+" on main and deployed" {
		t.Errorf("title = %q", got)
	}
	if _, err := h.flow.Deployed(h.ctx, h.sess.ID); err != nil || len(h.open()) != 1 {
		t.Errorf("deployed again: %v, %d open; want no second card", err, len(h.open()))
	}
	later := o.Commit("main", "ENG-1: after the deploy", nil)
	_, err = h.flow.Landed(h.ctx, h.sess.ID, later)
	wantInvalid(t, err, "a fix forward is a new change to approve")
}

func TestLandedWithoutADeployCommandRaisesTheCloseCard(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsOnly)
	h.toLanding()
	if body := h.pending(store.SessionRoleMain)[0].Body; !strings.Contains(body, "Land command: `make land`") ||
		!strings.Contains(body, "No deploy command.") {
		t.Errorf("land message:\n%s", body)
	}

	sha := o.Commit("main", "ENG-1: t", map[string]string{"feature.txt": "x\n"})
	if _, err := h.flow.Landed(h.ctx, h.sess.ID, sha); err != nil {
		t.Fatalf("landed: %v", err)
	}
	wantDeploys(t, h.store, h.task.ID, store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployLand, SHA: sha,
		Ref: "https://github.com/column/hopper/commit/" + sha})
	takeRetro(t, h.store, h.flow, h.task.ID, nil)
	open := h.open()
	if len(open) != 1 || open[0].Type != store.RequestClose {
		t.Fatalf("open = %+v, want the close card", open)
	}
	if c := payloadOf[request.Close](t, open[0]); c.Landed == nil || c.Landed.Deployed || c.Landed.SHA != sha {
		t.Errorf("card landed = %+v, want %s, not deployed", c.Landed, sha)
	}
	_, err := h.flow.Deployed(h.ctx, h.sess.ID)
	wantInvalid(t, err, "has no deploy command")
	fix := o.Commit("main", "ENG-1: fix", nil)
	_, err = h.flow.Landed(h.ctx, h.sess.ID, fix)
	wantInvalid(t, err, "a fix forward is a new change to approve")
	if stage := h.stage(); stage != store.StageLanded {
		t.Errorf("stage = %s, want landed", stage)
	}
}

func TestOnlyTheCoderLands(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsOnly)
	rev := h.newSession(store.SessionRoleReview)
	sha := o.Commit("main", "ENG-1: t", nil)
	_, err := h.flow.Landed(h.ctx, rev.ID, sha)
	wantInvalid(t, err, "only the coder runs hopper landed")
}

// approveDiff records Ben's answer on the task's current diff, as answering his
// card does.
func (h *harness) approveDiff(action request.OptionAction) {
	h.t.Helper()
	task, err := h.store.GetTask(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	patch, err := git.PatchID(h.ctx, task.Worktree)
	if err != nil || patch == "" {
		h.t.Fatalf("patch ID = %q, %v", patch, err)
	}
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.ApprovalAction, t.ApprovalPatch = string(action), patch
		return nil
	}); err != nil {
		h.t.Fatal(err)
	}
}

func TestBensWordsLetTheCoderOfAPRRepoLandTheDiffHeSaw(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(", land_command: make land")

	h.approveDiff(request.DoPR)
	other := o.Commit("main", "ENG-1: something else", map[string]string{"other.txt": "o\n"})
	_, err := h.flow.Landed(h.ctx, h.sess.ID, other)
	wantInvalid(t, err, "Ben has not approved land")

	h.approveDiff(request.DoAny)
	_, err = h.flow.Landed(h.ctx, h.sess.ID, other)
	wantInvalid(t, err, "is not the change Ben approved")
	if got := h.stage(); got != store.StageCoding {
		t.Errorf("stage after a refused land = %s, want coding", got)
	}

	sha := o.Commit("main", "ENG-1: t", map[string]string{"feature.txt": "x\n"})
	landed, err := h.flow.Landed(h.ctx, h.sess.ID, sha)
	if err != nil {
		t.Fatalf("landed the diff Ben saw: %v", err)
	}
	if landed.Stage != store.StageLanded || landed.LandedSHA != sha {
		t.Errorf("task = %s %q, want landed as %s", landed.Stage, landed.LandedSHA, sha)
	}
	takeRetro(t, h.store, h.flow, h.task.ID, nil)
	if open := h.open(); len(open) != 1 || open[0].Type != store.RequestClose {
		t.Errorf("open = %+v, want the close card", open)
	}
}

func TestALandApprovalLapsesWhenTheDiffChanges(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsOnly)
	h.approveDiff(request.DoLand)
	sha := o.Commit("main", "ENG-1: t", map[string]string{"feature.txt": "x\nand more\n"})
	_, err := h.flow.Landed(h.ctx, h.sess.ID, sha)
	wantInvalid(t, err, "hopper ready ben")
}

// A land: main task whose coder answers Ben's comments with before_pr off
// lands, as approving his card would, rather than being sent to open a PR.
func TestALandOnMainTaskAnsweringBensCommentsWithBeforePROffLands(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landsOnMain(landsOnly)
	card, _ := h.toBensCard()
	r := payloadOf[request.Review](t, card)
	c := h.draft(Draft{DocID: r.Items[0].DocID, Anchor: store.Anchor{File: "feature.txt", Side: "new", From: 1, To: 1}, Quote: "x", Body: "Why x?"})
	h.answer(card.ID, 2)
	h.set(task.SettingBeforePR, false)
	if err := h.deliver(); err != nil {
		t.Fatal(err)
	}
	h.startTurn(h.sess.ID)
	h.setBrief(briefFields("Answered Ben."))
	h.reply(c.ID, "x is the flag.")
	if block := h.beforeTurnEnd(); block != "" {
		t.Fatalf("block = %q", block)
	}
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if got := h.stage(); got != store.StageLanding {
		t.Errorf("stage = %s, want landing", got)
	}
	if pending := h.pending(store.SessionRoleMain); len(pending) != 1 || pending[0].Kind != MessageLand {
		t.Errorf("pending = %+v, want the land message", pending)
	}
}
