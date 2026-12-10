package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/column/hopper/internal/client"
)

type fakeBoxes struct {
	mu     sync.Mutex
	opened []string
	err    error
}

func (f *fakeBoxes) Open(_ context.Context, taskID string, port int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, fmt.Sprintf("%s:%d", taskID, port))
	if f.err != nil {
		return 0, f.err
	}
	return port + 10000, nil
}

func TestOpeningABoxLinkSendsTheBrowserToItsLaptopPort(t *testing.T) {
	h := newHarness(t)
	open := func(link string) string { return "/api/tasks/t-1/open?" + url.Values{"url": {link}}.Encode() }
	tests := map[string]string{
		"http://localhost:3000/app?x=1#top": "http://localhost:13000/app?x=1#top",
		"http://127.0.0.1:5173/":            "http://localhost:15173/",
		"http://0.0.0.0:8080":               "http://localhost:18080",
		"http://[::1]:4000/x":               "http://localhost:14000/x",
		"http://app.localhost:3000/":        "http://app.localhost:13000/",
		"https://localhost/":                "https://localhost:10443/",
	}
	for link, want := range tests {
		resp, body := h.do(call{method: "GET", path: open(link), cookie: h.cookie})
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != want {
			t.Errorf("%s: %d %q %s, want a redirect to %s", link, resp.StatusCode, resp.Header.Get("Location"), body, want)
		}
	}
	if want := []string{"t-1:3000", "t-1:5173", "t-1:8080", "t-1:4000", "t-1:443", "t-1:3000"}; !sameItems(h.boxes.opened, want) {
		t.Errorf("opened %q, want %q", h.boxes.opened, want)
	}

	if resp, _ := h.do(call{method: "GET", path: open("http://localhost:3000/")}); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("without the page's cookie: %d, want 401", resp.StatusCode)
	}
	resp, body := h.do(call{method: "GET", path: open("https://example.com/"), cookie: h.cookie})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "not a localhost link") {
		t.Errorf("a link off the box: %d %s", resp.StatusCode, body)
	}
	h.boxes.err = errors.New("nothing answers on box:3000")
	resp, body = h.do(call{method: "GET", path: open("http://localhost:3000/"), cookie: h.cookie})
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, "could not open box:3000: nothing answers") {
		t.Errorf("a refused forward: %d %s", resp.StatusCode, body)
	}
}

func sameItems(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// TestOpeningCritFramesTheBoxsReviewOnALaptopPort: the daemon starts crit
// on the box's loopback, and the page gets a localhost URL forwarded to it,
// never the page's own 127.0.0.1 origin.
func TestOpeningCritFramesTheBoxsReviewOnALaptopPort(t *testing.T) {
	h := newHarness(t)
	write := map[string]string{"Origin": h.origin()}
	h.reply = client.Reply{Status: http.StatusOK, Body: []byte(`{"port":41000,"session":"s1","card":"r-1"}`)}
	resp, body := h.do(call{method: "POST", path: "/api/tasks/t-1/crit", cookie: h.cookie, header: write})
	if resp.StatusCode != http.StatusOK || body != `{"card":"r-1","url":"http://localhost:51000/"}`+"\n" {
		t.Errorf("open crit: %d %s", resp.StatusCode, body)
	}
	if !slices.Equal(h.boxes.opened, []string{"t-1:41000"}) || h.calls[0] != (relayCall{"POST", "/v1/tasks/t-1/crit", ""}) {
		t.Errorf("opened %q after %+v", h.boxes.opened, h.calls)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-src http://localhost:*;") {
		t.Errorf("the page cannot frame crit: %q", csp)
	}

	if resp, _ := h.do(call{method: "POST", path: "/api/tasks/t-1/crit", header: write}); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("without the page's cookie: %d, want 401", resp.StatusCode)
	}
	h.reply = client.Reply{Status: http.StatusServiceUnavailable, Body: []byte(`{"code":"crit_not_installed","message":"crit is not installed on the box"}`)}
	resp, body = h.do(call{method: "POST", path: "/api/tasks/t-1/crit", cookie: h.cookie, header: write})
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "not installed") {
		t.Errorf("no crit on the box: %d %s", resp.StatusCode, body)
	}
	h.reply = client.Reply{Status: http.StatusOK, Body: []byte(`{"port":41000,"card":"r-1"}`)}
	h.boxes.err = errors.New("the tunnel refused")
	resp, body = h.do(call{method: "POST", path: "/api/tasks/t-1/crit", cookie: h.cookie, header: write})
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, "could not forward crit's box:41000: the tunnel refused") {
		t.Errorf("a refused forward: %d %s", resp.StatusCode, body)
	}
}
