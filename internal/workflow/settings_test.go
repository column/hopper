package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
)

func (h *harness) set(setting task.Setting, on bool) task.Settings {
	h.t.Helper()
	s, err := h.flow.SetSetting(h.ctx, SettingChange{TaskID: h.task.ID, Setting: setting, On: on})
	if err != nil {
		h.t.Fatalf("set %s %v: %v", setting, on, err)
	}
	return s
}

func autoEvents(t *testing.T, st *store.Store, taskID string) []store.CheckpointAuto {
	t.Helper()
	events, err := st.EventsAfter(context.Background(), 0, 10000)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.CheckpointAuto
	for _, e := range events {
		if e.TaskID != taskID || e.Type != store.EventCheckpointAuto {
			continue
		}
		var c store.CheckpointAuto
		if err := json.Unmarshal(e.Payload, &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

// answeredByAuto reads request id and fails unless hopper answered it, by
// auto, with option.
func answeredByAuto(t *testing.T, st *store.Store, id string, typ store.RequestType, option int) *store.Request {
	t.Helper()
	req, err := st.GetRequest(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var a request.Answer
	if err := json.Unmarshal(req.Answer, &a); err != nil {
		t.Fatalf("answer of %s: %v", id, err)
	}
	if req.State != store.RequestAnswered || req.Type != typ || a.By != AnswerByAuto || a.Option != option {
		t.Fatalf("request %s = %s %s with %+v; want a %s answered by %s with option %d", id, req.Type, req.State, a, typ, AnswerByAuto, option)
	}
	return req
}

func TestSettingsFollowTheConfigUntilChanged(t *testing.T) {
	h := newHarness(t)
	h.flow.cfg.Review.Auto = false
	h.flow.cfg.Checkpoints.BeforeMerge = config.CheckpointAuto
	got, err := h.flow.Settings(h.ctx, h.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := (task.Settings{BeforePR: true, BeforeReviewers: true}); got != want {
		t.Errorf("settings = %+v, want the config's %+v", got, want)
	}

	h.set(task.SettingAgentReview, true)
	got = h.set(task.SettingBeforePR, false)
	if want := (task.Settings{AgentReview: true, BeforeReviewers: true}); got != want {
		t.Errorf("settings = %+v, want %+v", got, want)
	}
	h.flow.cfg.Review.Auto = true
	h.flow.cfg.Checkpoints.BeforeMerge = config.CheckpointAsk
	if got, _ := h.flow.Settings(h.ctx, h.task.ID); !got.BeforeMerge || got.BeforePR {
		t.Errorf("settings = %+v; an unchanged setting follows the config, a changed one stays", got)
	}
	if v := h.view(); v.Settings == nil || v.Settings.BeforePR || !v.Settings.AgentReview {
		t.Errorf("view settings = %+v", v.Settings)
	}
}

func TestASettingChangeIsChecked(t *testing.T) {
	h := newHarness(t)
	_, err := h.flow.SetSetting(h.ctx, SettingChange{TaskID: h.task.ID, Setting: "yolo", On: true})
	wantInvalid(t, err, `no setting "yolo"`)

	chat, err := h.store.CreateTask(h.ctx, store.Task{Title: "c", Kind: store.TaskKindChat, Stage: store.StageCoding})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.flow.SetSetting(h.ctx, SettingChange{TaskID: chat.ID, Setting: task.SettingBeforePR})
	wantInvalid(t, err, "no settings to change")

	got, err := h.flow.SetSetting(h.ctx, SettingChange{SessionID: h.sess.ID, Setting: task.SettingBeforeMerge})
	if err != nil || got.BeforeMerge {
		t.Errorf("set from the session: %+v, %v", got, err)
	}
	changes, err := h.store.SettingChanges(h.ctx, h.task.ID)
	if err != nil || len(changes) != 1 || changes[0].By != h.sess.ID {
		t.Errorf("changes = %+v, %v; want one by the session", changes, err)
	}
}

func TestAgentReviewOffMidRoundGoesToBenAndOnAgainTakesItBack(t *testing.T) {
	h := newHarness(t)
	docs := h.withDocs()
	h.change(h.inWorktree())
	rev := h.inAgentReview()
	var stopped []string
	h.flow.stopSession = func(ctx context.Context, id, _ string) error {
		stopped = append(stopped, id)
		_, err := h.store.UpdateSession(ctx, id, store.EventSessionEnded, func(s *store.Session) error {
			s.EndedAt = h.flow.now()
			return nil
		})
		return err
	}
	h.queue(store.SessionRoleReview, "the kickoff, not delivered yet")

	h.set(task.SettingAgentReview, false)
	open := h.open()
	if len(open) != 1 {
		t.Fatalf("open = %+v, want Ben's review card", open)
	}
	card := payloadOf[request.Review](t, open[0])
	if card.Summary != "Sent to you before the agent review finished, at round 1." || card.Checkpoint != request.CheckpointBeforePR ||
		len(card.Items) != 1 || card.Items[0].Kind != request.ItemDiff {
		t.Errorf("card = %+v, want the before_pr card with the diff", card)
	}
	if l := h.loop(); l.Phase != store.LoopPhaseBen {
		t.Errorf("loop = %+v, want Ben's", l)
	}
	if !slices.Equal(stopped, []string{rev.ID}) {
		t.Errorf("stopped = %v, want the reviewer", stopped)
	}
	if pending := h.pending(store.SessionRoleReview); len(pending) != 0 {
		t.Errorf("for the stopped reviewer = %+v, want nothing", pending)
	}

	// Off again changes nothing more, and its snapshot is dropped.
	h.set(task.SettingAgentReview, false)
	if n := len(h.open()); n != 1 {
		t.Errorf("%d open, want the one card", n)
	}
	if entries, _ := os.ReadDir(filepath.Join(docs, h.task.ID)); len(entries) != 1 {
		t.Errorf("docs = %v, want the card's one snapshot", entries)
	}

	h.set(task.SettingAgentReview, true)
	got, err := h.store.GetRequest(h.ctx, open[0].ID)
	if err != nil || got.State != store.RequestCancelled {
		t.Errorf("Ben's card = %+v, %v; want cancelled", got, err)
	}
	if l := h.loop(); l.Phase != store.LoopPhaseAgent || l.Round != 1 || l.WaitingOn != store.WaitingOnReviewer {
		t.Errorf("loop = %+v, want round 1 with the reviewer", l)
	}
	if pending := h.pending(store.SessionRoleReview); len(pending) != 1 || pending[0].Kind != MessageReviewKickoff {
		t.Errorf("for the reviewer = %+v, want the kickoff", pending)
	}
	select {
	case <-h.flow.startWake:
	default:
		t.Error("the start loop was not woken to start a reviewer")
	}
	if stage := h.stage(); stage != store.StageReview {
		t.Errorf("stage = %s, want review", stage)
	}

	// The stopped reviewer was the old review's: a new one starts.
	starts := 0
	h.flow.startReviewer = func(ctx context.Context, taskID string) (*store.Session, error) {
		starts++
		return h.store.CreateSession(ctx, store.Session{TaskID: taskID, Role: store.SessionRoleReview, Harness: "fake", TmuxName: "tmux-r2"})
	}
	if err := h.flow.PollReviewers(h.ctx); err != nil {
		t.Fatal(err)
	}
	if starts != 1 || len(h.open()) != 0 {
		t.Errorf("started %d reviewers, open %+v; want one started and nothing for Ben", starts, h.open())
	}
}

func TestAgentReviewOnWithNoCardAppliesAtTheNextTurn(t *testing.T) {
	h := newHarness(t)
	h.flow.cfg.Review.Auto = false
	h.change(h.inWorktree())
	h.ready(h.sess.ID)
	h.set(task.SettingAgentReview, true)
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v, want nothing yet", open)
	}
	h.coderTurn()
	if stage, l := h.stage(), h.loop(); stage != store.StageReview || l.Phase != store.LoopPhaseAgent {
		t.Errorf("stage %s, loop %+v; want the agent review", stage, l)
	}
}

func TestBeforePROffSendsTheCoderToOpenThePR(t *testing.T) {
	h := newHarness(t)
	h.withDocs()
	h.change(h.inWorktree())
	h.set(task.SettingBeforePR, false)
	rev := h.inAgentReview()
	if _, err := h.flow.Approve(h.ctx, rev.ID, "Looks good."); err != nil {
		t.Fatal(err)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v, want no card", open)
	}
	if got := h.stage(); got != store.StagePR {
		t.Errorf("stage = %s, want pr", got)
	}
	if pending := h.pending(store.SessionRoleMain); len(pending) != 1 || pending[0].Kind != MessageOpenPR {
		t.Errorf("pending = %+v, want the pr message", pending)
	}
	auto := autoEvents(t, h.store, h.task.ID)
	if len(auto) != 1 || auto[0].Checkpoint != string(request.CheckpointBeforePR) || auto[0].Did != "sent the coder to open the PR" {
		t.Fatalf("recorded = %+v", auto)
	}
	card := answeredByAuto(t, h.store, auto[0].RequestID, store.RequestReview, 1)
	if rv := payloadOf[request.Review](t, *card); rv.Checkpoint != request.CheckpointBeforePR || rv.Options[0].Action != request.DoPR || rv.Patch != h.patchNow() {
		t.Errorf("approved card = %+v; want the diff's before_pr card, approved", rv)
	}
}

func TestBeforePROnAgainBeforeTheReviewEndsRestoresTheCard(t *testing.T) {
	h := newHarness(t)
	h.withDocs()
	h.change(h.inWorktree())
	h.set(task.SettingBeforePR, false)
	h.set(task.SettingBeforePR, true)
	card, _ := h.toBensCard()
	if r := payloadOf[request.Review](t, card); r.Checkpoint != request.CheckpointBeforePR {
		t.Errorf("card = %+v", r)
	}
	if auto := autoEvents(t, h.store, h.task.ID); len(auto) != 0 {
		t.Errorf("recorded = %+v, want nothing", auto)
	}
}

func (r *prRig) set(setting task.Setting, on bool) {
	r.t.Helper()
	if _, err := r.flow.SetSetting(r.ctx, SettingChange{TaskID: r.task.ID, Setting: setting, On: on}); err != nil {
		r.t.Fatal(err)
	}
}

func TestBeforeReviewersOffAsksReviewbotThenTheCodeOwners(t *testing.T) {
	r := newPRRig(t, "reviewbot: true")
	r.set(task.SettingBeforeReviewers, false)
	r.apply(openPR(nil))
	if open := r.open(); len(open) != 0 {
		t.Errorf("open = %+v, want no card", open)
	}
	want := [][]string{{"pr", "edit", "https://github.com/column/hopper/pull/7", "--add-reviewer", pr.ReviewbotLogin}}
	if !slices.EqualFunc(r.gh.calls, want, slices.Equal) {
		t.Errorf("gh calls = %q", r.gh.calls)
	}
	if got := r.waits(); !slices.Equal(got, []string{"ci:7", "reviewers:7"}) {
		t.Errorf("waits = %v", got)
	}
	auto := autoEvents(t, r.store, r.task.ID)
	if len(auto) != 1 || auto[0].Did != "asked column-reviewbot to review PR #7" || auto[0].RequestID == "" {
		t.Fatalf("recorded = %+v", auto)
	}
	answeredByAuto(t, r.store, auto[0].RequestID, store.RequestReviewers, request.OptionRequestReviewers)

	r.apply(openPR(func(s *pr.Status) { s.Requested = []string{pr.ReviewbotLogin} }))
	if n := len(r.gh.calls); n != 1 {
		t.Errorf("asked again: %q", r.gh.calls)
	}
}

func TestBeforeReviewersOffWithNobodyToAskAsksBen(t *testing.T) {
	r := newPRRig(t, "reviewers: skip")
	r.set(task.SettingBeforeReviewers, false)
	r.apply(openPR(func(s *pr.Status) { s.ReviewDecision = "REVIEW_REQUIRED" }))
	r.only(store.RequestReviewers)
	if len(r.gh.calls) != 0 {
		t.Errorf("gh calls = %q", r.gh.calls)
	}
}

func TestBeforeMergeOffMergesOnlyWhatGitHubAllows(t *testing.T) {
	ready := func(s *pr.Status) { s.CI, s.MergeState, s.ReviewDecision = pr.CIPassing, "CLEAN", "APPROVED" }
	for name, tt := range map[string]struct {
		status    func(*pr.Status)
		ghFail    string
		wantMerge bool
		wantCard  store.RequestType
	}{
		"clean passing and approved": {status: ready, wantMerge: true},
		"no review required":         {status: func(s *pr.Status) { ready(s); s.ReviewDecision = "" }, wantMerge: true},
		"unstable":                   {status: func(s *pr.Status) { ready(s); s.MergeState = "UNSTABLE" }},
		"review required": {status: func(s *pr.Status) { ready(s); s.ReviewDecision = "REVIEW_REQUIRED"; s.MergeState = "CLEAN" },
			wantCard: store.RequestReviewers},
		"changes requested": {status: func(s *pr.Status) { ready(s); s.ReviewDecision = "CHANGES_REQUESTED" }},
		"blocked":           {status: func(s *pr.Status) { ready(s); s.MergeState = "BLOCKED" }},
		"gh refuses":        {status: ready, ghFail: "pr merge"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newPRRig(t, "reviewers: skip")
			r.set(task.SettingBeforeMerge, false)
			r.gh.fail = tt.ghFail
			r.apply(openPR(tt.status))
			merged := slices.ContainsFunc(r.gh.calls, func(c []string) bool { return len(c) > 1 && c[1] == "merge" })
			if tt.wantMerge {
				last := r.gh.calls[len(r.gh.calls)-1]
				if !slices.Equal(last, []string{"pr", "merge", "https://github.com/column/hopper/pull/7", "--squash", "--match-head-commit", "abc"}) {
					t.Errorf("merged with gh %q", last)
				}
				if open := r.open(); len(open) != 0 {
					t.Errorf("open = %+v, want no card", open)
				}
				if got := r.waits(); !slices.Equal(got, []string{"merge:7"}) {
					t.Errorf("waits = %v", got)
				}
				auto := autoEvents(t, r.store, r.task.ID)
				if len(auto) != 1 || auto[0].Did != "merged PR #7 at abc" {
					t.Fatalf("recorded = %+v", auto)
				}
				answeredByAuto(t, r.store, auto[0].RequestID, store.RequestMerge, request.OptionMerge)
				return
			}
			if merged && tt.ghFail == "" {
				t.Errorf("merged: gh calls %q", r.gh.calls)
			}
			want := cmp.Or(tt.wantCard, store.RequestMerge)
			if pr.CanMerge(openPR(tt.status).MergeState) &&
				!slices.ContainsFunc(r.open(), func(q store.Request) bool { return q.Type == want }) {
				t.Errorf("open = %+v, want Ben's %s card", r.open(), want)
			}
			if auto := autoEvents(t, r.store, r.task.ID); len(auto) != 0 {
				t.Errorf("recorded = %+v, want nothing", auto)
			}
		})
	}
}

func TestBeforeMergeOffWaitsForReviewers(t *testing.T) {
	ready := func(s *pr.Status) { s.CI, s.MergeState, s.ReviewDecision = pr.CIPassing, "CLEAN", "" }
	merged := func(r *prRig) bool {
		return slices.ContainsFunc(r.gh.calls, func(c []string) bool { return len(c) > 1 && c[1] == "merge" })
	}
	t.Run("Ben picks the reviewers", func(t *testing.T) {
		r := newPRRig(t, "reviewbot: false")
		r.set(task.SettingBeforeMerge, false)
		r.apply(openPR(ready))
		r.apply(openPR(ready))
		if merged(r) {
			t.Errorf("merged with the reviewers card open: gh calls %q", r.gh.calls)
		}
		open := r.open()
		if len(open) != 1 || open[0].Type != store.RequestReviewers {
			t.Errorf("open = %+v, want only Ben's reviewers card", open)
		}
	})
	t.Run("reviewers asked and not yet answered", func(t *testing.T) {
		r := newPRRig(t, "reviewers: skip")
		r.set(task.SettingBeforeMerge, false)
		r.apply(openPR(func(s *pr.Status) { ready(s); s.Requested = []string{"alice"} }))
		if merged(r) || len(r.open()) != 0 {
			t.Errorf("with alice asked: gh calls %q, open %+v", r.gh.calls, r.open())
		}
		r.apply(openPR(ready))
		if !merged(r) {
			t.Errorf("alice answered: gh calls %q, want the merge", r.gh.calls)
		}
	})
}

func (h *harness) raiseLoopQuestion(q request.Question) store.Request {
	h.t.Helper()
	if err := h.store.InTx(h.ctx, func(tx store.Tx) error { return raiseCard(h.task.ID, store.RequestQuestion, &q)(h.ctx, tx) }); err != nil {
		h.t.Fatal(err)
	}
	for _, r := range h.open() {
		if r.Type == store.RequestQuestion && payloadOf[request.Question](h.t, r).Action == q.Action {
			return r
		}
	}
	h.t.Fatalf("no open %s question", q.Action)
	return store.Request{}
}

func (h *harness) wantCancelled(id string) {
	h.t.Helper()
	if got, err := h.store.GetRequest(h.ctx, id); err != nil || got.State != store.RequestCancelled {
		h.t.Errorf("%s = %+v, %v; want cancelled", id, got, err)
	}
}

func TestAgentReviewOffCancelsTheLoopsQuestions(t *testing.T) {
	h := newHarness(t)
	h.withDocs()
	h.change(h.inWorktree())
	h.inAgentReview()
	capped := h.raiseLoopQuestion(loopCapQuestion(Ticket{ID: "ENG-1"}, 5, "Still wrong."))

	h.set(task.SettingAgentReview, false)
	h.wantCancelled(capped.ID)
	if open := h.open(); len(open) != 1 || open[0].Type != store.RequestReview {
		t.Errorf("open = %+v, want only Ben's review card", open)
	}

	silent := h.raiseLoopQuestion(reviewerSilentQuestion(Ticket{ID: "ENG-1"}, 1))
	h.set(task.SettingAgentReview, true)
	h.wantCancelled(silent.ID)
	if l := h.loop(); l.Phase != store.LoopPhaseAgent || l.Round != 1 {
		t.Errorf("loop = %+v, want a new agent review", l)
	}
}

func TestAgentReviewOffCancelsTheStoppedReviewersAsks(t *testing.T) {
	h := newHarness(t)
	h.withDocs()
	h.change(h.inWorktree())
	rev := h.inAgentReview()
	asked, err := h.flow.Ask(h.ctx, rev.ID, request.Question{Text: "Is the flag meant to default on?", Options: []string{"Yes", "No"}})
	if err != nil {
		t.Fatal(err)
	}
	coders, err := h.flow.Ask(h.ctx, h.sess.ID, request.Question{Text: "Tabs or spaces?", Options: []string{"Tabs", "Spaces"}})
	if err != nil {
		t.Fatal(err)
	}

	h.set(task.SettingAgentReview, false)
	h.wantCancelled(asked.ID)
	var types []store.RequestType
	for _, r := range h.open() {
		types = append(types, r.Type)
		if r.Type == store.RequestQuestion && r.ID != coders.ID {
			t.Errorf("open question %s is not the coder's", r.ID)
		}
	}
	if len(types) != 2 {
		t.Errorf("open = %v, want Ben's review card and the coder's question", types)
	}
}

func TestAgentReviewOnWhileTheCoderAnswersBenStartsAfterItsTurn(t *testing.T) {
	h := newHarness(t)
	onDiff, onDoc := h.commentedRound()

	h.set(task.SettingAgentReview, true)
	if l := h.loop(); l.Phase != store.LoopPhaseBen || l.WaitingOn != store.WaitingOnCoder {
		t.Fatalf("loop = %+v; the coder's turn is not cut short", l)
	}
	if err := h.deliver(); err != nil {
		t.Fatal(err)
	}
	h.startTurn(h.sess.ID)
	h.setBrief(briefFields("Answered Ben."))
	h.reply(onDiff.ID, "x is the flag.")
	h.reply(onDoc.ID, "Swapped.")
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}

	if l := h.loop(); l.Phase != store.LoopPhaseAgent || l.Round != 1 || l.WaitingOn != store.WaitingOnReviewer {
		t.Errorf("loop = %+v, want a new agent review", l)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v, want nothing for Ben", open)
	}
	if pending := h.pending(store.SessionRoleReview); len(pending) != 1 || pending[0].Kind != MessageReviewKickoff {
		t.Errorf("for the reviewer = %+v, want the kickoff", pending)
	}
}

func TestTheCoderAnsweringBenGoesBackToBenWithAgentReviewLeftOn(t *testing.T) {
	h := newHarness(t)
	h.set(task.SettingAgentReview, true)
	onDiff, onDoc := h.commentedRound()
	if err := h.deliver(); err != nil {
		t.Fatal(err)
	}
	h.startTurn(h.sess.ID)
	h.setBrief(briefFields("Answered Ben."))
	h.reply(onDiff.ID, "x is the flag.")
	h.reply(onDoc.ID, "Swapped.")
	h.setTurn(h.sess.ID, store.TurnIdle)
	if err := h.flow.AfterTurnEnd(h.ctx, h.sess.ID); err != nil {
		t.Fatal(err)
	}
	if open := h.open(); len(open) != 1 || open[0].Type != store.RequestReview {
		t.Errorf("open = %+v, want Ben's next round; loop %+v", open, h.loop())
	}
}

// TestBeforeReviewersOffNeverAsksTheReviewTeam: hopper's own picks come from
// code owners, never the review team, which it would ask all of.
func TestBeforeReviewersOffNeverAsksTheReviewTeam(t *testing.T) {
	r := newPRRig(t, "reviewbot: true")
	r.reconfigure("repos:\n  hopper: {path: %s, github: column/hopper, reviewbot: true}\ngithub: {poll: 30s, review_team: column/core-eng}\n", r.origin.Clone)
	r.gh.members = `[{"login":"alice"},{"login":"carol"}]`
	r.set(task.SettingBeforeReviewers, false)
	r.apply(openPR(nil))
	for _, c := range r.gh.calls {
		if strings.Contains(strings.Join(c, " "), "alice") || strings.Contains(strings.Join(c, " "), "/teams/") {
			t.Errorf("gh call %q reads or asks the team", c)
		}
	}
	if auto := autoEvents(t, r.store, r.task.ID); len(auto) != 1 || auto[0].Did != "asked column-reviewbot to review PR #7" {
		t.Errorf("recorded = %+v", auto)
	}
}
