package pr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/gh"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// fakeRunner answers gh calls with canned output and records them.
type fakeRunner struct {
	calls  [][]string
	answer func(args []string) ([]byte, error)
}

func (f *fakeRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	return f.answer(args)
}

func TestFind(t *testing.T) {
	tests := []struct {
		name, list string
		want       Found
		err        error
	}{
		{name: "none", list: `[]`, err: ErrNoPR},
		{
			name: "the open one over a merged one",
			list: `[{"number":3,"url":"u3","state":"MERGED"},{"number":2,"url":"u2","state":"OPEN"}]`,
			want: Found{Number: 2, URL: "u2", State: Open},
		},
		{
			name: "the last merged over a closed one",
			list: `[{"number":4,"url":"u4","state":"CLOSED"},{"number":3,"url":"u3","state":"MERGED"},{"number":1,"url":"u1","state":"MERGED"}]`,
			want: Found{Number: 3, URL: "u3", State: Merged},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeRunner{answer: func([]string) ([]byte, error) { return []byte(tt.list), nil }}
			got, err := Find(context.Background(), f, "column/hopper", "eng-1-x")
			if !errors.Is(err, tt.err) || got != tt.want {
				t.Errorf("Find = %+v, %v; want %+v, %v", got, err, tt.want, tt.err)
			}
			want := []string{"pr", "list", "--repo", "column/hopper", "--head", "eng-1-x", "--state", "all", "--json", "number,url,state", "--limit", "20"}
			if !slices.Equal(f.calls[0], want) {
				t.Errorf("gh %v", f.calls[0])
			}
		})
	}
}

func TestMergeAndRequestReviewers(t *testing.T) {
	f := &fakeRunner{answer: func([]string) ([]byte, error) { return nil, nil }}
	ctx := context.Background()
	url := "https://github.com/column/hopper/pull/7"
	if err := Merge(ctx, f, url, "abc"); err != nil {
		t.Fatal(err)
	}
	if err := RequestReviewers(ctx, f, url, []string{ReviewbotLogin, "column/core-eng"}); err != nil {
		t.Fatal(err)
	}
	if err := RequestReviewers(ctx, f, url, nil); err == nil {
		t.Error("RequestReviewers with nobody did not fail")
	}
	want := [][]string{
		{"pr", "merge", url, "--squash", "--match-head-commit", "abc"},
		{"pr", "edit", url, "--add-reviewer", "column-reviewbot,column/core-eng"},
	}
	if !slices.EqualFunc(f.calls, want, slices.Equal) {
		t.Errorf("calls = %q", f.calls)
	}
}

const batchReply = `{"data":{
 "p0":{"pullRequest":{"number":7,"url":"https://github.com/column/hopper/pull/7","title":"Do it","state":"OPEN",
  "author":{"login":"ben"},"headRefOid":"abc","mergeable":"MERGEABLE","mergeStateStatus":"BLOCKED","reviewDecision":"REVIEW_REQUIRED",
  "baseRef":{"refUpdateRule":{"requiredStatusCheckContexts":["build","lint"]},"rules":{"nodes":[{"parameters":{"requiredStatusChecks":[{"context":"e2e"}]}}]}},
  "reviewRequests":{"nodes":[{"requestedReviewer":{"__typename":"User","login":"column-reviewbot"}},{"asCodeOwner":true,"requestedReviewer":{"__typename":"Team","combinedSlug":"column/core-eng"}}]},
  "reviews":{"nodes":[{"databaseId":501,"url":"https://github.com/column/hopper/pull/7#pullrequestreview-501","state":"COMMENTED","body":"Deferring.","submittedAt":"2026-12-09T12:00:00Z","author":{"login":"column-reviewbot"},"commit":{"oid":"abc"}},{"databaseId":502,"url":"https://github.com/column/hopper/pull/7#pullrequestreview-502","state":"COMMENTED","body":"Rename this.","submittedAt":"2026-12-09T12:07:00Z","author":{"login":"bob"}},
   {"databaseId":503,"url":"https://github.com/column/hopper/pull/7#pullrequestreview-503","state":"COMMENTED","body":"","submittedAt":"2026-12-09T11:59:00Z","author":{"login":"dave"},
    "comments":{"totalCount":2,"nodes":[
     {"databaseId":701,"url":"https://github.com/column/hopper/pull/7#discussion_r701","body":"Off by one here.","path":"internal/pr/next.go","createdAt":"2026-12-09T11:59:00Z","author":{"login":"dave"}}
    ]}}]},
  "comments":{"nodes":[
   {"databaseId":601,"url":"https://github.com/column/hopper/pull/7#issuecomment-601","body":"Can this reuse the cursor?","createdAt":"2026-12-09T12:05:00Z","author":{"login":"alice"}},
   {"databaseId":602,"url":"u","body":"Done in abc.","createdAt":"2026-12-09T12:06:00Z","author":{"login":"ben"}},
   {"databaseId":603,"url":"u","body":"  ","createdAt":"2026-12-09T12:07:00Z","author":{"login":"carol"}}
  ]},
  "commits":{"nodes":[{"commit":{"oid":"abc","statusCheckRollup":{"id":"R1","contexts":{"pageInfo":{"hasNextPage":true,"endCursor":"c1"},"nodes":[
   {"__typename":"CheckRun","name":"build","status":"COMPLETED","conclusion":"SUCCESS","isRequired":true},
   {"__typename":"CheckRun","name":"flaky","status":"COMPLETED","conclusion":"FAILURE","isRequired":false}
  ]}}}}]}}},
 "p1":{"pullRequest":{"number":8,"url":"https://github.com/column/column/pull/8","state":"MERGED","headRefOid":"def","mergeable":"UNKNOWN",
  "mergeStateStatus":"UNKNOWN","mergedAt":"2026-12-09T13:00:00Z","commits":{"nodes":[]}}},
 "p2":{"pullRequest":null}
},"errors":[{"type":"NOT_FOUND","message":"Could not resolve to a PullRequest with the number of 9."}]}`

