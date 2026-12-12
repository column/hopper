package workflow

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

const tenLines = "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n"

// approvedEdit has main carry ten lines in f.txt, the worktree change line
// from to to as well as adding feature.txt, and Ben approve it to land. The
// coder commits it, as the land skill's first step does.
func (h *harness) approvedEdit(o *gitorigin.Origin, from, to string) {
	h.t.Helper()
	o.Commit("main", "ten lines", map[string]string{"f.txt": tenLines})
	o.Git(o.Clone, "pull", "--quiet", "--ff-only")
	h.write(o, "f.txt", strings.Replace(tenLines, from, to, 1))
	h.toLanding()
	o.Git(o.Clone, "add", "--all")
	o.Git(o.Clone, "commit", "--quiet", "-m", "ENG-1: t")
}

func (h *harness) write(o *gitorigin.Origin, name, body string) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(o.Clone, name), []byte(body), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

// rebase rebases the worktree onto origin's main, resolving a conflict in
// f.txt as resolved.
func (h *harness) rebase(o *gitorigin.Origin, resolved string) {
	h.t.Helper()
	o.Git(o.Clone, "fetch", "--quiet", "origin")
	if resolved == "" {
		o.Git(o.Clone, "rebase", "--quiet", "origin/main")
		return
	}
	cmd := []string{"-c", "core.editor=true", "rebase", "origin/main"}
	if out, err := runGit(o.Clone, cmd...); err == nil {
		h.t.Fatalf("the rebase did not conflict: %s", out)
	}
	h.write(o, "f.txt", resolved)
	o.Git(o.Clone, "add", "f.txt")
	o.Git(o.Clone, "-c", "core.editor=true", "rebase", "--continue")
}

// landHead pushes the worktree's HEAD to origin's main, as the land command
// does, and returns it.
func (h *harness) landHead(o *gitorigin.Origin) string {
	h.t.Helper()
	o.Git(o.Clone, "push", "--quiet", "origin", "HEAD:main")
	return o.Head(o.Clone, "HEAD")
}

func (h *harness) landCheck() *LandCheck {
	h.t.Helper()
	check, err := h.flow.LandCheck(h.ctx, h.sess.ID)
	if err != nil {
		h.t.Fatalf("land check: %v", err)
	}
	return check
}

func (h *harness) approvalPatch() string {
	h.t.Helper()
	t, err := h.store.GetTask(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	return t.ApprovalPatch
}

func TestARebaseThatKeepsTheWorkLandsWithoutANewReview(t *testing.T) {
	t.Parallel()
	for name, mainChange := range map[string]map[string]string{
		"elsewhere":         {"other.txt": "o\n"},
		"beside the change": {"f.txt": strings.Replace(tenLines, "7\n", "seven\n", 1)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			o := h.landsOnMain(landsAndDeploys)
			h.approvedEdit(o, "5\n", "five\n")
			approved := h.approvalPatch()
			o.Commit("main", "meanwhile", mainChange)
			h.rebase(o, "")

			check := h.landCheck()
			if !check.Approved || check.Message != landApproved {
				t.Fatalf("check = %+v, want approved", check)
			}
			if stage := h.stage(); stage != store.StageLanding {
				t.Errorf("stage = %s, want landing", stage)
			}
			if pending := h.pending(store.SessionRoleReview); len(pending) != 0 {
				t.Errorf("reviewer pending = %+v, want no rebase review", pending)
			}
			if moved := h.approvalPatch() != approved; moved != (name == "beside the change") {
				t.Errorf("approval moved = %v; want it moved to the rebased patch only when the context changed", moved)
			}
			if landed, err := h.flow.Landed(h.ctx, h.sess.ID, h.landHead(o)); err != nil || landed.Stage != store.StageLanded {
				t.Fatalf("landed = %+v, %v", landed, err)
			}
		})
	}
}

