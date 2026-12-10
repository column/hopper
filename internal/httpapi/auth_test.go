package httpapi

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/tailscale"
)

func TestAuthNeedsTheTokenAndTheOwnerOnAnUntaggedNode(t *testing.T) {
	tests := []struct {
		name       string
		token      string
		identity   tailscale.Identity
		whoisErr   error
		wantStatus int
		wantCode   api.ErrorCode
	}{
		{name: "no token", wantStatus: http.StatusUnauthorized, wantCode: CodeUnauthorized},
		{name: "a wrong token", token: "not-the-token", wantStatus: http.StatusUnauthorized, wantCode: CodeUnauthorized},
		{
			name: "a tagged node", token: "valid",
			identity:   tailscale.Identity{LoginName: "tagged-devices", Tags: []string{"tag:devbox"}},
			wantStatus: http.StatusForbidden, wantCode: CodeForbidden,
		},
		{
			name: "a tagged node that also names the owner", token: "valid",
			identity:   tailscale.Identity{LoginName: owner, Tags: []string{"tag:ci"}},
			wantStatus: http.StatusForbidden, wantCode: CodeForbidden,
		},
		{
			name: "another user", token: "valid",
			identity:   tailscale.Identity{LoginName: "someone@example.com"},
			wantStatus: http.StatusForbidden, wantCode: CodeForbidden,
		},
		{
			name: "a caller tailscale does not know", token: "valid",
			whoisErr:   errors.New("tailscale whois: peer not found: exit status 1"),
			wantStatus: http.StatusForbidden, wantCode: CodeForbidden,
		},
		{
			name: "the owner, whatever the case of the login", token: "valid",
			identity:   tailscale.Identity{LoginName: "Ben@Example.com"},
			wantStatus: http.StatusOK,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, Config{Owner: owner})
			h.identity, h.whoisErr = tt.identity, tt.whoisErr
			token := tt.token
			if token == "valid" {
				token = h.token
			}
			resp := h.do(http.MethodGet, "/v1/view", token, "")
			if tt.wantStatus == http.StatusOK {
				decodeResponse(t, resp, http.StatusOK, nil)
				return
			}
			var apiErr api.Error
			decodeResponse(t, resp, tt.wantStatus, &apiErr)
			if apiErr.Code != tt.wantCode {
				t.Errorf("code = %q (%s), want %q", apiErr.Code, apiErr.Message, tt.wantCode)
			}
			if tt.wantStatus == http.StatusUnauthorized {
				if got := resp.Header.Get("WWW-Authenticate"); got != "Bearer" {
					t.Errorf("WWW-Authenticate = %q, want Bearer", got)
				}
				if calls := h.whoisCalls(); len(calls) != 0 {
					t.Errorf("ran whois %v for a caller without the token", calls)
				}
			}
		})
	}
}

func TestDevModeSkipsOnlyWhois(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	h.identity = tailscale.Identity{LoginName: "someone@example.com", Tags: []string{"tag:devbox"}}

	decodeResponse(t, h.do(http.MethodGet, "/v1/view", "", ""), http.StatusUnauthorized, nil)
	decodeResponse(t, h.do(http.MethodGet, "/v1/view", h.token, ""), http.StatusOK, nil)
	if calls := h.whoisCalls(); len(calls) != 0 {
		t.Errorf("dev mode ran whois for %v", calls)
	}
}

func TestNewRefusesNoOwnerOutsideDevMode(t *testing.T) {
	if _, err := New(nil, nil, nil, Config{}); err == nil {
		t.Fatal("got a server with no owner and no dev mode")
	}
}

func TestWhoisIsCachedPerAddressForAShortTime(t *testing.T) {
	h := newHarness(t, Config{Owner: owner})

	for range 3 {
		decodeResponse(t, h.do(http.MethodGet, "/v1/view", h.token, ""), http.StatusOK, nil)
	}
	if calls := h.whoisCalls(); len(calls) != 1 || calls[0] != "127.0.0.1" {
		t.Fatalf("whois calls = %v, want one for 127.0.0.1", calls)
	}

	h.advance(whoisCacheTTL + time.Second)
	h.identity = tailscale.Identity{LoginName: "someone@example.com"}
	decodeResponse(t, h.do(http.MethodGet, "/v1/view", h.token, ""), http.StatusForbidden, nil)
	if calls := h.whoisCalls(); len(calls) != 2 {
		t.Errorf("whois calls = %v after the cache expired, want a second call", calls)
	}
}

func TestTheVersionSaysWhichBuildTheDaemonRuns(t *testing.T) {
	want := api.Build{Version: "20261210-101010", Commit: "0123456789abcdef0123456789abcdef01234567"}
	h := newHarness(t, Config{Dev: true, Build: want})
	var got api.Build
	h.getJSON("/v1/version", &got)
	if got != want {
		t.Errorf("version = %+v, want %+v", got, want)
	}
}

func TestTheDaemonServesTheLaptopBuildBesideIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hopper-darwin-arm64")
	h := newHarness(t, Config{Dev: true, LaptopBuild: path})
	if resp := h.do(http.MethodGet, "/v1/laptop-build", h.token, ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("with no build yet: status %d, want 404", resp.StatusCode)
	}
	if err := os.WriteFile(path, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	resp := h.do(http.MethodGet, "/v1/laptop-build", h.token, "")
	got, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(got) != "binary" {
		t.Errorf("status %d, body %q; want the build", resp.StatusCode, got)
	}
	if resp := h.do(http.MethodGet, "/v1/laptop-build", "", ""); resp.StatusCode == http.StatusOK {
		t.Error("served the build without a token")
	}
}