const pageReply = `{"data":{"node":{"contexts":{"pageInfo":{"hasNextPage":false,"endCursor":"c2"},"nodes":[
 {"__typename":"StatusContext","context":"lint","state":"FAILURE","targetUrl":"https://ci/lint","isRequired":true},
 {"__typename":"CheckRun","name":"e2e","status":"COMPLETED","conclusion":"SUCCESS","isRequired":true},
 {"__typename":"CheckRun","databaseId":901,"name":"test","status":"COMPLETED","conclusion":"FAILURE","isRequired":true,
  "detailsUrl":"https://github.com/column/hopper/actions/runs/55/job/66","checkSuite":{"app":{"slug":"github-actions"}}}
]}}}}`

func TestFetch(t *testing.T) {
	f := &fakeRunner{answer: func(args []string) ([]byte, error) {
		if slices.Contains(args, "after=c1") {
			return []byte(pageReply), nil
		}
		// gh exits non-zero when one alias is not found.
		return []byte(batchReply), &gh.Error{Args: args, Err: errors.New("exit status 1")}
	}}
	refs := []Ref{{Repo: "column/hopper", Number: 7}, {Repo: "column/column", Number: 8}, {Repo: "column/hopper", Number: 9}}
	got, failed, err := Fetch(context.Background(), f, refs)
	if err != nil || len(failed) != 0 {
		t.Fatal(err, failed)
	}
	query := f.calls[0][len(f.calls[0])-1]
	for _, want := range []string{
		`p0: repository(owner: "column", name: "hopper") { pullRequest(number: 7)`,
		`p1: repository(owner: "column", name: "column") { pullRequest(number: 8)`,
		"isRequired(pullRequestNumber: 9)", "mergeStateStatus", "reviewDecision", "commit { oid }",
	} {
		if !strings.Contains(query, want) {
			t.Errorf("query lacks %q", want)
		}
	}
	if len(got) != 2 {
		t.Fatalf("got %d PRs, want 2: %+v", len(got), got)
	}
	open := got[refs[0]]
	if open.State != Open || open.CI != CIFailing || open.MergeState != "BLOCKED" || open.ReviewDecision != "REVIEW_REQUIRED" ||
		open.Mergeable != MergeableClean || open.Author != "ben" || open.HeadSHA != "abc" {
		t.Errorf("open PR = %+v", open)
	}
	wantFailing := []Check{
		{ID: "status:abc:lint", Name: "lint", URL: "https://ci/lint"},
		{ID: "check:901", Name: "test", URL: "https://github.com/column/hopper/actions/runs/55/job/66", App: "github-actions"},
	}
	if !slices.Equal(open.Failing, wantFailing) {
		t.Errorf("failing = %+v, want lint and test from the second page only", open.Failing)
	}
	var comments []string
	for _, c := range open.Comments {
		comments = append(comments, c.ID+" "+c.Author+" "+c.Path)
	}
	wantComments := []string{"review_comment:701 dave internal/pr/next.go", "review:503 dave ", "comment:601 alice ", "review:502 bob "}
	if !slices.Equal(comments, wantComments) {
		t.Errorf("comments = %q, want %q: oldest first, none by the author, none empty and no reviewbot deferral", comments, wantComments)
	}
	if i := slices.IndexFunc(open.Comments, func(c Comment) bool { return c.ID == "review:503" }); i < 0 ||
		open.Comments[i].Body != "(1 more line comment in this review on GitHub)" {
		t.Errorf("a review with line comments left out does not say so: %+v", open.Comments)
	}
	if !slices.Equal(open.Requested, []string{ReviewbotLogin, "column/core-eng"}) || !slices.Equal(open.CodeOwners, []string{"column/core-eng"}) {
		t.Errorf("requested = %v, code owners = %v", open.Requested, open.CodeOwners)
	}
	if len(open.Reviews) != 3 || !deferred(open.Reviews[0]) || open.Reviews[0].Commit != "abc" || open.Reviews[1].Commit != "" {
		t.Errorf("reviews = %+v", open.Reviews)
	}
	merged := got[refs[1]]
	if merged.State != Merged || merged.MergedAt.IsZero() || merged.CI != CINone {
		t.Errorf("merged PR = %+v", merged)
	}
}