func TestARebaseThatChangesTheWorkGoesToTheReviewerBeforeItLands(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsAndDeploys)
	h.approvedEdit(o, "9\n", "nine\n")
	o.Commit("main", "ENG-2: conflicting", map[string]string{"f.txt": strings.Replace(tenLines, "9\n", "NINE\n", 1)})
	h.rebase(o, strings.Replace(tenLines, "9\n", "nine and NINE\n", 1))
	landMsgs := len(h.pending(store.SessionRoleMain))

	check := h.landCheck()
	if check.Approved || !strings.Contains(check.Message, "sent what changed to the reviewer agent") ||
		!strings.Contains(check.Message, "Do not run the land command or deploy") {
		t.Fatalf("check = %+v, want refused and sent to the reviewer", check)
	}
	if stage := h.stage(); stage != store.StageReview {
		t.Errorf("stage = %s, want review", stage)
	}
	pending := h.pending(store.SessionRoleReview)
	if len(pending) != 1 || pending[0].Kind != MessageRebaseReview {
		t.Fatalf("reviewer pending = %+v, want the rebase review", pending)
	}
	body := pending[0].Body
	for _, want := range []string{"Use the `review` skill for Linear issue ENG-1 (t).", "This is a rebase review",
		"git range-diff --creation-factor=100", "nine and NINE"} {
		if !strings.Contains(body, want) {
			t.Errorf("rebase review does not say %q:\n%s", want, body)
		}
	}
	if _, err := h.flow.LandCheck(h.ctx, h.sess.ID); err == nil {
		t.Error("a second check while the reviewer has it passed")
	}

	rev := h.newSession(store.SessionRoleReview)
	if _, err := h.flow.Approve(h.ctx, rev.ID, "The conflict keeps both lines."); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v, want no card for Ben", open)
	}
	if stage := h.stage(); stage != store.StageLanding {
		t.Errorf("stage = %s, want landing", stage)
	}
	msgs := h.pending(store.SessionRoleMain)
	if len(msgs) != landMsgs+1 || msgs[len(msgs)-1].Kind != MessageLand ||
		!strings.Contains(msgs[len(msgs)-1].Body, "The reviewer agent approved the rebased change: The conflict keeps both lines.") {
		t.Fatalf("coder pending = %+v, want the land message again", msgs)
	}
	if check := h.landCheck(); !check.Approved {
		t.Fatalf("check after approval = %+v", check)
	}
	if landed, err := h.flow.Landed(h.ctx, h.sess.ID, h.landHead(o)); err != nil || landed.Stage != store.StageLanded {
		t.Fatalf("landed = %+v, %v", landed, err)
	}
}

// Even with before_pr off, a rebase that changed the work is not approved
// without anyone looking at it.
func TestAChangedRebaseWithTheAgentReviewOffGoesToBen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsAndDeploys)
	h.approvedEdit(o, "9\n", "nine\n")
	h.set(task.SettingAgentReview, false)
	h.set(task.SettingBeforePR, false)
	o.Commit("main", "ENG-2: conflicting", map[string]string{"f.txt": strings.Replace(tenLines, "9\n", "NINE\n", 1)})
	h.rebase(o, strings.Replace(tenLines, "9\n", "nine and NINE\n", 1))

	if check := h.landCheck(); check.Approved || !strings.Contains(check.Message, "sent what changed to Ben") {
		t.Fatalf("check = %+v, want it sent to Ben", check)
	}
	if open := h.open(); len(open) != 0 {
		t.Fatalf("open = %+v while the coder's land messages wait; want Ben's card held", open)
	}
	h.coderTurn()
	open := h.open()
	if len(open) != 1 || open[0].Type != store.RequestReview {
		t.Fatalf("open = %+v, want Ben's review card", open)
	}
	r := payloadOf[request.Review](t, open[0])
	if r.Summary != rebaseSummary() || r.Patch == "" || r.Patch == h.approvalPatch() {
		t.Errorf("card = %+v, want the rebased diff", r)
	}
}

