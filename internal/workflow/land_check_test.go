package workflow

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func TestAPlansTicketsChangedRebaseLandsOnTheReviewersVerdictAlone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		reviewerOff bool
		offBefore   bool
		auto        bool
	}{
		{name: "the reviewer approves"},
		{name: "the reviewer is turned off before a verdict", reviewerOff: true},
		{name: "the reviewer is turned off before a verdict in auto mode", reviewerOff: true, auto: true},
		{name: "the agent review is off before the land check in auto mode", reviewerOff: true, offBefore: true, auto: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			o := h.landsOnMain(landsAndDeploys)
			h.approvedEdit(o, "9\n", "nine\n")
			plan := h.underPlan()
			if tc.auto {
				if _, err := h.flow.SetPlanAuto(h.ctx, plan.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			o.Commit("main", "ENG-2: conflicting", map[string]string{"f.txt": strings.Replace(tenLines, "9\n", "NINE\n", 1)})
			h.rebase(o, strings.Replace(tenLines, "9\n", "nine and NINE\n", 1))
			if tc.offBefore {
				h.set(task.SettingAgentReview, false)
				if check := h.landCheck(); check.Approved || !strings.Contains(check.Message, "sent what changed to Ben") {
					t.Fatalf("check = %+v, want it sent to Ben", check)
				}
			} else if check := h.landCheck(); check.Approved || !strings.Contains(check.Message, "sent what changed to the reviewer agent") {
				t.Fatalf("check = %+v, want it sent to the reviewer agent", check)
			}
			if tc.reviewerOff {
				if !tc.offBefore {
					h.set(task.SettingAgentReview, false)
				}
				h.coderTurn()
				open := h.open()
				if len(open) != 1 || open[0].Type != store.RequestReview {
					t.Fatalf("open = %+v, want Ben's card: nobody gave the rebase a verdict", open)
				}
				h.flow.now = func() time.Time { return time.Now().Add(time.Hour) }
				if err := h.flow.autoAnswer(h.ctx); err != nil {
					t.Fatal(err)
				}
				if got, err := h.store.GetRequest(h.ctx, open[0].ID); err != nil || got.State != store.RequestOpen {
					t.Fatalf("card = %+v (%v); a rebase with no verdict waits for Ben, in auto mode too", got, err)
				}
				return
			}
			rev := h.newSession(store.SessionRoleReview)
			if _, err := h.flow.Approve(h.ctx, rev.ID, "The conflict keeps both lines."); err != nil {
				t.Fatalf("approve: %v", err)
			}
			if open := h.open(); len(open) != 0 {
				t.Fatalf("open = %+v, want no card for a plan's ticket", open)
			}
			if stage := h.stage(); stage != store.StageLanding {
				t.Errorf("stage = %s, want landing", stage)
			}
			auto := autoEvents(t, h.store, h.task.ID)
			if len(auto) == 0 || auto[len(auto)-1].Did != "sent the coder to land the rebased work" {
				t.Fatalf("recorded = %+v; want the rebase's approval by auto", auto)
			}
			card := answeredByAuto(t, h.store, auto[len(auto)-1].RequestID, store.RequestReview, 1)
			if rv := payloadOf[request.Review](t, *card); rv.Summary != "The conflict keeps both lines." || rv.Patch != h.headPatch(o) {
				t.Errorf("card = %+v, want the reviewer's verdict on the rebased diff", rv)
			}
		})
	}
}

// underPlan puts the task under an open plan, not in auto mode, as a ticket
// it filed.
func (h *harness) underPlan() *store.Task {
	h.t.Helper()
	parent, err := h.store.TrackParent(h.ctx, store.Parent{Kind: store.ParentIssue, LinearID: "issue-100", Ticket: "ENG-100", Title: "Widgets"})
	if err != nil {
		h.t.Fatal(err)
	}
	plan, err := h.store.CreatePlanTask(h.ctx, store.Task{Ticket: "ENG-100", Title: "Widgets", Stage: store.StageImplementing}, "Plan the widgets")
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.ParentID = parent.ID
		return nil
	}); err != nil {
		h.t.Fatal(err)
	}
	return plan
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

// landedAndDeployed lands the approved edit and deploys it, with its retro
// taken, as a task whose fix forward is found after the deploy.
func (h *harness) landedAndDeployed(o *gitorigin.Origin) string {
	h.t.Helper()
	h.approvedEdit(o, "5\n", "five\n")
	h.rebase(o, "")
	h.landCheck()
	sha := h.landHead(o)
	if _, err := h.flow.Landed(h.ctx, h.sess.ID, sha); err != nil {
		h.t.Fatalf("landed: %v", err)
	}
	if _, err := h.flow.Deployed(h.ctx, h.sess.ID); err != nil {
		h.t.Fatalf("deployed: %v", err)
	}
	takeRetro(h.t, h.store, h.flow, h.task.ID, nil)
	return sha
}

func (h *harness) commitFix(o *gitorigin.Origin) {
	h.t.Helper()
	h.write(o, "fix.txt", "fixed\n")
	o.Git(o.Clone, "add", "--all")
	o.Git(o.Clone, "commit", "--quiet", "-m", "ENG-1: fix")
}

