package fakegh_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/gh"
	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/testkit/fakegh"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// TestHoppersCallsAgainstTheFake runs internal/pr against the built fake, so
// the fake answers in the shapes the real client reads.
func TestHoppersCallsAgainstTheFake(t *testing.T) {
	dir := t.TempDir()
	if err := fakegh.Build(dir); err != nil {
		t.Fatal(err)
	}
	fake := fakegh.New(t, "column/hopper")
	t.Setenv(fakegh.StateEnv, fake.Path)
	cli := gh.CLI{Path: filepath.Join(dir, "gh")}
	ctx := context.Background()

	origin := gitorigin.New(t)
	origin.Git(origin.Clone, "checkout", "--quiet", "-b", "eng-1-x")
	out, err := cli.Run(ctx, origin.Clone, "pr", "create", "--title", "ENG-1: x", "--body", "Resolves ENG-1")
	if err != nil || strings.TrimSpace(string(out)) != "https://github.com/column/hopper/pull/1" {
		t.Fatalf("pr create = %q, %v", out, err)
	}
	if _, err := cli.Run(ctx, origin.Clone, "pr", "create", "--title", "again"); err == nil {
		t.Error("a second open PR for the branch was created")
	}

	found, err := pr.Find(ctx, cli, "column/hopper", "eng-1-x")
	if err != nil || found.Number != 1 || found.State != pr.Open {
		t.Fatalf("Find = %+v, %v", found, err)
	}
	if _, err := pr.Find(ctx, cli, "column/hopper", "eng-2-y"); !errors.Is(err, pr.ErrNoPR) {
		t.Errorf("Find of a branch with none = %v", err)
	}

	ref := pr.Ref{Repo: "column/hopper", Number: 1}
	status := func() pr.Status {
		t.Helper()
		got, err := pr.Fetch(ctx, cli, []pr.Ref{ref, {Repo: "column/hopper", Number: 9}})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("Fetch = %+v", got)
		}
		return got[ref]
	}
	st := status()
	head := origin.Head(origin.Clone, "HEAD")
	if st.State != pr.Open || st.CI != pr.CIPending || st.HeadSHA != head || st.Author != fakegh.Author || st.MergeState != "BLOCKED" {
		t.Errorf("new PR = %+v", st)
	}

	if err := pr.RequestReviewers(ctx, cli, st.URL, []string{pr.ReviewbotLogin}); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	fake.UpdatePR(1, func(p *fakegh.PR) {
		p.Checks = []fakegh.Check{{Name: "build", Status: "COMPLETED", Conclusion: "FAILURE"}}
		p.ReviewDecision = "REVIEW_REQUIRED"
		p.Reviews = []fakegh.Review{{Author: pr.ReviewbotLogin, State: "COMMENTED", Body: "Deferring.", At: at}}
	})
	st = status()
	if st.CI != pr.CIFailing || !slices.Equal(st.Failing, []pr.Check{{ID: "check:" + head + ":build", Name: "build", URL: st.URL + "/checks"}}) ||
		!slices.Equal(st.Requested, []string{pr.ReviewbotLogin}) || st.ReviewDecision != "REVIEW_REQUIRED" ||
		len(st.Reviews) != 1 || !st.Reviews[0].At.Equal(at) {
		t.Errorf("status = %+v", st)
	}

	if err := pr.Merge(ctx, cli, st.URL, head); err == nil {
		t.Error("merged a PR GitHub says is blocked")
	}
	fake.UpdatePR(1, func(p *fakegh.PR) { p.MergeState = "CLEAN" })
	if err := pr.Merge(ctx, cli, st.URL, "0000"); err == nil || !strings.Contains(err.Error(), "Head branch was modified") {
		t.Errorf("merge at an old head = %v", err)
	}
	if err := pr.Merge(ctx, cli, st.URL, head); err != nil {
		t.Fatal(err)
	}
	if st = status(); st.State != pr.Merged || st.MergedAt.IsZero() {
		t.Errorf("merged PR = %+v", st)
	}
	if found, err := pr.Find(ctx, cli, "column/hopper", "eng-1-x"); err != nil || found.State != pr.Merged {
		t.Errorf("Find after the merge = %+v, %v", found, err)
	}

	fake.Update(func(s *fakegh.State) { s.RateLimited = 1 })
	if _, err := pr.Fetch(ctx, cli, []pr.Ref{ref}); !errors.Is(err, gh.ErrRateLimit) {
		t.Errorf("rate limited Fetch = %v", err)
	}
	if _, err := cli.Run(ctx, "", "pr", "merge", st.URL, "--squash", "--delete-branch"); err == nil {
		t.Error("the fake took --delete-branch")
	}
	calls := fake.State().Calls
	if len(calls) < 10 || calls[0][0] != "pr" || calls[0][1] != "create" {
		t.Errorf("calls = %q", calls)
	}
}
