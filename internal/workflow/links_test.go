package workflow

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
)

func (h *harness) links() []task.Link {
	h.t.Helper()
	tk, err := h.store.GetTask(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	links, err := h.flow.Links(h.ctx, *tk)
	if err != nil {
		h.t.Fatalf("links: %v", err)
	}
	return links
}

func (h *harness) linkEvents() int {
	h.t.Helper()
	events, err := h.store.LinkEvents(h.ctx, h.task.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	return len(events)
}

func TestAnAgentAddsRelabelsAndRemovesALink(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if _, err := h.flow.SetLink(h.ctx, h.sess.ID, " http://localhost:3000/app ", ""); err != nil {
		t.Fatalf("set: %v", err)
	}
	if _, err := h.flow.SetLink(h.ctx, h.sess.ID, "https://claude.ai/public/artifacts/abc", "Design"); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, err := h.flow.SetLink(h.ctx, h.sess.ID, "http://localhost:3000/app", "Dev server")
	if err != nil || got.Text != "Dev server" {
		t.Fatalf("relabel = %+v, %v", got, err)
	}
	want := []task.Link{
		{URL: "http://localhost:3000/app", Text: "Dev server", Source: "agent", BoxPort: 3000},
		{URL: "https://claude.ai/public/artifacts/abc", Text: "Design", Source: "agent"},
	}
	if links := h.links(); !slices.Equal(links, want) {
		t.Errorf("links = %+v\nwant %+v", links, want)
	}

	before := h.linkEvents()
	if _, err := h.flow.SetLink(h.ctx, h.sess.ID, "http://localhost:3000/app", "Dev server"); err != nil {
		t.Fatal(err)
	}
	if after := h.linkEvents(); after != before {
		t.Errorf("setting a link as it is recorded %d events", after-before)
	}

	if err := h.flow.RemoveLink(h.ctx, h.sess.ID, "http://localhost:3000/app"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	wantInvalid(t, h.flow.RemoveLink(h.ctx, h.sess.ID, "http://localhost:3000/app"), "has no link http://localhost:3000/app")
	if links := h.links(); len(links) != 1 || links[0].Text != "Design" {
		t.Errorf("links after the remove = %+v", links)
	}
}

func TestLinkRefusals(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.flow.httpPort = 7467
	h.flow.lookupIP = func(_ context.Context, host string) ([]net.IPAddr, error) {
		switch host {
		case "devbox.tail.ts.net", "100.64.0.7":
			return []net.IPAddr{{IP: net.ParseIP("100.64.0.7")}}, nil
		case "example.com":
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	h.flow.localAddrs = func() ([]net.Addr, error) {
		return []net.Addr{&net.IPNet{IP: net.ParseIP("100.64.0.7"), Mask: net.CIDRMask(32, 32)}}, nil
	}
	tests := []struct {
		url, label, want string
	}{
		{"", "", "url is required"},
		{"ftp://example.com/x", "", "is not an http or https URL"},
		{"javascript:alert(1)", "", "is not an http or https URL"},
		{"https:///path", "", "has no host"},
		{"https://ben:secret@example.com/", "", "carries a user or password"},
		{"http://127.0.0.1:7467/v1/view", "", "is hopper's own port"},
		{"http://localhost:7467/", "", "is hopper's own port"},
		{"http://devbox.tail.ts.net:7467/v1/view", "", "is hopper's own port"},
		{"http://100.64.0.7:7467/", "", "is hopper's own port"},
		{"https://example.com/" + strings.Repeat("x", linkURLLimit), "", "the limit is 2000"},
		{"https://example.com/", strings.Repeat("x", LinkLabelLimit+1), "the limit is 60"},
		{"https://example.com/", "two\nlines", "the label is one line"},
	}
	for _, tt := range tests {
		_, err := h.flow.SetLink(h.ctx, h.sess.ID, tt.url, tt.label)
		wantInvalid(t, err, tt.want)
	}
	if _, err := h.flow.SetLink(h.ctx, h.sess.ID, "https://example.com:7467/", ""); err != nil {
		t.Errorf("port 7467 on another host is not hopper's: %v", err)
	}
	if n := h.linkEvents(); n != 1 {
		t.Errorf("%d link events, want only the allowed one", n)
	}
}

func TestThePRLeadsTheLinksWithoutTheAgentAddingIt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// In landing, a PR link is not adopted as the task's PR.
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.Stage = store.StageLanding
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	pr := "https://github.com/column/hopper/pull/42"
	if _, err := h.flow.SetLink(h.ctx, h.sess.ID, pr, "my PR"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.SetLink(h.ctx, h.sess.ID, "https://example.com/dash", ""); err != nil {
		t.Fatal(err)
	}
	if links := h.links(); len(links) != 2 || links[0].Text != "my PR" {
		t.Fatalf("before the task has a PR: %+v", links)
	}
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.PRURL = pr
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	want := []task.Link{
		{URL: pr, Text: "PR #42", Source: "pr"},
		{URL: "https://example.com/dash", Text: "example.com/dash", Source: "agent"},
	}
	if links := h.links(); !slices.Equal(links, want) {
		t.Errorf("links = %+v\nwant %+v", links, want)
	}
}

func TestAnEndedSessionCannotLink(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if _, err := h.store.UpdateSession(h.ctx, h.sess.ID, store.EventSessionEnded, func(s *store.Session) error {
		s.EndedAt = h.flow.now()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.SetLink(h.ctx, h.sess.ID, "https://example.com/", ""); err == nil {
		t.Error("an ended session linked")
	}
}

func TestOnlyALinkedPortOfAnOpenTaskIsReachable(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.flow.httpPort = 7467
	wantInvalid(t, h.flow.CheckBoxPort(h.ctx, h.task.ID, 3000), "has no link to box:3000")
	if _, err := h.flow.SetLink(h.ctx, h.sess.ID, "http://localhost:3000/app", "Dev server"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.flow.SetLink(h.ctx, h.sess.ID, "https://example.com:4000/", ""); err != nil {
		t.Fatal(err)
	}
	if err := h.flow.CheckBoxPort(h.ctx, h.task.ID, 3000); err != nil {
		t.Errorf("the linked port: %v", err)
	}
	wantInvalid(t, h.flow.CheckBoxPort(h.ctx, h.task.ID, 4000), "has no link to box:4000")
	wantInvalid(t, h.flow.CheckBoxPort(h.ctx, h.task.ID, 7467), "hopper's own")
	wantInvalid(t, h.flow.CheckBoxPort(h.ctx, h.task.ID, 0), "is not a TCP port")
	if err := h.flow.CheckBoxPort(h.ctx, "t-nope", 3000); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown task: %v, want not found", err)
	}

	if err := h.flow.RemoveLink(h.ctx, h.sess.ID, "http://localhost:3000/app"); err != nil {
		t.Fatal(err)
	}
	wantInvalid(t, h.flow.CheckBoxPort(h.ctx, h.task.ID, 3000), "has no link to box:3000")

	if _, err := h.flow.SetLink(h.ctx, h.sess.ID, "http://127.0.0.1:3000/", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.UpdateTask(h.ctx, h.task.ID, func(t *store.Task) error {
		t.Stage = store.StageClosed
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantInvalid(t, h.flow.CheckBoxPort(h.ctx, h.task.ID, 3000), "is closed")
}