func TestFetchFailures(t *testing.T) {
	tests := []struct {
		name  string
		reply string
		err   error
		want  string
	}{
		{name: "rate limited by stderr", err: &gh.Error{Args: []string{"api"}, Stderr: "API rate limit exceeded for user", Err: errors.New("exit status 1")}, want: "rate limit"},
		{name: "rate limited in graphql", reply: `{"errors":[{"type":"RATE_LIMITED","message":"slow down"}]}`, want: "rate limit"},
		{name: "another graphql error", reply: `{"data":{},"errors":[{"type":"FORBIDDEN","message":"no"}]}`, want: "github graphql: no"},
		{name: "an error outside the PRs", reply: `{"data":{},"errors":[{"type":"INTERNAL","message":"oops","path":["viewer"]}]}`, want: "github graphql: oops"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeRunner{answer: func([]string) ([]byte, error) { return []byte(tt.reply), tt.err }}
			_, _, err := Fetch(context.Background(), f, []Ref{{Repo: "column/hopper", Number: 1}})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Fetch error = %v, want %q", err, tt.want)
			}
			if tt.want == "rate limit" && !errors.Is(err, gh.ErrRateLimit) {
				t.Errorf("%v is not gh.ErrRateLimit", err)
			}
		})
	}
}

func TestFetchKeepsTheOtherPRsWhenOneFails(t *testing.T) {
	reply := `{"data":{
 "p0":{"pullRequest":{"number":1,"url":"https://github.com/column/hopper/pull/1","state":"OPEN","headRefOid":"abc","commits":{"nodes":[]}}},
 "p1":null
},"errors":[{"type":"FORBIDDEN","message":"Resource not accessible by personal access token","path":["p1"]}]}`
	f := &fakeRunner{answer: func(args []string) ([]byte, error) {
		return []byte(reply), &gh.Error{Args: args, Err: errors.New("exit status 1")}
	}}
	refs := []Ref{{Repo: "column/hopper", Number: 1}, {Repo: "column/secret", Number: 2}}
	got, failed, err := Fetch(context.Background(), f, refs)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got[refs[0]]; !ok || len(got) != 1 {
		t.Errorf("got %+v, want PR 1", got)
	}
	if err := failed[refs[1]]; err == nil || !strings.Contains(err.Error(), "Resource not accessible") || len(failed) != 1 {
		t.Errorf("failed = %v", failed)
	}
}

func TestFetchBatches(t *testing.T) {
	var queries int
	f := &fakeRunner{answer: func([]string) ([]byte, error) { queries++; return []byte(`{"data":{}}`), nil }}
	refs := make([]Ref, BatchSize+1)
	for i := range refs {
		refs[i] = Ref{Repo: "column/hopper", Number: i + 1}
	}
	if _, _, err := Fetch(context.Background(), f, refs); err != nil {
		t.Fatal(err)
	}
	if queries != 2 {
		t.Errorf("%d queries for %d PRs, want 2", queries, len(refs))
	}
}

