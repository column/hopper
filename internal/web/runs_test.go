package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/column/hopper/internal/approve"
	"github.com/column/hopper/internal/tailnet"
	"github.com/column/hopper/internal/validate"
)

type fakeRuns struct {
	calls []string
	err   error

	mu     sync.Mutex
	output approve.StepOutput
}

func (f *fakeRuns) setOutput(o approve.StepOutput) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.output = o
}

func (f *fakeRuns) StepOutput(_ context.Context, id string, step int) (approve.StepOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id != "r-1" || step != 1 {
		return approve.StepOutput{}, fmt.Errorf("%s step %d: %w", id, step, approve.ErrNotFound)
	}
	return f.output, f.err
}

func (f *fakeRuns) History(_ context.Context, taskID string) ([]approve.RunStatus, error) {
	f.calls = append(f.calls, "history "+taskID)
	return []approve.RunStatus{{ID: "r-1", TaskID: taskID}}, f.err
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
	steps []int,
) (approve.RunStatus, error) {
	f.calls = append(f.calls, fmt.Sprintf("approve %s %s steps=%v", id, digest, steps))
	return approve.RunStatus{ID: id}, f.err
}

func (f *fakeRuns) Deny(_ context.Context, id, reason string) (approve.RunStatus, error) {
	f.calls = append(f.calls, "deny "+id+" "+reason)
	return approve.RunStatus{ID: id}, f.err
}

func (f *fakeRuns) Tailnet() approve.TailnetView {
	f.calls = append(f.calls, "tailnet")
	return approve.TailnetView{Home: tailnet.Main}
}

func (f *fakeRuns) ConfirmSwitch(to tailnet.Name) (approve.TailnetView, error) {
	f.calls = append(f.calls, "confirm "+string(to))
	return approve.TailnetView{}, f.err
}

func (f *fakeRuns) SetSwitchMode(mode tailnet.Mode) (approve.TailnetView, error) {
	f.calls = append(f.calls, "mode "+string(mode))
	return approve.TailnetView{Mode: mode}, f.err
}

func (f *fakeRuns) ReleaseHeld() (approve.TailnetView, error) {
	f.calls = append(f.calls, "release held")
	return approve.TailnetView{}, f.err
}

func TestTheKeyReleasesHeldReadsOnlyFromThePage(t *testing.T) {
	h := newHarness(t)
	write := map[string]string{"Origin": h.origin()}
	if resp, _ := h.do(call{method: "POST", path: "/api/tailnet/release-held", cookie: h.cookie}); resp.StatusCode == http.StatusOK {
		t.Error("held reads were released without the page's origin")
	}
	if resp, _ := h.do(call{method: "POST", path: "/api/tailnet/release-held", header: write}); resp.StatusCode == http.StatusOK {
		t.Error("held reads were released without the page's cookie")
	}
	if len(h.runs.calls) != 0 {
		t.Fatalf("calls = %q before a page request", h.runs.calls)
	}
	if resp, body := h.do(call{method: "POST", path: "/api/tailnet/release-held", cookie: h.cookie, header: write}); resp.StatusCode != http.StatusOK {
		t.Fatalf("release: %d %s", resp.StatusCode, body)
	}
	if want := []string{"release held"}; !slices.Equal(h.runs.calls, want) {
		t.Errorf("calls = %q, want %q", h.runs.calls, want)
	}
}

func TestTailnetCallsReachTheRuns(t *testing.T) {
	h := newHarness(t)
	write := map[string]string{"Origin": h.origin()}
	if resp, body := h.do(call{method: "GET", path: "/api/tailnet", cookie: h.cookie}); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"home":"column.com"`) {
		t.Errorf("tailnet: %d %s", resp.StatusCode, body)
	}
	if resp, body := h.do(call{method: "POST", path: "/api/tailnet/switch", body: `{"tailnet":"_column_pci"}`, cookie: h.cookie, header: write}); resp.StatusCode != http.StatusOK {
		t.Errorf("confirm: %d %s", resp.StatusCode, body)
	}
	if resp, body := h.do(call{method: "POST", path: "/api/tailnet/mode", body: `{"mode":"auto"}`, cookie: h.cookie, header: write}); resp.StatusCode != http.StatusOK {
		t.Errorf("mode: %d %s", resp.StatusCode, body)
	}
	if want := []string{"tailnet", "confirm _column_pci", "mode auto"}; !slices.Equal(h.runs.calls, want) {
		t.Errorf("calls = %q, want %q", h.runs.calls, want)
	}
	if resp, _ := h.do(call{method: "POST", path: "/api/tailnet/switch", body: `{"tailnet":"_column_pci"}`, cookie: h.cookie}); resp.StatusCode == http.StatusOK {
		t.Error("a switch was confirmed without the page's origin")
	}
}

func TestRunCallsPassTheDigestAndMapRefusals(t *testing.T) {
	h := newHarness(t)
	write := map[string]string{"Origin": h.origin()}

	resp, body := h.do(call{method: "POST", path: "/api/runs/r-1/approve", body: `{"digest":"abc","steps":[1,3]}`, cookie: h.cookie, header: write})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve: %d %s", resp.StatusCode, body)
	}
	resp, body = h.do(call{method: "POST", path: "/api/runs/r-1/deny", body: `{"reason":"use the read role"}`, cookie: h.cookie, header: write})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deny: %d %s", resp.StatusCode, body)
	}
	resp, body = h.do(call{method: "GET", path: "/api/tasks/t-1/runs", cookie: h.cookie})
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"task_id":"t-1"`) {
		t.Fatalf("task runs: %d %s", resp.StatusCode, body)
	}
	want := []string{"approve r-1 abc steps=[1 3]", "deny r-1 use the read role", "history t-1"}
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
		resp, body := h.do(call{method: "POST", path: "/api/runs/r-1/approve", body: `{"digest":"abc","steps":[1]}`, cookie: h.cookie, header: write})
		if resp.StatusCode != tt.want {
			t.Errorf("%v: status %d (%s), want %d", tt.err, resp.StatusCode, body, tt.want)
		}
	}
	h.runs.err = nil
	resp, body = h.do(call{method: "POST", path: "/api/runs/r-1/approve", body: `{"digest":"abc","yes":true}`, cookie: h.cookie, header: write})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown field: status %d (%s), want 400", resp.StatusCode, body)
	}
	resp, body = h.do(call{method: "POST", path: "/api/runs/r-1/approve", body: `{"digest":"abc"}`, cookie: h.cookie, header: write})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "steps is required") {
		t.Errorf("no steps: status %d (%s), want 400 saying steps is required", resp.StatusCode, body)
	}
}
