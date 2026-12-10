package fakegh

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// AppID is the fake GitHub App's ID, and InstallationID its installation's.
const (
	AppID          = 4242
	InstallationID = 77
)

// Server is GitHub's HTTP API over the same state as the gh executable, for a
// daemon that reads PRs through a GitHub App. It serves the App endpoints,
// checking each JWT against the App's key, and with an installation token it
// answers hopper's reads: the PR status GraphQL query, a branch's pulls and
// the Actions runs and jobs. Each read is recorded in the state's Calls as
// ["http", method, path].
type Server struct {
	t    testing.TB
	fake *Fake
	srv  *httptest.Server
	key  *rsa.PrivateKey
	org  string
	// KeyPath is the App's private key, mode 0600.
	KeyPath string

	mu     sync.Mutex
	tokens []string
}

// NewServer serves fake's state as GitHub's API, with an App installed on org.
func NewServer(t testing.TB, fake *Fake, org string) *Server {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{t: t, fake: fake, key: key, org: org, KeyPath: filepath.Join(t.TempDir(), "github-app.pem")}
	block := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if err := os.WriteFile(s.KeyPath, block, 0o600); err != nil {
		t.Fatal(err)
	}
	s.srv = httptest.NewServer(s)
	t.Cleanup(s.srv.Close)
	return s
}

// URL is the API's base URL.
func (s *Server) URL() string { return s.srv.URL }

// Tokens are the installation tokens minted so far.
func (s *Server) Tokens() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.tokens...)
}

var pullsPath = regexp.MustCompile(`^/repos/([^/]+/[^/]+)/pulls$`)

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(status int, body []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if _, err := w.Write(body); err != nil {
			s.t.Logf("fakegh server: write reply: %v", err)
		}
	}
	message := func(status int, msg string) {
		data, _ := json.Marshal(map[string]string{"message": msg})
		reply(status, data)
	}
	auth := r.Header.Get("Authorization")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/orgs/"+s.org+"/installation":
		if err := s.checkJWT(auth); err != nil {
			message(http.StatusUnauthorized, err.Error())
			return
		}
		data, _ := json.Marshal(map[string]any{"id": InstallationID, "repository_selection": "all", "account": map[string]string{"login": s.org}})
		reply(http.StatusOK, data)
		return
	case r.Method == http.MethodPost && r.URL.Path == fmt.Sprintf("/app/installations/%d/access_tokens", InstallationID):
		if err := s.checkJWT(auth); err != nil {
			message(http.StatusUnauthorized, err.Error())
			return
		}
		buf := make([]byte, 16)
		if _, err := rand.Read(buf); err != nil {
			message(http.StatusInternalServerError, err.Error())
			return
		}
		tok := "ghs_fake" + base64.RawURLEncoding.EncodeToString(buf)
		s.mu.Lock()
		s.tokens = append(s.tokens, tok)
		s.mu.Unlock()
		data, _ := json.Marshal(map[string]any{"token": tok, "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
		reply(http.StatusCreated, data)
		return
	}
	tok, _ := strings.CutPrefix(auth, "token ")
	s.mu.Lock()
	known := tok != "" && slices.Contains(s.tokens, tok)
	s.mu.Unlock()
	if !known {
		message(http.StatusUnauthorized, "Bad credentials")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		message(http.StatusBadRequest, err.Error())
		return
	}
	var out []byte
	var cmdErr error
	err = locked(s.fake.Path, func() error {
		st, err := read(s.fake.Path)
		if err != nil {
			return err
		}
		st.Calls = append(st.Calls, []string{"http", r.Method, r.URL.Path})
		if st.RateLimited > 0 {
			st.RateLimited--
			cmdErr = errRateLimited
			return write(s.fake.Path, st)
		}
		out, cmdErr = s.answer(&st, r, body)
		return write(s.fake.Path, st)
	})
	var partial partialError
	switch {
	case err != nil:
		message(http.StatusInternalServerError, err.Error())
	case errors.Is(cmdErr, errRateLimited):
		message(http.StatusForbidden, "API rate limit exceeded for installation ID 77.")
	case errors.As(cmdErr, &partial):
		reply(http.StatusOK, partial.out)
	case cmdErr != nil:
		message(http.StatusNotFound, cmdErr.Error())
	default:
		reply(http.StatusOK, out)
	}
}

var errRateLimited = errors.New("rate limited")

func (s *Server) answer(st *State, r *http.Request, body []byte) ([]byte, error) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/graphql":
		var req struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, err
		}
		return graphql(st, []string{"query=" + req.Query})
	case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/actions/runs"):
		return actions(st, strings.TrimPrefix(r.URL.RequestURI(), "/"))
	case r.Method == http.MethodGet && pullsPath.MatchString(r.URL.Path):
		repo := pullsPath.FindStringSubmatch(r.URL.Path)[1]
		_, head, _ := strings.Cut(r.URL.Query().Get("head"), ":")
		pulls := []map[string]any{}
		for i := len(st.PRs) - 1; i >= 0; i-- {
			p := st.PRs[i]
			if p.Repo != repo || p.Head != head {
				continue
			}
			state, merged := "open", any(nil)
			switch p.State {
			case "MERGED":
				state, merged = "closed", cmpOrTime(p.MergedAt)
			case "CLOSED":
				state = "closed"
			}
			pulls = append(pulls, map[string]any{"number": p.Number, "html_url": p.URL(), "state": state, "merged_at": merged})
		}
		return json.Marshal(pulls)
	}
	return nil, fmt.Errorf("fakegh server: unsupported %s %s", r.Method, r.URL.Path)
}

func cmpOrTime(t time.Time) string {
	if t.IsZero() {
		t = time.Now()
	}
	return t.UTC().Format(time.RFC3339)
}

// checkJWT verifies an App JWT as GitHub does: RS256 under the App's key,
// issued by AppID, unexpired and good for at most ten minutes.
func (s *Server) checkJWT(auth string) error {
	jwt, ok := strings.CutPrefix(auth, "Bearer ")
	parts := strings.Split(jwt, ".")
	if !ok || len(parts) != 3 {
		return errors.New("a JSON web token could not be decoded")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&s.key.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
		return errors.New("the JWT's signature does not match the App's key")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return err
	}
	var c struct {
		IAT int64  `json:"iat"`
		EXP int64  `json:"exp"`
		ISS string `json:"iss"`
	}
	if err := json.Unmarshal(payload, &c); err != nil {
		return err
	}
	now := time.Now().Unix()
	if c.ISS != fmt.Sprint(AppID) || c.IAT > now || c.EXP <= now || c.EXP-c.IAT > 660 {
		return fmt.Errorf("bad JWT claims %+v", c)
	}
	return nil
}
