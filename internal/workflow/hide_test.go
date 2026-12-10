package workflow

import (
	"errors"
	"testing"

	"github.com/column/hopper/internal/store"
)

func TestAHiddenDocLeavesTheImagesAndFreesItsPlaceUnderTheCap(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withDocs()
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	shot := h.show("shot.png", png)
	for range MaxShownDocs - 1 {
		h.show("plan.md", []byte("# Plan\n"))
	}
	if _, err := h.flow.Show(h.ctx, h.sess.ID, h.t.TempDir()+"/x.md", ""); err == nil {
		t.Fatal("showed a doc past the cap")
	}

	hidden, err := h.flow.HideDoc(h.ctx, h.sess.ID, shot.ID)
	if err != nil || hidden.HiddenAt.IsZero() {
		t.Fatalf("hide = %+v, %v; want it hidden", hidden, err)
	}
	images, err := h.flow.Images(h.ctx, h.sess.ID)
	if err != nil || len(images.Images) != 0 {
		t.Errorf("images after the hide = %+v, %v; want none", images, err)
	}
	h.show("more.md", []byte("# More\n"))

	again, err := h.flow.HideDoc(h.ctx, h.sess.ID, shot.ID)
	if err != nil || !again.HiddenAt.Equal(hidden.HiddenAt) {
		t.Errorf("hiding again = %+v, %v; want it left as it was", again, err)
	}
	shown, err := h.flow.SetDocHidden(h.ctx, shot.ID, false)
	if err != nil || !shown.HiddenAt.IsZero() {
		t.Errorf("Ben showing it = %+v, %v", shown, err)
	}
	if images, err := h.flow.Images(h.ctx, h.sess.ID); err != nil || len(images.Images) != 1 {
		t.Errorf("images after Ben showed it = %+v, %v; want the shot", images, err)
	}
	events, err := h.store.TaskEventsAfter(h.ctx, h.task.ID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var hides, shows int
	for _, e := range events {
		switch e.Type {
		case store.EventDocHidden:
			hides++
		case store.EventDocShown:
			shows++
		}
	}
	if hides != 1 || shows != 1 {
		t.Errorf("events: %d hidden, %d shown; want one of each", hides, shows)
	}
}

func TestAnAgentHidesOnlyItsOwnTasksDocs(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	other, err := h.store.CreateTask(h.ctx, store.Task{Title: "other", Stage: store.StageCoding})
	if err != nil {
		t.Fatal(err)
	}
	var doc *store.Doc
	if err := h.store.InTx(h.ctx, func(tx store.Tx) error {
		doc, err = tx.CreateDoc(h.ctx, store.Doc{ID: "d-other", TaskID: other.ID, Kind: store.DocMarkdown, Title: "x", Path: "/nowhere"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.HideDoc(h.ctx, h.sess.ID, doc.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("hide another task's doc: %v; want not found", err)
	}
	if _, err := h.flow.HideDoc(h.ctx, h.sess.ID, "d-none"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("hide a doc that isn't: %v; want not found", err)
	}
}

func TestBenRemovesAnAgentsLink(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if _, err := h.flow.SetLink(h.ctx, h.sess.ID, "https://example.com/a", "A"); err != nil {
		t.Fatal(err)
	}
	if err := h.flow.RemoveTaskLink(h.ctx, h.task.ID, "https://example.com/a"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if links := h.links(); len(links) != 0 {
		t.Errorf("links = %+v; want none", links)
	}
	wantInvalid(t, h.flow.RemoveTaskLink(h.ctx, h.task.ID, "https://example.com/a"), "has no link")
	if err := h.flow.RemoveTaskLink(h.ctx, "t-none", "https://example.com/a"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("remove from no task: %v; want not found", err)
	}
}

func TestAWithdrawnRunClosesItsCardAndNeverRuns(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	raised, steps := h.raiseTwoStepRun()

	req, err := h.flow.WithdrawRun(h.ctx, h.sess.ID, raised.ID)
	if err != nil || req.State != store.RequestCancelled {
		t.Fatalf("withdraw = %+v, %v; want it cancelled", req, err)
	}
	runs, err := h.store.ListRuns(h.ctx, raised.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range runs {
		if st.State != store.RunSkipped || st.Summary != withdrawnSummary {
			t.Errorf("step %d = %s %q; want it skipped as withdrawn", st.Step, st.State, st.Summary)
		}
	}
	if unfinished, err := h.flow.UnfinishedRuns(h.ctx); err != nil || len(unfinished) != 0 {
		t.Errorf("unfinished = %+v, %v; want none for the laptop", unfinished, err)
	}
	if waits := h.waits(); len(waits) != 0 {
		t.Errorf("waits = %+v; want none", waits)
	}
	if _, err := h.flow.ReportRunStep(h.ctx, steps[0].ID, StepReport{State: store.RunApproved}); err == nil {
		if st, _ := h.store.ListRuns(h.ctx, raised.ID); st[0].State != store.RunSkipped {
			t.Errorf("a late approval moved the step to %s", st[0].State)
		}
	}
	_, err = h.flow.WithdrawRun(h.ctx, h.sess.ID, raised.ID)
	wantInvalid(t, err, "already cancelled")
}

func TestARunBenHasStartedDecidingCannotBeWithdrawn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	raised, steps := h.raiseTwoStepRun()
	h.approve(steps[0])

	_, err := h.flow.WithdrawRun(h.ctx, h.sess.ID, raised.ID)
	wantInvalid(t, err, "Ben decides the rest of it")
	if req := h.request(raised.ID); req.State != store.RequestOpen {
		t.Errorf("request = %s; want it still open", req.State)
	}
	if _, err := h.flow.WithdrawRun(h.ctx, h.sess.ID, "q-none"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("withdraw a run that isn't: %v; want not found", err)
	}
}
