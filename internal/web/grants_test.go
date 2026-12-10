package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/approve"
)

func (f *fakeRuns) Grants(context.Context) (approve.GrantsView, error) {
	f.calls = append(f.calls, "grants")
	return approve.GrantsView{Live: []approve.GrantStatus{{Grant: approve.Grant{ID: "grant-1"}, Words: "kubectl rollout"}}}, f.err
}

func (f *fakeRuns) ApproveGrant(
	_ context.Context,
	requestID, digest, duration string,
	maxRuns int,
) (approve.GrantStatus, error) {
	f.calls = append(f.calls, fmt.Sprintf("approve grant %s %s %s %d", requestID, digest, duration, maxRuns))
	return approve.GrantStatus{}, f.err
}

func (f *fakeRuns) DenyGrant(_ context.Context, requestID, reason string) error {
	f.calls = append(f.calls, "deny grant "+requestID+" "+reason)
	return f.err
}

func (f *fakeRuns) RevokeGrant(_ context.Context, id string) (approve.GrantStatus, error) {
	f.calls = append(f.calls, "revoke "+id)
	return approve.GrantStatus{}, f.err
}

func TestGrantCallsReachTheRuns(t *testing.T) {
	h := newHarness(t)
	write := map[string]string{"Origin": h.origin()}
	if resp, body := h.do(call{method: "GET", path: "/api/grants", cookie: h.cookie}); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"id":"grant-1"`) {
		t.Errorf("grants: %d %s", resp.StatusCode, body)
	}
	calls := []call{
		{method: "POST", path: "/api/grants/requests/r-1/approve", body: `{"digest":"abc","duration":"10m","max_runs":5}`},
		{method: "POST", path: "/api/grants/requests/r-2/deny", body: `{"reason":"too wide"}`},
		{method: "POST", path: "/api/grants/grant-1/revoke"},
	}
	for _, c := range calls {
		c.cookie, c.header = h.cookie, write
		if resp, body := h.do(c); resp.StatusCode != http.StatusOK {
			t.Errorf("%s: %d %s", c.path, resp.StatusCode, body)
		}
	}
	want := []string{"grants", "approve grant r-1 abc 10m 5", "deny grant r-2 too wide", "revoke grant-1"}
	if !slices.Equal(h.runs.calls, want) {
		t.Errorf("calls = %q, want %q", h.runs.calls, want)
	}
	if resp, _ := h.do(call{method: "POST", path: "/api/grants/grant-1/revoke", cookie: h.cookie}); resp.StatusCode == http.StatusOK {
		t.Error("a grant was revoked without the page's origin")
	}
}
