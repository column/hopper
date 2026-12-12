// Package fakegh is a gh executable that answers from a JSON state file,
// for tests and scratch daemons that must never call GitHub. It knows the
// calls hopper and an agent's pr skill make: pr create, pr list, pr edit
// --add-reviewer, pr merge, api graphql for PR status, and the Actions runs
// and jobs a token that cannot read check runs is sent to. Every call is
// recorded in the state, and a test plays GitHub by changing the state.
package fakegh

import (
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// StateEnv names the state file the executable reads and writes.
const StateEnv = "FAKEGH_STATE"

type State struct {
	// Repo is where pr create opens a PR when it is given no --repo.
	Repo string `json:"repo"`
	PRs  []PR   `json:"prs"`
	// Calls is every gh command run, as its arguments.
	Calls [][]string `json:"calls"`
	// RateLimited makes that many calls fail as GitHub's rate limit does.
	RateLimited int `json:"rate_limited,omitempty"`
	// Forbid plays a token GitHub refuses parts of a reply.
	Forbid Forbid `json:"forbid,omitzero"`
	// CodeOwners are requested on every PR pr create opens, as a CODEOWNERS
	// rule like `* @column/core-eng` has GitHub do.
	CodeOwners []string `json:"code_owners,omitempty"`
	// Teams are each team's member logins, by "org/slug".
	Teams map[string][]string `json:"teams,omitempty"`
}

// Forbid is what GitHub refuses the token, as it does a fine-grained token
// without the permission: a refused part comes back null beside the rest of
// the data, with a FORBIDDEN error naming its path, and gh exits 1.
type Forbid struct {
	// PRs refuses each PR whole.
	PRs bool `json:"prs,omitempty"`
	// CheckRuns refuses check runs, which no fine-grained token can read.
	CheckRuns bool `json:"check_runs,omitempty"`
	// Teams refuses a team asked to review, which needs the org's Members.
	Teams bool `json:"teams,omitempty"`
	// Actions refuses the Actions runs and jobs.
	Actions bool `json:"actions,omitempty"`
}

const forbiddenMessage = "Resource not accessible by personal access token"

// PR is a pull request on the fake GitHub. State, MergeState,
// ReviewDecision and Mergeable are spelled as GitHub spells them. Every
// check is required.
type PR struct {
	Repo           string  `json:"repo"`
	Number         int     `json:"number"`
	Title          string  `json:"title"`
	Body           string  `json:"body"`
	Head           string  `json:"head"`
	HeadSHA        string  `json:"head_sha"`
	Author         string  `json:"author"`
	State          string  `json:"state"`
	MergeState     string  `json:"merge_state"`
	ReviewDecision string  `json:"review_decision,omitempty"`
	Mergeable      string  `json:"mergeable"`
	Checks         []Check `json:"checks,omitempty"`
	// Requested are logins, and teams as "team:org/slug".
	Requested []string `json:"requested,omitempty"`
	// CodeOwners are those of Requested that GitHub asked for CODEOWNERS.
	CodeOwners []string  `json:"code_owners,omitempty"`
	Reviews    []Review  `json:"reviews,omitempty"`
	MergedAt   time.Time `json:"merged_at,omitzero"`
	// MergeCommit is the merge's commit, made up at the merge when not set.
	MergeCommit string    `json:"merge_commit,omitempty"`
	Comments    []Comment `json:"comments,omitempty"`
	// Files are the paths the PR changes.
	Files []string `json:"files,omitempty"`
}

func (p PR) URL() string { return fmt.Sprintf("https://github.com/%s/pull/%d", p.Repo, p.Number) }

// Check is a check run: Status QUEUED, IN_PROGRESS or COMPLETED, and once
// completed a Conclusion such as SUCCESS or FAILURE.
// ID, App and URL are the run's database ID, the app that ran it and its
// link; unset, they are left out of the reply.
type Check struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion,omitempty"`
	ID         int64  `json:"id,omitempty"`
	App        string `json:"app,omitempty"`
	URL        string `json:"url,omitempty"`
}

type Review struct {
	Author string    `json:"author"`
	State  string    `json:"state"`
	Body   string    `json:"body,omitempty"`
	At     time.Time `json:"at"`
	ID     int64     `json:"id,omitempty"`
	// Commit is the head it reviewed; empty is the PR's head now.
	Commit string `json:"commit,omitempty"`
	// Comments are the review's line comments, each with a Path.
	Comments []Comment `json:"comments,omitempty"`
}

