package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/tailscale"
)

const whoisCacheTTL = time.Minute

type whoisFunc func(ctx context.Context, addr string) (tailscale.Identity, error)

type auth struct {
	store *store.Store
	dev   bool
	owner string
	whois whoisFunc
	now   func() time.Time

	mu    sync.Mutex
	cache map[string]cachedIdentity
}

type cachedIdentity struct {
	identity tailscale.Identity
	at       time.Time
}

func newAuth(
	st *store.Store,
	cfg Config,
	whois whoisFunc,
) *auth {
	return &auth{
		store: st,
		dev:   cfg.Dev,
		owner: cfg.Owner,
		whois: whois,
		now:   time.Now,
		cache: map[string]cachedIdentity{},
	}
}

func (a *auth) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.check(r); err != nil {
			slog.Warn("refused http request", "remote", r.RemoteAddr, "method", r.Method, "path", r.URL.Path, "err", err)
			writeError(w, err)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// check asks for the token before the tailnet identity, so only a token
// holder ever makes the daemon run tailscale.
func (a *auth) check(r *http.Request) error {
	token, ok := bearerToken(r)
	if !ok {
		return denied(CodeUnauthorized, "send the token from `hopper pair` as a bearer token")
	}
	matches, err := a.store.PairingTokenMatches(r.Context(), token)
	if err != nil {
		return fmt.Errorf("check pairing token: %w", err)
	}
	if !matches {
		return denied(CodeUnauthorized, "the token is not the current pairing token; run `hopper pair` on the daemon's machine")
	}
	if a.dev {
		return nil
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return fmt.Errorf("parse remote address %q: %w", r.RemoteAddr, err)
	}
	identity, err := a.identify(r.Context(), host)
	if err != nil {
		slog.Warn("tailscale whois failed", "remote", host, "err", err)
		return denied(CodeForbidden, "the caller could not be identified on the tailnet")
	}
	if identity.Tagged() {
		return denied(CodeForbidden, "calls from tagged nodes are refused (%s)", strings.Join(identity.Tags, ", "))
	}
	if !strings.EqualFold(identity.LoginName, a.owner) {
		return denied(CodeForbidden, "%s is not this daemon's owner", identity.LoginName)
	}
	return nil
}

func (a *auth) stillPaired(ctx context.Context, token string) error {
	matches, err := a.store.PairingTokenMatches(ctx, token)
	if err != nil {
		return fmt.Errorf("check pairing token: %w", err)
	}
	if !matches {
		return errors.New("the pairing token was revoked")
	}
	return nil
}

func (a *auth) identify(ctx context.Context, ip string) (tailscale.Identity, error) {
	a.mu.Lock()
	cached, ok := a.cache[ip]
	a.mu.Unlock()
	if ok && a.now().Sub(cached.at) < whoisCacheTTL {
		return cached.identity, nil
	}
	identity, err := a.whois(ctx, ip)
	if err != nil {
		return tailscale.Identity{}, err
	}
	a.mu.Lock()
	a.cache[ip] = cachedIdentity{identity: identity, at: a.now()}
	a.mu.Unlock()
	return identity, nil
}

func bearerToken(r *http.Request) (string, bool) {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}

func denied(
	code api.ErrorCode,
	format string,
	args ...any,
) *api.Error {
	return &api.Error{Code: code, Message: fmt.Sprintf(format, args...)}
}