func TestALandOfAChangedRebaseGoesToTheReviewerBeforeTheDeploy(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsAndDeploys)
	h.approvedEdit(o, "9\n", "nine\n")
	o.Commit("main", "ENG-2: conflicting", map[string]string{"f.txt": strings.Replace(tenLines, "9\n", "NINE\n", 1)})
	h.rebase(o, strings.Replace(tenLines, "9\n", "nine and NINE\n", 1))
	sha := h.landHead(o)

	_, err := h.flow.Landed(h.ctx, h.sess.ID, sha)
	wantInvalid(t, err, "do not deploy it")
	_, err = h.flow.Deployed(h.ctx, h.sess.ID)
	wantInvalid(t, err, "run hopper landed first")
	if stage := h.stage(); stage != store.StageReview {
		t.Errorf("stage = %s, want review", stage)
	}
	pending := h.pending(store.SessionRoleReview)
	if len(pending) != 1 || !strings.Contains(pending[0].Body, "landed it on main as "+sha) {
		t.Fatalf("reviewer pending = %+v, want the rebase review of the landed commit", pending)
	}

	rev := h.newSession(store.SessionRoleReview)
	if _, err := h.flow.Approve(h.ctx, rev.ID, "Fine."); err != nil {
		t.Fatalf("approve: %v", err)
	}
	msgs := h.pending(store.SessionRoleMain)
	if last := msgs[len(msgs)-1]; last.Kind != MessageLand || !strings.Contains(last.Body, "run `hopper landed "+sha+"`, then deploy") {
		t.Fatalf("coder's last message = %+v, want it told to record the landed commit", last)
	}
	landed, err := h.flow.Landed(h.ctx, h.sess.ID, sha)
	if err != nil || landed.Stage != store.StageLanded || landed.LandedSHA != sha {
		t.Fatalf("landed = %+v, %v", landed, err)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v, want no card for Ben", open)
	}
}

// inRebaseReview has the coder's conflicting rebase refused by land check.
func (h *harness) inRebaseReview(o *gitorigin.Origin) {
	h.t.Helper()
	h.approvedEdit(o, "9\n", "nine\n")
	o.Commit("main", "ENG-2: conflicting", map[string]string{"f.txt": strings.Replace(tenLines, "9\n", "NINE\n", 1)})
	h.rebase(o, strings.Replace(tenLines, "9\n", "nine and NINE\n", 1))
	if check := h.landCheck(); check.Approved {
		h.t.Fatalf("check = %+v, want refused", check)
	}
}

func (h *harness) headPatch(o *gitorigin.Origin) string {
	h.t.Helper()
	c, err := git.HeadChange(h.ctx, o.Clone)
	if err != nil {
		h.t.Fatal(err)
	}
	patch, err := c.PatchID(h.ctx, o.Clone)
	if err != nil {
		h.t.Fatal(err)
	}
	return patch
}

// A verdict on a rebase review is of the change the round sent: when the
// worktree changed meanwhile, the reviewer is told to look again first, and
// the verdict that follows is of the change as it is then.
func TestARebaseVerdictWaitsForALookAtAChangeThatMoved(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsAndDeploys)
	h.inRebaseReview(o)
	h.write(o, "extra.txt", "not reviewed\n")

	rev := h.newSession(store.SessionRoleReview)
	_, err := h.flow.Approve(h.ctx, rev.ID, "Fine.")
	wantInvalid(t, err, "is not the one this round sent you")
	if stage := h.stage(); stage != store.StageReview {
		t.Fatalf("stage = %s, want review still", stage)
	}
	now, err := git.PatchID(h.ctx, o.Clone)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.Approve(h.ctx, rev.ID, "Fine, extra.txt too."); err != nil {
		t.Fatalf("approve after looking again: %v", err)
	}
	if got := h.approvalPatch(); got != now {
		t.Fatalf("approval = %s, want the change as it was looked at, %s", got, now)
	}
	o.Git(o.Clone, "add", "--all")
	o.Git(o.Clone, "commit", "--quiet", "-m", "extra")
	if check := h.landCheck(); !check.Approved {
		t.Fatalf("check = %+v, want the reviewed change approved", check)
	}
}

