package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/column/hopper/internal/approve"
	"github.com/column/hopper/internal/validate"
)

type fakeRuns struct {
	calls []string
	err   error
}

func (f *fakeRuns) List(context.Context) ([]approve.RunStatus, error) {
	f.calls = append(f.calls, "list")
	return []approve.RunStatus{{ID: "r-1"}}, f.err
}

func (f *fakeRuns) Get(_ context.Context, id string) (approve.RunStatus, error) {
	f.calls = append(f.calls, "get "+id)
	return approve.RunStatus{ID: id}, f.err
}

func (f *fakeRuns) Approve(
	_ context.Context,
	id, digest string,
	stepOnly bool,
) (approve.RunStatus, error) {
	f.calls = append(f.calls, fmt.Sprintf("approve %s %s step=%t", id, digest, stepOnly))
	return approve.RunStatus{ID: id}, f.err
}

func (f *fakeRuns) Deny(_ context.Context, id, reason string) (approve.RunStatus, error) {
	f.calls = append(f.calls, "deny "+id+" "+reason)
	return approve.RunStatus{ID: id}, f.err
}

func TestRunCallsPassTheDigestAndMapRefusals(t *testing.T) {
	h := newHarness(t)
	write := map[string]string{"Origin": h.origin()}

	resp, body := h.do(call{method: "POST", path: "/api/runs/r-1/approve", body: `{"digest":"abc","step":true}`, cookie: h.cookie, header: write})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve: %d %s", resp.StatusCode, body)
	}
	resp, body = h.do(call{method: "POST", path: "/api/runs/r-1/deny", body: `{"reason":"use the read role"}`, cookie: h.cookie, header: write})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deny: %d %s", resp.StatusCode, body)
	}
	want := []string{"approve r-1 abc step=true", "deny r-1 use the read role"}
	if !slices.Equal(h.runs.calls, want) {
		t.Errorf("calls = %q, want %q", h.runs.calls, want)
	}

	tests := []struct {
		err  error
		want int
	}{
		{fmt.Errorf("wrapped: %w", approve.ErrDigestMismatch), http.StatusConflict},
		{fmt.Errorf("r-9: %w", approve.ErrNotFound), http.StatusNotFound},
		{validate.Errorf("reason is required"), http.StatusBadRequest},
	}
	for _, tt := range tests {
		h.runs.err = tt.err
		resp, body := h.do(call{method: "POST", path: "/api/runs/r-1/approve", body: `{"digest":"abc"}`, cookie: h.cookie, header: write})
		if resp.StatusCode != tt.want {
			t.Errorf("%v: status %d (%s), want %d", tt.err, resp.StatusCode, body, tt.want)
		}
	}
	h.runs.err = nil
	resp, body = h.do(call{method: "POST", path: "/api/runs/r-1/approve", body: `{"digest":"abc","yes":true}`, cookie: h.cookie, header: write})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown field: status %d (%s), want 400", resp.StatusCode, body)
	}
}
