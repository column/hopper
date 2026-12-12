package workflow

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

func (h *harness) readyFor(stage request.ReadyStage, summary string, options ...request.Option) (string, error) {
	h.t.Helper()
	return h.flow.ReadyFor(h.ctx, ReadyCall{SessionID: h.sess.ID, Stage: stage, Summary: summary, Options: options})
}

func (h *harness) readyEvents() []store.Ready {
	h.t.Helper()
	events, err := h.store.TaskEventsAfter(h.ctx, h.task.ID, 0, 10000)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []store.Ready
	for _, e := range events {
		if e.Type != store.EventTaskReady {
			continue
		}
		var r store.Ready
		if err := json.Unmarshal(e.Payload, &r); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestReadyBenRaisesTheCodersCardAndReplacesTheLastOne(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landsOnMain(landsOnly)
	h.ready(h.sess.ID)
	split := request.Option{Label: "Split it", Action: "split"}
	land := request.Option{Label: "Land it", Action: request.DoLand}

	first, err := h.readyFor(request.StageBen, "Renamed x.", land, split)
	if err != nil {
		t.Fatal(err)
	}
	rv := payloadOf[request.Review](t, *h.request(first))
	if rv.Summary != "Renamed x." || rv.Stage != request.StageBen || rv.Checkpoint != request.CheckpointBeforePR ||
		len(rv.Options) != 2 || rv.Options[0] != land || rv.Patch != h.patchNow() || rv.Round != 1 || !rv.Lands {
		t.Errorf("card = %+v", rv)
	}
	if len(rv.Items) != 1 || rv.Items[0].Kind != request.ItemDiff {
		t.Errorf("items = %+v, want the diff", rv.Items)
	}
	if h.stage() != store.StageReview || h.loop().Phase != store.LoopPhaseBen {
		t.Errorf("stage %s, loop %+v; want review in Ben's phase", h.stage(), h.loop())
	}

	second, err := h.readyFor(request.StageBen, "Renamed x and y.")
	if err != nil {
		t.Fatal(err)
	}
	if got := h.request(first).State; got != store.RequestCancelled {
		t.Errorf("first card is %s, want cancelled", got)
	}
	open := h.open()
	if len(open) != 1 || open[0].ID != second {
		t.Fatalf("open = %+v, want the second card alone", open)
	}
	rv = payloadOf[request.Review](t, open[0])
	if rv.Round != 2 || len(rv.Options) != 2 || rv.Options[0].Action != request.DoLand || rv.Options[1].Action != request.DoComments {
		t.Errorf("second card = %+v, want the default options", rv)
	}
	if ev := h.readyEvents(); len(ev) != 2 || ev[1] != (store.Ready{Stage: "ben", Summary: "Renamed x and y.", RequestID: second}) {
		t.Errorf("ready events = %+v", ev)
	}

	h.coderTurn()
	if open := h.open(); len(open) != 1 || open[0].ID != second || h.stage() != store.StageReview {
		t.Errorf("after the coder's turn: open %+v, stage %s; the card stands", open, h.stage())
	}
	h.answer(second, 1)
	if action, _ := h.approvalOf(); action != request.DoLand || h.stage() != store.StageLanding {
		t.Errorf("grant %s, stage %s; want land granted and stage landing", action, h.stage())
	}
}

func TestBensChoiceOnTheCodersOptionsComesBack(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landsOnMain(landsOnly)
	id, err := h.readyFor(request.StageBen, "Two ways to go.", request.Option{Label: "Ship as is", Action: request.DoLand},
		request.Option{Label: "Split it", Action: "split"})
	if err != nil {
		t.Fatal(err)
	}
	h.answer(id, 2)
	pending := h.pending(store.SessionRoleMain)
	if len(pending) != 1 || pending[0].Body != `Ben chose "Split it" (split) on your ben card.` || h.stage() != store.StageCoding {
		t.Errorf("pending %+v, stage %s; want his choice back and stage coding", pending, h.stage())
	}
}

func TestReadyCodingTakesTheCardBackAndLiftsTheGrant(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landsOnMain(landsOnly)
	first, err := h.readyFor(request.StageBen, "Done.")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.flow.Answer(h.ctx, first, request.Answer{Text: "land it"}); err != nil {
		t.Fatal(err)
	}
	if action, _ := h.approvalOf(); action != request.DoAny {
		t.Fatalf("grant = %s, want any", action)
	}
	second, err := h.readyFor(request.StageBen, "Done again.")
	if err != nil {
		t.Fatal(err)
	}

	if id, err := h.readyFor(request.StageCoding, ""); err != nil || id != "" {
		t.Fatalf("ready coding = %q, %v", id, err)
	}
	if got := h.request(second).State; got != store.RequestCancelled {
		t.Errorf("card is %s, want cancelled", got)
	}
	if action, patch := h.approvalOf(); action != "" || patch != "" {
		t.Errorf("grant = %s %q, want none", action, patch)
	}
	if _, err := h.store.GetLoop(h.ctx, h.task.ID); err == nil {
		t.Errorf("the loop is still there")
	}
	if h.stage() != store.StageCoding {
		t.Errorf("stage = %s, want coding", h.stage())
	}
}

func TestReadyReviewStartsTheReviewer(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	o := h.inWorktree()
	_, err := h.readyFor(request.StageReview, "")
	wantInvalid(t, err, "no changes for a reviewer")

	h.change(o)
	if _, err := h.readyFor(request.StageReview, ""); err != nil {
		t.Fatal(err)
	}
	if h.stage() != store.StageReview || h.loop().Phase != store.LoopPhaseAgent || h.loop().Round != 1 {
		t.Errorf("stage %s, loop %+v; want round 1 of the agent review", h.stage(), h.loop())
	}
	if pending := h.pending(store.SessionRoleReview); len(pending) != 1 || pending[0].Kind != MessageReviewKickoff {
		t.Errorf("reviewer pending = %+v, want the kickoff", pending)
	}
}

func TestReadyMergeAndCloseRaiseBensCards(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.inWorktree()
	_, err := h.readyFor(request.StageMerge, "CI green, approved.")
	wantInvalid(t, err, "is in stage coding; hopper ready merge is for a task in stage pr")
	_, err = h.readyFor(request.StageClose, "Done.")
	wantInvalid(t, err, "hopper ready close is for a task in stage pr or landed")
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.Stage = store.StagePR
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err = h.readyFor(request.StageMerge, "CI green, approved.")
	wantInvalid(t, err, "no open PR to merge")
	_, err = h.readyFor(request.StageClose, "Done.")
	wantInvalid(t, err, "nothing merged or landed")
	_, err = h.readyFor(request.StageBen, "Done.")
	wantInvalid(t, err, "hopper ready ben is for a task in stage coding, review or landed")

	save := func(state store.PRState) {
		t.Helper()
		if err := h.store.InTx(h.ctx, func(tx store.Tx) error {
			_, err := tx.SavePR(h.ctx, store.PR{TaskID: h.task.ID, Number: 7, URL: "https://github.com/column/hopper/pull/7",
				HeadSHA: "abc123", State: state, CI: "passing"})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	save(store.PROpen)
	id, err := h.readyFor(request.StageMerge, "CI green, approved.")
	if err != nil {
		t.Fatal(err)
	}
	r := h.request(id)
	m := payloadOf[request.Merge](t, *r)
	if r.Type != store.RequestMerge || m.PR.Number != 7 || m.Head != "abc123" || m.Summary != "CI green, approved." || m.Key != "merge:abc123" {
		t.Errorf("merge card = %+v", m)
	}

	save(store.PRMerged)
	closeID, err := h.readyFor(request.StageClose, "Shipped the rename.")
	if err != nil {
		t.Fatal(err)
	}
	if h.request(id).State != store.RequestCancelled {
		t.Errorf("the merge card is still open")
	}
	c := payloadOf[request.Close](t, h.closeAfterRetro(closeID))
	if c.PR.Number != 7 || c.Comment != "Merged in https://github.com/column/hopper/pull/7.\n\nShipped the rename." {
		t.Errorf("close card = %+v", c)
	}
}

// closeAfterRetro checks that ready close held its card, id empty, for the
// retro, plays the retro, and returns the close card it then raised.
func (h *harness) closeAfterRetro(id string) store.Request {
	h.t.Helper()
	if id != "" {
		h.t.Fatalf("ready close raised %s before the retro", id)
	}
	takeRetro(h.t, h.store, h.flow, h.task.ID, nil)
	open := h.open()
	i := slices.IndexFunc(open, func(r store.Request) bool { return r.Type == store.RequestClose })
	if i < 0 {
		h.t.Fatalf("open after the retro = %+v, want the close card", open)
	}
	return open[i]
}

func TestReadyCloseAfterLanding(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landsOnMain(landsAndDeploys)
	sha := strings.Repeat("a", 40)
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.Stage = store.StageLanded
		t.LandedSHA = sha
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err := h.readyFor(request.StageClose, "Landed the rename.")
	wantInvalid(t, err, "is not deployed")
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.DeployedAt = h.flow.now()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	id, err := h.readyFor(request.StageClose, "Landed the rename.")
	if err != nil {
		t.Fatal(err)
	}
	c := payloadOf[request.Close](t, h.closeAfterRetro(id))
	if c.Landed == nil || c.Landed.SHA != sha || !c.Landed.Deployed ||
		c.Comment != "Landed on main in https://github.com/column/hopper/commit/"+sha+".\n\nLanded the rename." {
		t.Errorf("close card = %+v", c)
	}
	task, err := h.store.GetTask(h.ctx, h.task.ID)
	if err != nil || task.Stage != store.StageLanded || task.LandedSHA != sha || task.DeployedAt.IsZero() {
		t.Fatalf("task after ready close = %+v, %v; want it still landed and deployed", task, err)
	}
	again, err := h.readyFor(request.StageClose, "Landed the rename, again.")
	if err != nil {
		t.Fatalf("ready close again: %v", err)
	}
	open := h.open()
	if len(open) != 1 || open[0].ID != again {
		t.Fatalf("open = %+v, want only the second close card", open)
	}
	if c := payloadOf[request.Close](t, open[0]); c.Landed == nil || c.Landed.SHA != sha {
		t.Errorf("second close card = %+v, want it for %s", c.Landed, sha)
	}
}

func TestReadyRefusesWhatItCannotDo(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landsOnMain("")
	rev := h.newSession(store.SessionRoleReview)
	_, err := h.flow.ReadyFor(h.ctx, ReadyCall{SessionID: rev.ID, Stage: request.StageBen, Summary: "x"})
	wantInvalid(t, err, "only the coder runs hopper ready")

	for _, c := range []struct {
		stage   request.ReadyStage
		summary string
		options []request.Option
		want    string
	}{
		{"ship", "x", nil, `unknown stage "ship"`},
		{request.StageBen, "", nil, "needs a --summary"},
		{request.StageMerge, "x", []request.Option{{Label: "Go", Action: "go"}}, "options are for hopper ready ben"},
		{request.StageBen, "x", []request.Option{{Label: "Land", Action: request.DoLand}}, "opens PRs; it does not land on main"},
		{request.StageBen, "x", []request.Option{{Label: "Merge", Action: request.DoMerge}}, "use hopper ready merge"},
		{request.StageBen, "x", []request.Option{{Label: "Any", Action: request.DoAny}}, "is not a lowercase word"},
		{request.StageBen, "x", []request.Option{{Label: "a", Action: "a"}, {Label: "b", Action: "b"}, {Label: "c", Action: "c"},
			{Label: "d", Action: "d"}, {Label: "e", Action: "e"}}, "at most 4 options"},
	} {
		_, err := h.readyFor(c.stage, c.summary, c.options...)
		wantInvalid(t, err, c.want)
	}
	if open := h.open(); len(open) != 0 {
		t.Errorf("open = %+v, want nothing raised", open)
	}
}

func TestReadyReplacesTheAgentReviewInFlight(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landsOnMain(landsOnly)
	h.inAgentReview()
	if pending := h.pending(store.SessionRoleReview); len(pending) != 0 {
		t.Fatalf("reviewer pending = %+v", pending)
	}
	if err := h.store.InTx(h.ctx, func(tx store.Tx) error {
		if err := h.flow.Queue(h.ctx, tx, store.Message{TaskID: h.task.ID, Role: store.SessionRoleMain, Kind: MessageLoopFeedback, Body: "old feedback"}); err != nil {
			return err
		}
		return h.flow.Queue(h.ctx, tx, store.Message{TaskID: h.task.ID, Role: store.SessionRoleReview, Kind: MessageReviewKickoff, Body: "old round"})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.readyFor(request.StageReview, ""); err != nil {
		t.Fatal(err)
	}
	pending := h.pending(store.SessionRoleReview)
	if len(pending) != 1 || pending[0].Body == "old round" {
		t.Errorf("reviewer pending = %+v, want the new kickoff alone", pending)
	}
	if pending := h.pending(store.SessionRoleMain); len(pending) != 0 {
		t.Errorf("coder pending = %+v, want the old round's feedback dropped", pending)
	}
	if _, err := h.readyFor(request.StageBen, "Over to Ben."); err != nil {
		t.Fatal(err)
	}
	if pending := h.pending(store.SessionRoleReview); len(pending) != 0 {
		t.Errorf("reviewer pending = %+v, want nothing once Ben has it", pending)
	}
}

func TestApproveOnACardWithNoOptionsDoesWhatTheRepoDoes(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.landsOnMain(landsOnly)
	card, _ := h.toBensCard()
	rv := payloadOf[request.Review](t, card)
	rv.Options, rv.Stage = nil, ""
	h.setPayload(card.ID, rv)
	h.answer(card.ID, 1)
	if action, _ := h.approvalOf(); action != request.DoLand || h.stage() != store.StageLanding {
		t.Errorf("grant %s, stage %s; want land, as the repo lands on main", action, h.stage())
	}
}

func TestACustomOptionOnAnAgentsReviewGoesBackAsBensChoice(t *testing.T) {
	t.Parallel()
	rv := &request.Review{Summary: "x", Options: []request.Option{{Label: "Deploy to staging", Action: "staging"}, {Label: "Send comments", Action: request.DoComments}}}
	if got := answerMessage("r-1", rv, request.Answer{Option: 1}); got != `Ben chose "Deploy to staging" (staging) on your ben card.` {
		t.Errorf("answer message = %q", got)
	}
	if got := answerMessage("r-1", &request.Review{Summary: "x"}, request.Answer{Text: "why?"}); got != reviewRedirected("r-1", "why?") {
		t.Errorf("text answer = %q", got)
	}
}
