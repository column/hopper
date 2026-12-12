package workflow

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
)

func (h *harness) clips() []task.Clip {
	h.t.Helper()
	clips, err := h.flow.Clips(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatalf("clips: %v", err)
	}
	return clips
}

func TestAnAgentClipsReplacesAndRemovesText(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if _, err := h.flow.SetClip(h.ctx, h.sess.ID, " Slack reply ", "\n\nfirst draft\n  indented line\n\n"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if _, err := h.flow.SetClip(h.ctx, h.sess.ID, "Email", "hi"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if _, err := h.flow.SetClip(h.ctx, h.sess.ID, "Slack reply", "second draft\n  indented line"); err != nil {
		t.Fatalf("replace: %v", err)
	}
	want := []task.Clip{{Label: "Slack reply", Text: "second draft\n  indented line"}, {Label: "Email", Text: "hi"}}
	if got := h.clips(); !slices.Equal(got, want) {
		t.Errorf("clips = %+v\nwant %+v", got, want)
	}

	events, err := h.store.ClipEvents(h.ctx, h.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.SetClip(h.ctx, h.sess.ID, "Email", "hi\n"); err != nil {
		t.Fatal(err)
	}
	again, err := h.store.ClipEvents(h.ctx, h.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != len(events) {
		t.Errorf("setting the same text appended an event: %d, then %d", len(events), len(again))
	}

	if err := h.flow.RemoveClip(h.ctx, h.sess.ID, "Slack reply"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := h.flow.RemoveTaskClip(h.ctx, h.task.ID, "Email"); err != nil {
		t.Fatalf("Ben removes: %v", err)
	}
	if got := h.clips(); len(got) != 0 {
		t.Errorf("clips after removing both = %+v", got)
	}
	if err := h.flow.RemoveClip(h.ctx, h.sess.ID, "Email"); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("removing a clip the task lacks = %v, want invalid", err)
	}
}

func TestClipRefusals(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for _, tc := range []struct{ name, label, text string }{
		{"no label", " ", "text"},
		{"two-line label", "a\nb", "text"},
		{"long label", strings.Repeat("x", ClipLabelLimit+1), "text"},
		{"no text", "Slack", " \n\n "},
		{"long text", "Slack", strings.Repeat("x", ClipTextLimit+1)},
	} {
		if _, err := h.flow.SetClip(h.ctx, h.sess.ID, tc.label, tc.text); !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("%s: err = %v, want invalid", tc.name, err)
		}
	}
	if got := h.clips(); len(got) != 0 {
		t.Errorf("clips = %+v, want none", got)
	}
}

// A clip shows in the brief's Clipboard as it is set, so a turn that only
// clips does not hold for a brief rewrite.
func TestAClipLeavesTheBriefCurrent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if _, err := h.flow.SetBrief(h.ctx, h.sess.ID, brief.Fields{Goal: "- Draft the reply", Status: "- s", Next: "Send it"}); err != nil {
		t.Fatal(err)
	}
	h.startTurn(h.sess.ID)
	if _, err := h.flow.SetClip(h.ctx, h.sess.ID, "Slack reply", "hi"); err != nil {
		t.Fatal(err)
	}
	if block := h.beforeTurnEnd(); block != "" {
		t.Errorf("before turn end after a clip: %q; want the turn let go", block)
	}
}