// With a rebase review open, every way the work reaches Ben raises his card,
// even with before_pr off: here the agent review is turned off mid-round.
func TestARebaseReviewHandedToBenAlwaysRaisesHisCard(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsAndDeploys)
	h.inRebaseReview(o)
	h.set(task.SettingBeforePR, false)
	h.set(task.SettingAgentReview, false)
	h.coderTurn()
	open := h.open()
	if len(open) != 1 || open[0].Type != store.RequestReview {
		t.Fatalf("open = %+v, want Ben's card", open)
	}
	if stage := h.stage(); stage != store.StageReview {
		t.Errorf("stage = %s, want review", stage)
	}
}

// A coder that answers the reviewer's feedback has its answer recorded as
// the next round's candidate, and the approval is of that.
func TestARebaseReviewAfterFeedbackApprovesTheAnswer(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsAndDeploys)
	h.inRebaseReview(o)
	rev := h.newSession(store.SessionRoleReview)
	h.feedback(rev, "Keep only NINE.")
	h.write(o, "f.txt", strings.Replace(tenLines, "9\n", "NINE\n", 1))
	if _, err := h.flow.Ready(h.ctx, h.sess.ID, "Kept NINE."); err != nil {
		t.Fatalf("ready: %v", err)
	}
	answer, err := git.PatchID(h.ctx, o.Clone)
	if err != nil {
		t.Fatal(err)
	}
	// The land message from before the rebase review is still queued, so the
	// coder takes it and the feedback in turn.
	for range 3 {
		if h.loop().WaitingOn == store.WaitingOnReviewer {
			break
		}
		h.coderTurn()
	}
	if _, err := h.flow.Approve(h.ctx, rev.ID, "Fine now."); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if got := h.approvalPatch(); got != answer {
		t.Errorf("approval = %s, want the answer's %s", got, answer)
	}
}

// A coder that lands after land check refused it, while the reviewer has
// the rebase, is told not to deploy, and the round's approval records it.
func TestALandDuringARebaseReviewIsRecordedOnceApproved(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsAndDeploys)
	h.inRebaseReview(o)
	sha := h.landHead(o)
	_, err := h.flow.Landed(h.ctx, h.sess.ID, sha)
	wantInvalid(t, err, "do not deploy it")

	rev := h.newSession(store.SessionRoleReview)
	if _, err := h.flow.Approve(h.ctx, rev.ID, "Fine."); err != nil {
		t.Fatalf("approve: %v", err)
	}
	msgs := h.pending(store.SessionRoleMain)
	if last := msgs[len(msgs)-1]; !strings.Contains(last.Body, "run `hopper landed "+sha+"`, then deploy") {
		t.Fatalf("coder's last message = %q, want it told to record %s", last.Body, sha)
	}
	if landed, err := h.flow.Landed(h.ctx, h.sess.ID, sha); err != nil || landed.Stage != store.StageLanded {
		t.Fatalf("landed = %+v, %v", landed, err)
	}
}

// Ben's own before_pr setting on the task asks him about the rebased diff
// too; the config's default does not.
func TestARebaseApprovalAsksBenWhenTheTaskSaysTo(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsAndDeploys)
	h.inRebaseReview(o)
	reviewed := h.headPatch(o)
	h.set(task.SettingBeforePR, true)
	rev := h.newSession(store.SessionRoleReview)
	if _, err := h.flow.Approve(h.ctx, rev.ID, "Fine."); err != nil {
		t.Fatalf("approve: %v", err)
	}
	h.coderTurn()
	open := h.open()
	if len(open) != 1 || open[0].Type != store.RequestReview {
		t.Fatalf("open = %+v, want Ben's card", open)
	}
	if r := payloadOf[request.Review](t, open[0]); r.Patch != reviewed || r.Summary != "Fine." {
		t.Errorf("card = %+v, want the reviewed revision", r)
	}
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}