func TestAFixToDeployedWorkLandsOnceBenApprovesIt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsAndDeploys)
	first := h.landedAndDeployed(o)
	h.commitFix(o)

	_, err := h.flow.LandCheck(h.ctx, h.sess.ID)
	wantInvalid(t, err, "already landed, so a fix forward is a new change to approve")

	id, err := h.readyFor(request.StageBen, "The deploy broke the bastion run; this fixes it.")
	if err != nil {
		t.Fatalf("ready ben from stage landed: %v", err)
	}
	task, err := h.store.GetTask(h.ctx, h.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Stage != store.StageReview || task.LandedSHA != "" || !task.DeployedAt.IsZero() || task.HeldClose != "" {
		t.Errorf("task = %s landed %q deployed %v held %q; want review with the first land forgotten",
			task.Stage, task.LandedSHA, task.DeployedAt, task.HeldClose)
	}
	if open := h.open(); len(open) != 1 || open[0].ID != id {
		t.Errorf("open = %+v, want only the fix's card, the first land's close card cancelled", open)
	}
	if r := payloadOf[request.Review](t, h.open()[0]); !r.Lands {
		t.Errorf("fix card = %+v, want it to land on main", r)
	}

	h.answer(id, 1)
	if pending := h.pending(store.SessionRoleMain); len(pending) == 0 || pending[len(pending)-1].Kind != MessageLand ||
		strings.Contains(pending[len(pending)-1].Body, first) {
		t.Errorf("pending = %+v, want the land skill for the fix", pending)
	}
	if check := h.landCheck(); !check.Approved || check.Message != landApproved {
		t.Fatalf("check = %+v, want the fix approved to land", check)
	}
	fix := h.landHead(o)
	landed, err := h.flow.Landed(h.ctx, h.sess.ID, fix)
	if err != nil || landed.Stage != store.StageLanded || landed.LandedSHA != fix {
		t.Fatalf("landed the fix = %+v, %v", landed, err)
	}
	if _, err := h.flow.Deployed(h.ctx, h.sess.ID); err != nil {
		t.Fatalf("deployed the fix: %v", err)
	}
	h.coderTurn()
	open := h.open()
	if len(open) != 1 || open[0].Type != store.RequestClose {
		t.Fatalf("open = %+v, want the fix's close card, without a second retro", open)
	}
	if c := payloadOf[request.Close](t, open[0]); c.Landed == nil || c.Landed.SHA != fix {
		t.Errorf("close card = %+v, want it for the fix %s", c.Landed, fix)
	}
}

func TestAFixToWorkNotYetDeployedLandsOnlyOnceApproved(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsAndDeploys)
	h.approvedEdit(o, "5\n", "five\n")
	h.rebase(o, "")
	h.landCheck()
	if _, err := h.flow.Landed(h.ctx, h.sess.ID, h.landHead(o)); err != nil {
		t.Fatalf("landed: %v", err)
	}

	h.commitFix(o)
	_, err := h.flow.LandCheck(h.ctx, h.sess.ID)
	wantInvalid(t, err, "a fix forward is a new change to approve")
	unapproved := h.landHead(o)
	_, err = h.flow.Landed(h.ctx, h.sess.ID, unapproved)
	wantInvalid(t, err, "a fix forward is a new change to approve")
	if task, err := h.store.GetTask(h.ctx, h.task.ID); err != nil || task.LandedSHA == unapproved {
		t.Fatalf("task = %+v, %v; want the unapproved fix not recorded", task, err)
	}

	h.write(o, "fix.txt", "fixed again\n")
	o.Git(o.Clone, "commit", "--quiet", "--all", "-m", "ENG-1: fix again")
	id, err := h.readyFor(request.StageBen, "The deploy failed; this fixes it.")
	if err != nil {
		t.Fatalf("ready ben: %v", err)
	}
	h.answer(id, 1)
	if check := h.landCheck(); !check.Approved || check.Message != landApproved {
		t.Fatalf("check = %+v, want the approved fix to land", check)
	}
	fix := h.landHead(o)
	if landed, err := h.flow.Landed(h.ctx, h.sess.ID, fix); err != nil || landed.LandedSHA != fix {
		t.Fatalf("landed the approved fix = %+v, %v", landed, err)
	}
	if _, err := h.flow.Deployed(h.ctx, h.sess.ID); err != nil {
		t.Fatalf("deployed: %v", err)
	}
}

func TestAFixToLandedWorkWithNoDeployGoesToBen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.landsOnMain(landsOnly)
	h.approvedEdit(o, "5\n", "five\n")
	h.rebase(o, "")
	h.landCheck()
	if _, err := h.flow.Landed(h.ctx, h.sess.ID, h.landHead(o)); err != nil {
		t.Fatalf("landed: %v", err)
	}
	h.commitFix(o)
	_, err := h.flow.LandCheck(h.ctx, h.sess.ID)
	wantInvalid(t, err, "hopper ready ben")
	if _, err := h.readyFor(request.StageReview, ""); err != nil {
		t.Fatalf("ready review from stage landed: %v", err)
	}
	if stage := h.stage(); stage != store.StageReview {
		t.Errorf("stage = %s, want review", stage)
	}
}
