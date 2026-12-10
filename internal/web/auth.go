package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"
)

const (
	cookieName = "hopper_up"
	launchKey  = "key"
	// The cookie outlives a restart of Chrome, so the installed hopper app,
	// which opens "/" without the launch key, stays signed in. Every load of
	// the page renews it.
	cookieMaxAge = 30 * 24 * time.Hour
)

// guard keeps the page's server to the page hopper up opened. The launch URL
// carries a secret made for this run; the first load trades it for an
// HttpOnly, SameSite=Strict cookie. hopper up keeps the secret and its port
// across restarts, so an open page reconnects with the cookie it has. Every request must name this server as its
// Host, which defeats DNS rebinding, and every write must come from this
// server's own Origin.
type guard struct {
	host   string
	origin string
	secret string
}

// NewKey makes a launch key. hopper up keeps it across restarts, so a window
// left open keeps its cookie.
func NewKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make launch key: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func newGuard(host, key string) (*guard, error) {
	if len(key) < 32 {
		return nil, fmt.Errorf("the launch key is %d characters; want at least 32", len(key))
	}
	return &guard{host: host, origin: "http://" + host, secret: key}, nil
}

func (g *guard) launchURL() string {
	return g.origin + "/?" + url.Values{launchKey: {g.secret}}.Encode()
}

func (g *guard) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != g.host {
			g.refuse(w, r, http.StatusMisdirectedRequest, "this server answers only to "+g.host)
			return
		}
		if isWrite(r.Method) && r.Header.Get("Origin") != g.origin {
			g.refuse(w, r, http.StatusForbidden, "writes must come from the hopper page")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireSession guards the API: reads and writes alike need the cookie.
func (g *guard) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !g.hasSession(r) {
			g.refuse(w, r, http.StatusUnauthorized, "open this page from `hopper up`")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (g *guard) hasSession(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	return err == nil && g.matches(c.Value)
}

func (g *guard) matches(candidate string) bool {
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(g.secret)) == 1
}

// launch trades the secret in the URL for the cookie and drops it from the
// address bar. It reports whether it wrote a response.
func (g *guard) launch(w http.ResponseWriter, r *http.Request) bool {
	key := r.URL.Query().Get(launchKey)
	if key == "" {
		return false
	}
	if !g.matches(key) {
		g.refuse(w, r, http.StatusForbidden, "this launch link is from another run of hopper up")
		return true
	}
	g.setCookie(w)
	slog.Info("page opened with the launch link", "user_agent", r.UserAgent())
	http.Redirect(w, r, "/", http.StatusSeeOther)
	return true
}

func (g *guard) setCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    g.secret,
		Path:     "/",
		MaxAge:   int(cookieMaxAge.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

func (g *guard) refuse(
	w http.ResponseWriter,
	r *http.Request,
	status int,
	message string,
) {
	slog.Warn("refused page request", "method", r.Method, "path", r.URL.Path, "host", r.Host, "origin", r.Header.Get("Origin"), "status", status)
	writeError(w, status, codeRefused, message)
}

func isWrite(method string) bool {
	return method != http.MethodGet && method != http.MethodHead
}
