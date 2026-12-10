package gh

import (
	"bytes"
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
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// apiURL is GitHub's REST and GraphQL API. The end-to-end build points it at
// a fake.
var apiURL = "https://api.github.com"

const (
	// tokenMargin is how long before its expiry a cached token is replaced.
	tokenMargin = 5 * time.Minute
	// jwtLife is how long an App JWT is good for; GitHub caps it at 10 minutes.
	jwtLife = 9 * time.Minute
	// jwtSkew backdates a JWT's iat against clock drift, as GitHub advises.
	jwtSkew = 60 * time.Second
	// maxBody bounds a reply read into memory.
	maxBody = 32 << 20
)

// ErrUnauthorized is GitHub refusing a token or JWT outright (HTTP 401).
var ErrUnauthorized = errors.New("github refused the credentials")

// App is a GitHub App installed on Org. It mints installation tokens in this
// process and keeps them here: a token is never written to disk, put in an
// environment or logged.
type App struct {
	id  int64
	org string
	key *rsa.PrivateKey

	// BaseURL, HTTP and Now are seams; New sets them.
	BaseURL string
	HTTP    *http.Client
	Now     func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
}

// NewApp is the App id installed on org, signing with key.
func NewApp(id int64, org string, key *rsa.PrivateKey) *App {
	client := &http.Client{
		Timeout: Timeout,
		// A redirect is answered as the error it is, never followed with
		// the token or JWT.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &App{id: id, org: org, key: key, BaseURL: apiURL, HTTP: client, Now: time.Now}
}

// LoadApp reads the App's private key from keyPath, which must be readable by
// its owner only.
func LoadApp(id int64, org, keyPath string) (*App, error) {
	key, err := ReadAppKey(keyPath)
	if err != nil {
		return nil, err
	}
	return NewApp(id, org, key), nil
}

// ReadAppKey reads a GitHub App private key (PKCS#1, as GitHub hands it out,
// or PKCS#8) from path, refusing a file group or others can read.
func ReadAppKey(path string) (*rsa.PrivateKey, error) {
	// The mode is read from the handle the key is read from, so the file
	// can't be swapped between the check and the read.
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read the GitHub App key: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("read the GitHub App key: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("the GitHub App key %s is not a regular file", path)
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 {
		return nil, fmt.Errorf("the GitHub App key %s is mode %04o; it must be 0600 (chmod 600 %s)", path, mode, path)
	}
	data, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("read the GitHub App key: %w", err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("the GitHub App key %s is not PEM", path)
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse the GitHub App key %s: %w", path, err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("the GitHub App key %s is not an RSA key", path)
	}
	return key, nil
}

// ID is the App's ID; Org is the org whose installation it reads through.
func (a *App) ID() int64 { return a.id }

func (a *App) Org() string { return a.org }

// JWT is the App's RS256-signed JSON Web Token, good for jwtLife.
func (a *App) JWT() (string, error) {
	now := a.Now()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(struct {
		IAT int64  `json:"iat"`
		EXP int64  `json:"exp"`
		ISS string `json:"iss"`
	}{IAT: now.Add(-jwtSkew).Unix(), EXP: now.Add(jwtLife).Unix(), ISS: strconv.FormatInt(a.id, 10)})
	if err != nil {
		return "", fmt.Errorf("encode JWT claims: %w", err)
	}
	signed := header + "." + base64.RawURLEncoding.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("sign JWT: %w", err)
	}
	return signed + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// Installation is the App's installation on its org.
type Installation struct {
	ID                  int64  `json:"id"`
	RepositorySelection string `json:"repository_selection"`
	Account             struct {
		Login string `json:"login"`
	} `json:"account"`
}

// Installation looks up the App's installation on its org.
func (a *App) Installation(ctx context.Context) (Installation, error) {
	jwt, err := a.JWT()
	if err != nil {
		return Installation{}, err
	}
	body, err := a.send(ctx, "Bearer "+jwt, http.MethodGet, "/orgs/"+a.org+"/installation", nil)
	if err != nil {
		return Installation{}, err
	}
	var inst Installation
	if err := json.Unmarshal(body, &inst); err != nil {
		return Installation{}, fmt.Errorf("parse the App installation on %s: %w", a.org, err)
	}
	if inst.ID == 0 {
		return Installation{}, fmt.Errorf("the App has no installation on %s", a.org)
	}
	return inst, nil
}

// Token is an installation token, minted when there is none or the cached
// one is within tokenMargin of expiring.
func (a *App) Token(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.token != "" && a.Now().Before(a.expires.Add(-tokenMargin)) {
		return a.token, nil
	}
	inst, err := a.Installation(ctx)
	if err != nil {
		return "", err
	}
	jwt, err := a.JWT()
	if err != nil {
		return "", err
	}
	body, err := a.send(ctx, "Bearer "+jwt, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", inst.ID), nil)
	if err != nil {
		return "", err
	}
	var minted struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(body, &minted); err != nil || minted.Token == "" || minted.ExpiresAt.IsZero() {
		return "", errors.New("mint a GitHub App installation token: the reply has no token and expiry")
	}
	a.token, a.expires = minted.Token, minted.ExpiresAt
	return a.token, nil
}

// forget drops the cached token if it is still tok, so the next Token mints.
func (a *App) forget(tok string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.token == tok {
		a.token, a.expires = "", time.Time{}
	}
}

// Do calls the API with an installation token. A 401 drops the token and
// tries once more with a new one.
func (a *App) Do(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		tok, err := a.Token(ctx)
		if err != nil {
			return nil, err
		}
		out, err := a.send(ctx, "token "+tok, method, path, body)
		if attempt == 0 && errors.Is(err, ErrUnauthorized) {
			a.forget(tok)
			continue
		}
		return out, err
	}
}

// Covers checks the installation reaches every repo ("owner/name") in repos
// and says what it covers.
func (a *App) Covers(ctx context.Context, repos []string) (string, error) {
	inst, err := a.Installation(ctx)
	if err != nil {
		return "", err
	}
	if _, err := a.Token(ctx); err != nil {
		return "", err
	}
	var missing []string
	for _, r := range repos {
		owner, _, _ := strings.Cut(r, "/")
		if !strings.EqualFold(owner, a.org) {
			missing = append(missing, r)
		}
	}
	if inst.RepositorySelection != "all" {
		reachable, err := a.repositories(ctx)
		if err != nil {
			return "", err
		}
		for _, r := range repos {
			if !slices.Contains(missing, r) && !slices.ContainsFunc(reachable, func(s string) bool { return strings.EqualFold(s, r) }) {
				missing = append(missing, r)
			}
		}
	}
	if len(missing) > 0 {
		return "", fmt.Errorf("the App's installation on %s does not reach %s", a.org, strings.Join(missing, ", "))
	}
	return fmt.Sprintf("app %d, installation %d on %s (%s repos), token minted, covers %d configured repos",
		a.id, inst.ID, inst.Account.Login, inst.RepositorySelection, len(repos)), nil
}

// repositories are the repos a selected-repos installation reaches.
func (a *App) repositories(ctx context.Context) ([]string, error) {
	var names []string
	for page := 1; page <= 50; page++ {
		body, err := a.Do(ctx, http.MethodGet, fmt.Sprintf("/installation/repositories?per_page=100&page=%d", page), nil)
		if err != nil {
			return nil, err
		}
		var list struct {
			Total int `json:"total_count"`
			Repos []struct {
				FullName string `json:"full_name"`
			} `json:"repositories"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return nil, fmt.Errorf("parse the installation's repositories: %w", err)
		}
		for _, r := range list.Repos {
			names = append(names, r.FullName)
		}
		if len(list.Repos) == 0 || len(names) >= list.Total {
			return names, nil
		}
	}
	return nil, errors.New("the installation's repositories run past 50 pages")
}

// HTTPError is a reply GitHub answered with a status other than 2xx. Body
// is GitHub's reply, which never holds a credential.
type HTTPError struct {
	Method, Path string
	Status       int
	Message      string
	Body         []byte
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("github %s %s: %s (HTTP %d)", e.Method, e.Path, e.Message, e.Status)
}

func (e *HTTPError) Is(target error) bool {
	switch target {
	case ErrUnauthorized:
		return e.Status == http.StatusUnauthorized
	case ErrRateLimit:
		return (e.Status == http.StatusForbidden || e.Status == http.StatusTooManyRequests) && IsRateLimitText(e.Message)
	}
	return false
}

// send makes one request with auth as its Authorization header. Errors name
// the method and path, never the header.
func (a *App) send(ctx context.Context, auth, method, path string, body []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(a.BaseURL, "/")+path, reader)
	if err != nil {
		return nil, fmt.Errorf("github %s %s: %w", method, path, err)
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "hopper")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("github %s %s: read reply: %w", method, path, err)
	}
	if resp.StatusCode/100 == 2 {
		return out, nil
	}
	var msg struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(out, &msg); err != nil || msg.Message == "" {
		msg.Message = http.StatusText(resp.StatusCode)
	}
	return nil, &HTTPError{Method: method, Path: path, Status: resp.StatusCode, Message: msg.Message, Body: out}
}
