package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
)

const (
	cookieName = "hopper_up"
	launchKey  = "key"
)

// guard keeps the page's server to the page hopper up opened. The launch URL
// carries a secret made for this run; the first load trades it for an
// HttpOnly, SameSite=Strict cookie. Every request must name this server as its
// Host, which defeats DNS rebinding, and every write must come from this
// server's own Origin.
type guard struct {
	host   string
	origin string
	secret string
}

func newGuard(host string) (*guard, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("make launch secret: %w", err)
	}
	return &guard{host: host, origin: "http://" + host, secret: base64.RawURLEncoding.EncodeToString(b)}, nil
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
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    g.secret,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	slog.Info("page opened with the launch link", "user_agent", r.UserAgent())
	http.Redirect(w, r, "/", http.StatusSeeOther)
	return true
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