// Comment is a conversation comment on the PR, or with a Path a review's
// comment on a line.
type Comment struct {
	ID     int64     `json:"id"`
	Author string    `json:"author"`
	Body   string    `json:"body"`
	Path   string    `json:"path,omitempty"`
	At     time.Time `json:"at"`
}

// Author is who pr create opens PRs as.
const Author = "hopper-box"

// Build compiles the fake into dir/gh, for dir to go first on PATH.
func Build(dir string) error {
	out, err := exec.Command("go", "build", "-o", filepath.Join(dir, "gh"), "github.com/column/hopper/internal/testkit/fakegh/cmd/gh").CombinedOutput()
	if err != nil {
		return fmt.Errorf("go build fakegh: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// Fake is a test's handle on a state file.
type Fake struct {
	t    testing.TB
	Path string
}

// New makes a state file in a temp directory with repo as the default.
func New(t testing.TB, repo string) *Fake {
	t.Helper()
	f := &Fake{t: t, Path: filepath.Join(t.TempDir(), "fakegh.json")}
	if err := write(f.Path, State{Repo: repo}); err != nil {
		t.Fatal(err)
	}
	return f
}

// Env is the environment entry that points gh at the state.
func (f *Fake) Env() string { return StateEnv + "=" + f.Path }

// State reads the state now.
func (f *Fake) State() State {
	f.t.Helper()
	var s State
	err := locked(f.Path, func() error {
		var err error
		s, err = read(f.Path)
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

// Update changes the state as GitHub would.
func (f *Fake) Update(fn func(*State)) {
	f.t.Helper()
	err := locked(f.Path, func() error {
		s, err := read(f.Path)
		if err != nil {
			return err
		}
		fn(&s)
		return write(f.Path, s)
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

// UpdatePR changes the PR with number in the default repo.
func (f *Fake) UpdatePR(number int, fn func(*PR)) {
	f.t.Helper()
	f.Update(func(s *State) {
		i := slices.IndexFunc(s.PRs, func(p PR) bool { return p.Repo == s.Repo && p.Number == number })
		if i < 0 {
			f.t.Fatalf("fakegh: no PR %s#%d", s.Repo, number)
		}
		fn(&s.PRs[i])
	})
}

func locked(path string, fn func() error) error {
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	return fn()
}

func read(path string) (State, error) {
	var s State
	data, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(data, &s)
}

func write(path string, s State) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Main runs one gh command against the state named in the environment and
// returns its exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	path := os.Getenv(StateEnv)
	if path == "" {
		fmt.Fprintln(stderr, "fakegh: "+StateEnv+" is not set")
		return 2
	}
	code := 0
	err := locked(path, func() error {
		s, err := read(path)
		if err != nil {
			return err
		}
		s.Calls = append(s.Calls, args)
		if s.RateLimited > 0 {
			s.RateLimited--
			fmt.Fprintln(stderr, "API rate limit exceeded for user ID 1. If you reach out to GitHub Support for help, please include the request ID.")
			code = 1
			return write(path, s)
		}
		out, cmdErr := run(&s, args)
		var partial partialError
		switch {
		case errors.As(cmdErr, &partial):
			stdout.Write(partial.out)
			fmt.Fprintln(stderr, "gh: "+forbiddenMessage)
			code = 1
		case cmdErr != nil:
			fmt.Fprintln(stderr, cmdErr)
			code = 1
		default:
			stdout.Write(out)
		}
		return write(path, s)
	})
	if err != nil {
		fmt.Fprintln(stderr, "fakegh:", err)
		return 2
	}
	return code
}

func run(s *State, args []string) ([]byte, error) {
	if len(args) < 2 {
		return nil, fmt.Errorf("fakegh: unsupported command %q", args)
	}
	flags, pos := parse(args[2:])
	switch args[0] + " " + args[1] {
	case "pr create":
		return prCreate(s, flags)
	case "pr list":
		return prList(s, flags)
	case "pr edit":
		return prEdit(s, flags, pos)
	case "pr merge":
		return prMerge(s, flags, pos)
	case "api graphql":
		return graphql(s, flags["f"])
	}
	if args[0] == "api" && strings.Contains(args[1], "/actions/runs") {
		return actions(s, args[1])
	}
	if m := filesPath.FindStringSubmatch(args[1]); args[0] == "api" && m != nil {
		return prFiles(s, m[1], m[2], m[3])
	}
	if m := membersPath.FindStringSubmatch(args[1]); args[0] == "api" && m != nil {
		return teamMembers(s, m[1]+"/"+m[2])
	}
	return nil, fmt.Errorf("fakegh: unsupported command %q", args)
}

// teamMembers answers a team's members as GitHub's REST API does, and 404s
// a team the state does not name.
func teamMembers(s *State, team string) ([]byte, error) {
	logins, ok := s.Teams[team]
	if !ok {
		return nil, errors.New("gh: Not Found (HTTP 404)")
	}
	members := make([]map[string]string, 0, len(logins))
	for _, l := range logins {
		members = append(members, map[string]string{"login": l})
	}
	return json.Marshal(members)
}

// partialError is a reply gh prints with exit status 1: GraphQL data beside
// errors.
type partialError struct{ out []byte }

func (e partialError) Error() string { return forbiddenMessage }

var (
	membersPath = regexp.MustCompile(`^orgs/([^/]+)/teams/([^/]+)/members\?per_page=\d+$`)
	filesPath   = regexp.MustCompile(`^repos/([^/]+/[^/]+)/pulls/(\d+)/files\?per_page=\d+&page=(\d+)$`)
	runsPath    = regexp.MustCompile(`^repos/([^/]+/[^/]+)/actions/runs\?head_sha=([0-9a-zA-Z]+)`)
	jobsPath    = regexp.MustCompile(`^repos/([^/]+/[^/]+)/actions/runs/(\d+)/jobs`)
)

// actions answers the Actions runs at a head, one run per PR whose checks
// are its jobs, and that run's jobs.
func actions(s *State, path string) ([]byte, error) {
	if s.Forbid.Actions {
		return nil, errors.New("gh: " + forbiddenMessage + " (HTTP 403)")
	}
	if m := runsPath.FindStringSubmatch(path); m != nil {
		runs := []any{}
		for _, p := range s.PRs {
			if p.Repo == m[1] && p.HeadSHA == m[2] && len(p.Checks) > 0 {
				runs = append(runs, map[string]any{"id": runID(p)})
			}
		}
		return json.Marshal(map[string]any{"total_count": len(runs), "workflow_runs": pageOf(runs, path)})
	}
	if m := jobsPath.FindStringSubmatch(path); m != nil {
		id, _ := strconv.ParseInt(m[2], 10, 64)
		for _, p := range s.PRs {
			if p.Repo != m[1] || runID(p) != id {
				continue
			}
			jobs := []any{}
			for i, c := range p.Checks {
				if c.App != "" && c.App != "github-actions" {
					continue
				}
				jobID := c.ID
				if jobID == 0 {
					jobID = id*100 + int64(i)
				}
				var conclusion any
				if c.Conclusion != "" {
					conclusion = strings.ToLower(c.Conclusion)
				}
				jobs = append(jobs, map[string]any{"id": jobID, "name": c.Name, "status": strings.ToLower(c.Status),
					"conclusion": conclusion, "html_url": cmpOr(c.URL, p.URL()+"/checks")})
			}
			return json.Marshal(map[string]any{"total_count": len(jobs), "jobs": pageOf(jobs, path)})
		}
		return nil, errors.New("gh: Not Found (HTTP 404)")
	}
	return nil, fmt.Errorf("fakegh: unsupported Actions call %q", path)
}

// pageOf is the page of items a REST path's per_page and page ask for.
func pageOf(items []any, path string) []any {
	_, query, _ := strings.Cut(path, "?")
	v, _ := url.ParseQuery(query)
	per, _ := strconv.Atoi(v.Get("per_page"))
	if per <= 0 {
		per = 30
	}
	page, _ := strconv.Atoi(v.Get("page"))
	page = max(page, 1)
	start := min((page-1)*per, len(items))
	return items[start:min(start+per, len(items))]
}

func runID(p PR) int64 { return int64(p.Number)*1000 + 1 }

// parse reads --name value and -f k=v flags; --squash style flags are "".
func parse(args []string) (map[string][]string, []string) {
	flags := map[string][]string{}
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, ok := strings.CutPrefix(a, "--")
		if !ok {
			name, ok = strings.CutPrefix(a, "-")
		}
		if !ok {
			pos = append(pos, a)
			continue
		}
		if k, v, eq := strings.Cut(name, "="); eq {
			flags[k] = append(flags[k], v)
			continue
		}
		switch name {
		case "squash", "merge", "rebase", "fill", "draft", "delete-branch":
			flags[name] = append(flags[name], "")
			continue
		}
		if i+1 < len(args) {
			flags[name] = append(flags[name], args[i+1])
			i++
		}
	}
	if r, ok := flags["R"]; ok {
		flags["repo"] = r
	}
	return flags, pos
}

func first(flags map[string][]string, name string) string {
	if v := flags[name]; len(v) > 0 {
		return v[0]
	}
	return ""
}

func prCreate(s *State, flags map[string][]string) ([]byte, error) {
	repo := cmpOr(first(flags, "repo"), s.Repo)
	head := first(flags, "head")
	if head == "" {
		out, err := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD").Output()
		if err != nil {
			return nil, fmt.Errorf("fakegh: pr create: no --head and no branch: %w", err)
		}
		head = strings.TrimSpace(string(out))
	}
	sha := ""
	if out, err := exec.Command("git", "rev-parse", "HEAD").Output(); err == nil {
		sha = strings.TrimSpace(string(out))
	}
	for _, p := range s.PRs {
		if p.Repo == repo && p.Head == head && p.State == "OPEN" {
			return nil, fmt.Errorf("a pull request for branch %q already exists:\n%s", head, p.URL())
		}
	}
	n := 1
	for _, p := range s.PRs {
		if p.Repo == repo && p.Number >= n {
			n = p.Number + 1
		}
	}
	p := PR{
		Repo: repo, Number: n, Title: first(flags, "title"), Body: first(flags, "body"), Head: head, HeadSHA: sha, Author: Author,
		State: "OPEN", MergeState: "BLOCKED", Mergeable: "MERGEABLE", Checks: []Check{{Name: "build", Status: "IN_PROGRESS"}},
		Requested: slices.Clone(s.CodeOwners), CodeOwners: slices.Clone(s.CodeOwners),
	}
	s.PRs = append(s.PRs, p)
	return []byte(p.URL() + "\n"), nil
}

func prList(s *State, flags map[string][]string) ([]byte, error) {
	repo, head := cmpOr(first(flags, "repo"), s.Repo), first(flags, "head")
	out := []map[string]any{}
	for _, p := range slices.Backward(s.PRs) {
		if p.Repo != repo || (head != "" && p.Head != head) {
			continue
		}
		out = append(out, map[string]any{"number": p.Number, "url": p.URL(), "state": p.State, "headRefName": p.Head})
	}
	return json.Marshal(out)
}

// prFiles answers one page of a PR's files: the first holds them all.
func prFiles(s *State, repo, number, page string) ([]byte, error) {
	for _, p := range s.PRs {
		if p.Repo != repo || strconv.Itoa(p.Number) != number {
			continue
		}
		out := []map[string]string{}
		if page == "1" {
			for _, f := range p.Files {
				out = append(out, map[string]string{"filename": f})
			}
		}
		return json.Marshal(out)
	}
	return nil, fmt.Errorf("gh: Not Found (HTTP 404)")
}

func find(s *State, url string) (*PR, error) {
	for i, p := range s.PRs {
		if p.URL() == url {
			return &s.PRs[i], nil
		}
	}
	return nil, fmt.Errorf("GraphQL: Could not resolve to a PullRequest (%s)", url)
}

func prEdit(s *State, flags map[string][]string, pos []string) ([]byte, error) {
	if len(pos) != 1 {
		return nil, errors.New("fakegh: pr edit takes the PR's URL")
	}
	p, err := find(s, pos[0])
	if err != nil {
		return nil, err
	}
	add := first(flags, "add-reviewer")
	if add == "" {
		return nil, errors.New("fakegh: pr edit supports --add-reviewer only")
	}
	for _, login := range strings.Split(add, ",") {
		if !slices.Contains(p.Requested, login) {
			p.Requested = append(p.Requested, login)
		}
	}
	return []byte(p.URL() + "\n"), nil
}

func prMerge(s *State, flags map[string][]string, pos []string) ([]byte, error) {
	if _, ok := flags["delete-branch"]; ok {
		return nil, errors.New("fakegh: pr merge --delete-branch checks out the base branch; hopper must not pass it")
	}
	if _, ok := flags["squash"]; !ok {
		return nil, errors.New("fakegh: pr merge without --squash")
	}
	if len(pos) != 1 {
		return nil, errors.New("fakegh: pr merge takes the PR's URL")
	}
	p, err := find(s, pos[0])
	if err != nil {
		return nil, err
	}
	if head := first(flags, "match-head-commit"); head != "" && head != p.HeadSHA {
		return nil, fmt.Errorf("GraphQL: Head branch was modified. Review and try the merge again.")
	}
	if p.State != "OPEN" {
		return nil, fmt.Errorf("Pull request %s#%d is not open", p.Repo, p.Number)
	}
	switch p.MergeState {
	case "CLEAN", "HAS_HOOKS", "UNSTABLE":
	default:
		return nil, fmt.Errorf("Pull request %s#%d is not mergeable: the base branch policy prohibits the merge", p.Repo, p.Number)
	}
	p.State, p.MergeState, p.Mergeable, p.MergedAt = "MERGED", "UNKNOWN", "UNKNOWN", time.Now().UTC()
	if p.MergeCommit == "" {
		p.MergeCommit = fmt.Sprintf("%x", sha1.Sum([]byte("merge "+p.HeadSHA)))
	}
	return nil, nil
}

var alias = regexp.MustCompile(`p(\d+): repository\(owner: "([^"]+)", name: "([^"]+)"\) \{ pullRequest\(number: (\d+)\)`)

func graphql(s *State, fields []string) ([]byte, error) {
	var query string
	for _, f := range fields {
		if q, ok := strings.CutPrefix(f, "query="); ok {
			query = q
		}
	}
	matches := alias.FindAllStringSubmatch(query, -1)
	if len(matches) == 0 {
		return nil, errors.New("fakegh: api graphql supports hopper's PR status query only")
	}
	data := map[string]any{}
	var errs []map[string]any
	for _, m := range matches {
		number, _ := strconv.Atoi(m[4])
		i := slices.IndexFunc(s.PRs, func(p PR) bool { return p.Repo == m[2]+"/"+m[3] && p.Number == number })
		if i < 0 {
			data["p"+m[1]] = map[string]any{"pullRequest": nil}
			errs = append(errs, map[string]any{"type": "NOT_FOUND", "message": "Could not resolve to a PullRequest with the number of " + m[4] + "."})
			continue
		}
		if s.Forbid.PRs {
			data["p"+m[1]] = nil
			errs = append(errs, forbidden("p"+m[1]))
			continue
		}
		n, refused := node(s.PRs[i], s.Forbid, "p"+m[1])
		data["p"+m[1]] = map[string]any{"pullRequest": n}
		errs = append(errs, refused...)
	}
	reply := map[string]any{"data": data}
	if len(errs) > 0 {
		reply["errors"] = errs
	}
	out, err := json.Marshal(reply)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(errs, func(e map[string]any) bool { return e["type"] == "FORBIDDEN" }) {
		return nil, partialError{out: out}
	}
	return out, nil
}

func forbidden(path ...any) map[string]any {
	return map[string]any{"type": "FORBIDDEN", "message": forbiddenMessage, "path": path}
}

// node is the PR as GitHub answers it, with the errors for what forbid
// refuses at alias.
func node(p PR, forbid Forbid, alias string) (map[string]any, []map[string]any) {
	var refused []map[string]any
	var required []string
	contexts := []any{}
	for i, c := range p.Checks {
		required = append(required, c.Name)
		if forbid.CheckRuns {
			contexts = append(contexts, nil)
			refused = append(refused, forbidden(alias, "pullRequest", "commits", "nodes", 0, "commit", "statusCheckRollup", "contexts", "nodes", i))
			continue
		}
		check := map[string]any{"__typename": "CheckRun", "name": c.Name, "status": c.Status, "conclusion": c.Conclusion,
			"detailsUrl": cmpOr(c.URL, p.URL()+"/checks"), "isRequired": true}
		if c.ID != 0 {
			check["databaseId"] = c.ID
		}
		if c.App != "" {
			check["checkSuite"] = map[string]any{"app": map[string]any{"slug": c.App}}
		}
		contexts = append(contexts, check)
	}
	comments := []any{}
	for _, c := range p.Comments {
		comments = append(comments, commentNode(c, fmt.Sprintf("%s#issuecomment-%d", p.URL(), c.ID)))
	}
	requests := []any{}
	for i, login := range p.Requested {
		team, isTeam := strings.CutPrefix(login, "team:")
		owner := slices.Contains(p.CodeOwners, login)
		switch {
		case isTeam && forbid.Teams:
			requests = append(requests, map[string]any{"asCodeOwner": owner, "requestedReviewer": nil})
			refused = append(refused, forbidden(alias, "pullRequest", "reviewRequests", "nodes", i, "requestedReviewer"))
		case isTeam:
			requests = append(requests, map[string]any{"asCodeOwner": owner, "requestedReviewer": map[string]any{"__typename": "Team", "combinedSlug": team}})
		default:
			requests = append(requests, map[string]any{"asCodeOwner": owner, "requestedReviewer": map[string]any{"__typename": "User", "login": login}})
		}
	}
	reviews := []any{}
	for _, r := range p.Reviews {
		review := map[string]any{"state": r.State, "body": r.Body, "submittedAt": r.At.Format(time.RFC3339), "author": actor(r.Author),
			"commit": map[string]any{"oid": cmpOr(r.Commit, p.HeadSHA)}}
		if r.ID != 0 {
			review["databaseId"], review["url"] = r.ID, fmt.Sprintf("%s#pullrequestreview-%d", p.URL(), r.ID)
		}
		lines := []any{}
		for _, c := range r.Comments {
			line := commentNode(c, fmt.Sprintf("%s#discussion_r%d", p.URL(), c.ID))
			line["path"] = c.Path
			lines = append(lines, line)
		}
		review["comments"] = map[string]any{"totalCount": len(lines), "nodes": lines}
		reviews = append(reviews, review)
	}
	n := map[string]any{
		"number": p.Number, "url": p.URL(), "title": p.Title, "state": p.State, "author": map[string]any{"login": p.Author},
		"headRefOid": p.HeadSHA, "mergeable": p.Mergeable, "mergeStateStatus": p.MergeState, "reviewDecision": nil, "mergedAt": nil, "mergeCommit": nil,
		"baseRef": map[string]any{
			"refUpdateRule": map[string]any{"requiredStatusCheckContexts": required},
			"rules":         map[string]any{"nodes": []any{}},
		},
		"reviewRequests": map[string]any{"nodes": requests},
		"reviews":        map[string]any{"nodes": reviews},
		"comments":       map[string]any{"nodes": comments},
		"commits": map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{
			"oid": p.HeadSHA,
			"statusCheckRollup": map[string]any{"id": "rollup-" + strconv.Itoa(p.Number), "contexts": map[string]any{
				"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""}, "nodes": contexts,
			}},
		}}}},
	}
	if p.ReviewDecision != "" {
		n["reviewDecision"] = p.ReviewDecision
	}
	if !p.MergedAt.IsZero() {
		n["mergedAt"] = p.MergedAt.Format(time.RFC3339)
	}
	if p.MergeCommit != "" {
		n["mergeCommit"] = map[string]any{"oid": p.MergeCommit}
	}
	return n, refused
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func commentNode(c Comment, url string) map[string]any {
	return map[string]any{"databaseId": c.ID, "url": url, "body": c.Body, "createdAt": c.At.Format(time.RFC3339),
		"author": actor(c.Author)}
}

// apps are the GitHub Apps that comment on column's PRs. GitHub names an
// app's login without the "[bot]" a REST login carries.
var apps = map[string]bool{"github-actions": true, "linear-code": true, "chatgpt-codex-connector": true}

// actor is a comment's author as GitHub answers it: a Bot for an app or a
// login ending in "[bot]", else a User.
func actor(login string) map[string]any {
	kind := "User"
	if apps[login] || strings.HasSuffix(login, "[bot]") {
		kind = "Bot"
	}
	return map[string]any{"login": login, "__typename": kind}
}