func TestSummarize(t *testing.T) {
	tests := []struct {
		name     string
		items    []rollupItem
		required []string
		want     CI
	}{
		{name: "no checks", want: CINone},
		{name: "required but not reported", required: []string{"build"}, want: CIPending},
		{name: "running", items: []rollupItem{{Name: "build", Status: "IN_PROGRESS", Required: true}}, want: CIPending},
		{name: "passing", items: []rollupItem{{Name: "build", Status: "COMPLETED", Conclusion: "SUCCESS", Required: true}}, want: CIPassing},
		{name: "only optional failing", items: []rollupItem{
			{Name: "build", Status: "COMPLETED", Conclusion: "SUCCESS", Required: true},
			{Name: "x", Status: "COMPLETED", Conclusion: "FAILURE"},
		}, want: CIPassing},
		{name: "status context pending", items: []rollupItem{{Context: "ci", State: "PENDING", Required: true}}, want: CIPending},
		{name: "failing", items: []rollupItem{{Name: "build", Status: "COMPLETED", Conclusion: "TIMED_OUT", Required: true}}, want: CIFailing},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, _ := summarize(tt.items, tt.required, "abc"); got != tt.want {
				t.Errorf("summarize = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestParseURL(t *testing.T) {
	if r, ok := ParseURL("https://github.com/column/hopper/pull/12"); !ok || r != (Ref{Repo: "column/hopper", Number: 12}) {
		t.Errorf("ParseURL = %+v, %v", r, ok)
	}
	for _, bad := range []string{"", "https://github.com/column/hopper/issues/1", "https://github.com/column/hopper/pull/x"} {
		if _, ok := ParseURL(bad); ok {
			t.Errorf("ParseURL(%q) ok", bad)
		}
	}
}

func TestOwners(t *testing.T) {
	rules := ParseCodeowners(`
# comment
*                 @column/core-eng
*.go              @gopher   # trailing comment
/docs/            @writer
apps/             @apps-team
internal/*        @shallow
/build/logs/      @logs
**/secrets        @sec
web/**/*.tsx      @front
!negated          @nobody
/vendor/
`)
	tests := []struct {
		file string
		want []string
	}{
		{"README.md", []string{"column/core-eng"}},
		{"cmd/hopper/main.go", []string{"gopher"}},
		{"docs/a/b.md", []string{"writer"}},
		{"x/docs/a.md", []string{"column/core-eng"}},
		{"x/apps/y.txt", []string{"apps-team"}},
		{"internal/a.txt", []string{"shallow"}},
		{"internal/pr/a.txt", []string{"column/core-eng"}},
		{"build/logs/1.log", []string{"logs"}},
		{"a/b/secrets/key.txt", []string{"sec"}},
		{"web/src/requests/Merge.tsx", []string{"front"}},
		{"vendor/lib/x.go", nil},
	}
	for _, tt := range tests {
		if got := Owners(rules, []string{tt.file}); !slices.Equal(got, tt.want) {
			t.Errorf("Owners(%s) = %v, want %v", tt.file, got, tt.want)
		}
	}
	got := Owners(rules, []string{"a.go", "README.md", "b.go", "docs/x.md"}, "WRITER")
	if !slices.Equal(got, []string{"gopher", "column/core-eng"}) {
		t.Errorf("Owners over several files = %v", got)
	}
}

func TestSuggest(t *testing.T) {
	origin := gitorigin.New(t)
	origin.Commit("main", "codeowners", map[string]string{".github/CODEOWNERS": "* @everyone\n/api/ @api-owner @ben\n"})
	origin.Git(origin.Clone, "pull", "--quiet")
	origin.Git(origin.Clone, "checkout", "--quiet", "-b", "eng-1")
	if err := os.MkdirAll(filepath.Join(origin.Clone, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(origin.Clone, "api", "x.go"), []byte("package api\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	origin.Git(origin.Clone, "add", "--all")
	origin.Git(origin.Clone, "commit", "--quiet", "-m", "api")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	got, err := Suggest(ctx, origin.Clone, "ben")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"api-owner"}) {
		t.Errorf("Suggest = %v, want the api owner but not the author", got)
	}
}

// TestFilesReadsEveryPage: a PR's files come a page of 100 at a time, with a
// rename's old path too.
func TestFilesReadsEveryPage(t *testing.T) {
	page := func(from, n int) []byte {
		var fs []string
		for i := range n {
			fs = append(fs, fmt.Sprintf(`{"filename":"f%d"}`, from+i))
		}
		return []byte("[" + strings.Join(fs, ",") + "]")
	}
	f := &fakeRunner{answer: func(args []string) ([]byte, error) {
		switch args[1] {
		case "repos/column/hopper/pulls/7/files?per_page=100&page=1":
			return page(0, 100), nil
		case "repos/column/hopper/pulls/7/files?per_page=100&page=2":
			return []byte(`[{"filename":"terraform/new.tf","previous_filename":"terraform/old.tf"}]`), nil
		}
		return nil, fmt.Errorf("unexpected %q", args)
	}}
	files, err := Files(context.Background(), f, "column/hopper", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 102 || files[99] != "f99" || !slices.Equal(files[100:], []string{"terraform/new.tf", "terraform/old.tf"}) {
		t.Errorf("files = %d, ending %q", len(files), files[98:])
	}
	if len(f.calls) != 2 {
		t.Errorf("calls = %q", f.calls)
	}
}
