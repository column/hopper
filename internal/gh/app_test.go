package gh

import (
	"context"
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
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	testKeyOnce sync.Once
	testKey     *rsa.PrivateKey
)

func appKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	testKeyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		testKey = k
	})
	return testKey
}

// fakeGitHub is GitHub's App endpoints and a few reads, for one App on one
// org. It checks each JWT against the App's public key.
type fakeGitHub struct {
	t   *testing.T
	key *rsa.PublicKey
	now func() time.Time

	mu       sync.Mutex
	minted   []string
	revoked  map[string]bool
	requests []string
	// bodies are the request bodies, by path.
	bodies map[string]string
	// selection is the installation's repository_selection.
	selection string
	reachable []string
	// status, when set, answers the reads with that status and message.
	status  int
	message string
}

func newFakeGitHub(t *testing.T, now func() time.Time) (*fakeGitHub, *App) {
	t.Helper()
	f := &fakeGitHub{t: t, key: &appKey(t).PublicKey, now: now, revoked: map[string]bool{}, bodies: map[string]string{}, selection: "all"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	app := NewApp(7, "column", appKey(t))
	app.BaseURL = srv.URL
	app.Now = now
	return f, app
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.Method+" "+r.URL.RequestURI())
	body, _ := io.ReadAll(r.Body)
	f.bodies[r.URL.Path] = string(body)
	auth := r.Header.Get("Authorization")
	reply := func(status int, v any) {
		w.WriteHeader(status)
		if err := json.NewEncoder(w).Encode(v); err != nil {
			f.t.Errorf("write reply: %v", err)
		}
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/orgs/column/installation":
		if err := f.checkJWT(auth); err != nil {
			reply(http.StatusUnauthorized, map[string]string{"message": err.Error()})
			return
		}
		reply(http.StatusOK, map[string]any{"id": 42, "repository_selection": f.selection, "account": map[string]string{"login": "column"}})
	case r.Method == http.MethodPost && r.URL.Path == "/app/installations/42/access_tokens":
		if err := f.checkJWT(auth); err != nil {
			reply(http.StatusUnauthorized, map[string]string{"message": err.Error()})
			return
		}
		tok := fmt.Sprintf("ghs_test%d", len(f.minted)+1)
		f.minted = append(f.minted, tok)
		reply(http.StatusCreated, map[string]any{"token": tok, "expires_at": f.now().Add(time.Hour).UTC().Format(time.RFC3339)})
	default:
		tok, ok := strings.CutPrefix(auth, "token ")
		if !ok || !strings.HasPrefix(tok, "ghs_test") || f.revoked[tok] {
			reply(http.StatusUnauthorized, map[string]string{"message": "Bad credentials"})
			return
		}
		if f.status != 0 {
			reply(f.status, map[string]string{"message": f.message})
			return
		}
		switch {
		case r.URL.Path == "/graphql":
			reply(http.StatusOK, map[string]any{"data": map[string]any{"viewer": nil}})
		case r.URL.Path == "/repos/column/hopper/pulls":
			reply(http.StatusOK, []map[string]any{
				{"number": 3, "html_url": "https://github.com/column/hopper/pull/3", "state": "open", "merged_at": nil},
				{"number": 2, "html_url": "https://github.com/column/hopper/pull/2", "state": "closed", "merged_at": "2026-12-01T00:00:00Z"},
				{"number": 1, "html_url": "https://github.com/column/hopper/pull/1", "state": "closed", "merged_at": nil},
			})
		case r.URL.Path == "/installation/repositories":
			var repos []map[string]string
			for _, name := range f.reachable {
				repos = append(repos, map[string]string{"full_name": name})
			}
			reply(http.StatusOK, map[string]any{"total_count": len(repos), "repositories": repos})
		default:
			reply(http.StatusOK, map[string]any{"path": r.URL.Path})
		}
	}
}

