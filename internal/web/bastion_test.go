package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/column/hopper/internal/site"
)

type fakeBastion struct {
	calls []string
	busy  bool
}

func (f *fakeBastion) Status() site.BastionStatus {
	return site.BastionStatus{State: site.BastionDown, Queued: len(f.calls)}
}

func (f *fakeBastion) Start() error { return f.call("start") }

func (f *fakeBastion) Stop() error { return f.call("stop") }

func (f *fakeBastion) Decline() { f.calls = append(f.calls, "decline") }

func (f *fakeBastion) EnterPIN(pin string) error { return f.call("pin " + pin) }

func (f *fakeBastion) call(name string) error {
	f.calls = append(f.calls, name)
	if f.busy {
		return fmt.Errorf("%w: it is starting", site.ErrBastionBusy)
	}
	return nil
}

func TestBastionCallsNeedThePageAndReturnTheStatus(t *testing.T) {
	h := newHarness(t)
	write := map[string]string{"Origin": h.origin()}

	for _, path := range []string{"/api/bastion/start", "/api/bastion/decline", "/api/bastion/stop"} {
		resp, body := h.do(call{method: "POST", path: path, cookie: h.cookie, header: write})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, body)
		}
	}
	if want := []string{"start", "decline", "stop"}; !slices.Equal(h.bastion.calls, want) {
		t.Errorf("calls = %q, want %q", h.bastion.calls, want)
	}
	resp, body := h.do(call{method: "GET", path: "/api/bastion", cookie: h.cookie})
	var st site.BastionStatus
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &st) != nil || st.State != site.BastionDown || st.Queued != 3 {
		t.Errorf("status: %d %s", resp.StatusCode, body)
	}

	if resp, _ := h.do(call{method: "POST", path: "/api/bastion/start", cookie: h.cookie}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("start from another origin: %d, want 403", resp.StatusCode)
	}
	if resp, _ := h.do(call{method: "POST", path: "/api/bastion/start", header: write}); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("start with no session: %d, want 401", resp.StatusCode)
	}
	h.bastion.busy = true
	if resp, body := h.do(call{method: "POST", path: "/api/bastion/start", cookie: h.cookie, header: write}); resp.StatusCode != http.StatusConflict {
		t.Errorf("start while starting: %d %s, want 409", resp.StatusCode, body)
	}
}