// checkJWT verifies a Bearer JWT as GitHub does: RS256 under the App's key,
// issued by app 7, unexpired and good for at most 10 minutes.
func (f *fakeGitHub) checkJWT(auth string) error {
	jwt, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok {
		return errors.New("not a JWT")
	}
	claims, err := verifyJWT(f.key, jwt)
	if err != nil {
		return err
	}
	now := f.now().Unix()
	if claims.ISS != "7" || claims.IAT > now || claims.EXP <= now || claims.EXP-claims.IAT > 600+60 {
		return fmt.Errorf("bad claims %+v", claims)
	}
	return nil
}

type jwtClaims struct {
	IAT int64  `json:"iat"`
	EXP int64  `json:"exp"`
	ISS string `json:"iss"`
}

func verifyJWT(key *rsa.PublicKey, jwt string) (jwtClaims, error) {
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		return jwtClaims{}, errors.New("not three parts")
	}
	header, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || string(header) != `{"alg":"RS256","typ":"JWT"}` {
		return jwtClaims{}, fmt.Errorf("header %q: %v", header, err)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return jwtClaims{}, err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig); err != nil {
		return jwtClaims{}, fmt.Errorf("signature: %w", err)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return jwtClaims{}, err
	}
	var c jwtClaims
	if err := json.Unmarshal(payload, &c); err != nil {
		return jwtClaims{}, err
	}
	return c, nil
}

func (f *fakeGitHub) mints() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.minted)
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newClock() *clock { return &clock{t: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)} }

func TestJWTClaimsAndSignature(t *testing.T) {
	c := newClock()
	app := NewApp(6145536, "column", appKey(t))
	app.Now = c.now
	jwt, err := app.JWT()
	if err != nil {
		t.Fatal(err)
	}
	claims, err := verifyJWT(&appKey(t).PublicKey, jwt)
	if err != nil {
		t.Fatal(err)
	}
	now := c.now().Unix()
	want := jwtClaims{IAT: now - 60, EXP: now + 540, ISS: "6145536"}
	if claims != want {
		t.Errorf("claims = %+v, want %+v", claims, want)
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifyJWT(&other.PublicKey, jwt); err == nil {
		t.Error("the JWT verifies under another key")
	}
}

func TestTokenIsCachedUntilFiveMinutesBeforeExpiry(t *testing.T) {
	c := newClock()
	f, app := newFakeGitHub(t, c.now)
	ctx := context.Background()
	first, err := app.Token(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c.advance(54 * time.Minute)
	again, err := app.Token(ctx)
	if err != nil || again != first || f.mints() != 1 {
		t.Fatalf("at 54m: %q (%v), %d mints; want the cached %q", again, err, f.mints(), first)
	}
	c.advance(time.Minute + time.Second)
	fresh, err := app.Token(ctx)
	if err != nil || fresh == first || f.mints() != 2 {
		t.Fatalf("at 55m1s: %q (%v), %d mints; want a new token", fresh, err, f.mints())
	}
	if f.requests[0] != "GET /orgs/column/installation" || f.requests[1] != "POST /app/installations/42/access_tokens" {
		t.Errorf("requests = %q", f.requests)
	}
}

func TestA401MintsAgainOnce(t *testing.T) {
	c := newClock()
	f, app := newFakeGitHub(t, c.now)
	ctx := context.Background()
	first, err := app.Token(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.revoked[first] = true
	f.mu.Unlock()
	out, err := app.Do(ctx, http.MethodGet, "/repos/column/hopper", nil)
	if err != nil || !strings.Contains(string(out), "/repos/column/hopper") || f.mints() != 2 {
		t.Fatalf("after a revoked token: %s, %v, %d mints", out, err, f.mints())
	}

	// Every token now fails: one retry, then the 401 is the answer.
	f.mu.Lock()
	for i := range 10 {
		f.revoked[fmt.Sprintf("ghs_test%d", i)] = true
	}
	f.mu.Unlock()
	_, err = app.Do(ctx, http.MethodGet, "/repos/column/hopper", nil)
	if !errors.Is(err, ErrUnauthorized) || f.mints() != 3 {
		t.Fatalf("with every token refused: %v, %d mints; want one retry then ErrUnauthorized", err, f.mints())
	}
}

func TestReaderAnswersHoppersReads(t *testing.T) {
	c := newClock()
	f, app := newFakeGitHub(t, c.now)
	r := AppReader{App: app}
	ctx := context.Background()

	out, err := r.Run(ctx, "", "api", "graphql", "-f", "query=query($id: ID!) { node(id: $id) { id } }", "-f", "id=R_1")
	if err != nil || !strings.Contains(string(out), `"data"`) {
		t.Fatalf("graphql: %s, %v", out, err)
	}
	var sent struct {
		Query     string            `json:"query"`
		Variables map[string]string `json:"variables"`
	}
	if err := json.Unmarshal([]byte(f.bodies["/graphql"]), &sent); err != nil || sent.Variables["id"] != "R_1" || !strings.HasPrefix(sent.Query, "query(") {
		t.Errorf("graphql request = %s (%v)", f.bodies["/graphql"], err)
	}

	out, err = r.Run(ctx, "", "api", "repos/column/hopper/actions/runs?head_sha=abc&per_page=100&page=1")
	if err != nil || !strings.Contains(string(out), "/repos/column/hopper/actions/runs") {
		t.Fatalf("rest: %s, %v", out, err)
	}

	out, err = r.Run(ctx, "", "pr", "list", "--repo", "column/hopper", "--head", "b", "--state", "all", "--json", "number,url,state", "--limit", "20")
	if err != nil {
		t.Fatal(err)
	}
	if want := `[{"number":3,"url":"https://github.com/column/hopper/pull/3","state":"OPEN"},` +
		`{"number":2,"url":"https://github.com/column/hopper/pull/2","state":"MERGED"},` +
		`{"number":1,"url":"https://github.com/column/hopper/pull/1","state":"CLOSED"}]`; string(out) != want {
		t.Errorf("pr list = %s, want %s", out, want)
	}
	if last := f.requests[len(f.requests)-1]; last != "GET /repos/column/hopper/pulls?head=column%3Ab&per_page=20&state=all" {
		t.Errorf("pr list request = %s", last)
	}

	for _, args := range [][]string{
		{"pr", "merge", "https://github.com/column/hopper/pull/3", "--squash"},
		{"pr", "edit", "https://github.com/column/hopper/pull/3", "--add-reviewer", "alice"},
		{"pr", "create", "--title", "x"},
		{"api", "graphql", "-f", "query=mutation { addComment(input: {}) { clientMutationId } }"},
		{"api", "-X", "POST", "repos/column/hopper/issues"},
		{"api", "repos/column/hopper/issues", "-f", "title=x"},
		{"pr", "list", "--repo", "column/hopper", "--head", "b", "--state", "open", "--json", "number,url,state", "--limit", "20"},
	} {
		before := len(f.requests)
		if _, err := r.Run(ctx, "", args...); err == nil || len(f.requests) != before {
			t.Errorf("gh %q: err %v, %d requests made; want refused without a call", args, err, len(f.requests)-before)
		}
	}
}

func TestReaderErrorsReadAsGhsAndHoldNoToken(t *testing.T) {
	c := newClock()
	f, app := newFakeGitHub(t, c.now)
	r := AppReader{App: app}
	f.status, f.message = http.StatusForbidden, "API rate limit exceeded for installation ID 42."
	_, err := r.Run(context.Background(), "", "api", "graphql", "-f", "query=query { viewer { login } }")
	var ghErr *Error
	if !errors.Is(err, ErrRateLimit) || !errors.As(err, &ghErr) || ghErr.Stdout != nil {
		t.Fatalf("rate limit: %#v", err)
	}
	f.status, f.message = http.StatusNotFound, "Not Found"
	_, err = r.Run(context.Background(), "", "api", "repos/column/nope/actions/runs?head_sha=x")
	if err == nil || errors.Is(err, ErrRateLimit) || !strings.Contains(err.Error(), "Not Found (HTTP 404)") {
		t.Fatalf("not found: %v", err)
	}
	for _, tok := range f.minted {
		if strings.Contains(err.Error(), tok) {
			t.Errorf("error %q holds the token", err)
		}
	}
}

func TestCovers(t *testing.T) {
	c := newClock()
	f, app := newFakeGitHub(t, c.now)
	ctx := context.Background()
	detail, err := app.Covers(ctx, []string{"column/column", "column/hopper"})
	if err != nil || !strings.Contains(detail, "installation 42 on column (all repos)") {
		t.Errorf("all repos: %q, %v", detail, err)
	}
	if _, err := app.Covers(ctx, []string{"column/hopper", "other/x"}); err == nil || !strings.Contains(err.Error(), "does not reach other/x") {
		t.Errorf("a repo in another org: %v", err)
	}
	f.mu.Lock()
	f.selection, f.reachable = "selected", []string{"column/hopper"}
	f.mu.Unlock()
	if _, err := app.Covers(ctx, []string{"column/hopper", "column/column"}); err == nil || !strings.HasSuffix(err.Error(), "does not reach column/column") {
		t.Errorf("a repo outside the selection: %v", err)
	}
	if detail, err := app.Covers(ctx, []string{"column/hopper"}); err != nil {
		t.Errorf("a selected repo: %q, %v", detail, err)
	}
	for _, tok := range f.minted {
		if strings.Contains(detail, tok) {
			t.Errorf("detail %q holds the token", detail)
		}
	}
}

func TestReadAppKey(t *testing.T) {
	dir := t.TempDir()
	key := appKey(t)
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for name, block := range map[string]*pem.Block{
		"pkcs1.pem": {Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)},
		"pkcs8.pem": {Type: "PRIVATE KEY", Bytes: pkcs8},
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := ReadAppKey(path)
		if err != nil || !got.Equal(key) {
			t.Errorf("%s: %v", name, err)
		}
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadAppKey(path); err == nil || !strings.Contains(err.Error(), "mode 0640; it must be 0600") {
			t.Errorf("%s at 0640: %v", name, err)
		}
	}
	if _, err := ReadAppKey(filepath.Join(dir, "missing.pem")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing: %v", err)
	}
}

func TestQueryOnly(t *testing.T) {
	for _, doc := range []string{
		"query { viewer { login } }",
		"{ viewer { login } }",
		"\ufeff  # hopper's\n,,query($id: ID!) { node(id: $id) { id } }",
		"query {\n  p0: repository(owner: \"column\", name: \"hopper\") { pullRequest(number: 1) { ...prFields } }\n}\nfragment prFields on PullRequest { number }",
		`query { p0: repository(owner: "column", name: "subscription-service") { id } p1: repository(owner: "column", name: "mutation-testing") { id } }`,
		`query { a(s: "say \"mutation\" # not a comment") { id } b(s: """block "" mutation""") { id } }`,
	} {
		if err := queryOnly(doc); err != nil {
			t.Errorf("%q: %v", doc, err)
		}
	}
	for _, doc := range []string{
		"",
		"# only a comment",
		"mutation { addComment(input: {}) { clientMutationId } }",
		"\ufeffmutation { x }",
		"# query\nmutation { x }",
		",,, mutation { x }",
		"subscription { x }",
		"query { viewer { login } } mutation { x }",
		"query { a } mutation{x}",
		"fragment f on PullRequest { number }",
		"Mutation { x }",
		`query { a(s: "unterminated) } mutation { x }`,
		`query { a(s: """open) } mutation { x }`,
		`query { a(s: "x") } "y" mutation { x }`,
	} {
		if err := queryOnly(doc); err == nil {
			t.Errorf("%q is taken for a read", doc)
		}
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	followed := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed = true
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	app := NewApp(7, "column", appKey(t))
	app.BaseURL = srv.URL
	_, err := app.Installation(context.Background())
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.Status != http.StatusFound || followed {
		t.Errorf("redirect: %v, followed %v; want a 302 error, not followed", err, followed)
	}
}

func TestReadAppKeyRefusesWhatIsNotAFile(t *testing.T) {
	if _, err := ReadAppKey(t.TempDir()); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a directory: %v", err)
	}
}
