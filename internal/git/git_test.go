package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/testkit/gitorigin"
)

func TestRunPutsTheOutputInTheError(t *testing.T) {
	_, err := Run(context.Background(), t.TempDir(), "rev-parse", "HEAD")
	if err == nil {
		t.Fatal("rev-parse outside a repo succeeded")
	}
	if !strings.HasPrefix(err.Error(), "git rev-parse: ") || !strings.Contains(err.Error(), "not a git repository") {
		t.Errorf("error %q", err)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Errorf("error does not wrap the exit error: %v", err)
	}
}

func TestRunHonoursTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Run(ctx, t.TempDir(), "version"); err == nil {
		t.Fatal("ran with a cancelled context")
	}
}

func TestRefExists(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	for ref, want := range map[string]bool{
		"refs/heads/main":          true,
		"refs/remotes/origin/main": true,
		"refs/heads/nope":          false,
	} {
		got, err := RefExists(ctx, o.Clone, ref)
		if err != nil || got != want {
			t.Errorf("RefExists(%s) = %v, %v; want %v", ref, got, err, want)
		}
	}
	if _, err := RefExists(ctx, t.TempDir(), "refs/heads/main"); err == nil {
		t.Error("RefExists outside a repo is not an error")
	}
}

func TestIsAncestor(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	first := o.Commit("main", "first", map[string]string{"a.txt": "a\n"})
	second := o.Commit("main", "second", map[string]string{"a.txt": "b\n"})
	if err := Fetch(ctx, o.Clone); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		a, b string
		want bool
	}{{first, second, true}, {second, second, true}, {second, first, false}} {
		got, err := IsAncestor(ctx, o.Clone, tt.a, tt.b)
		if err != nil || got != tt.want {
			t.Errorf("IsAncestor(%.7s, %.7s) = %v, %v; want %v", tt.a, tt.b, got, err, tt.want)
		}
	}
	if _, err := IsAncestor(ctx, o.Clone, first, strings.Repeat("f", 40)); err == nil {
		t.Error("a commit the clone does not have is not an error")
	}
}

func TestOriginHead(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	want := o.Head(o.Bare, "refs/heads/main")
	got, err := OriginHead(ctx, o.Clone)
	if err != nil || got != want {
		t.Fatalf("OriginHead = %s, %v; want %s", got, err, want)
	}

	// A clone that lost origin/HEAD asks origin again.
	o.Git(o.Clone, "remote", "set-head", "origin", "--delete")
	got, err = OriginHead(ctx, o.Clone)
	if err != nil || got != want {
		t.Fatalf("OriginHead after losing it = %s, %v; want %s", got, err, want)
	}
}

func TestFetch(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	latest := o.Commit("main", "later", nil)
	if err := Fetch(ctx, o.Clone); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if got := o.Head(o.Clone, "refs/remotes/origin/main"); got != latest {
		t.Errorf("origin/main %s, want %s", got, latest)
	}
}

func TestOnOriginHead(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	landed := o.Commit("main", "landed", map[string]string{"a.txt": "a\n"})
	got, err := OnOriginHead(ctx, o.Clone, landed[:7])
	if err != nil || got != landed {
		t.Fatalf("OnOriginHead(%s) = %s, %v; want %s", landed[:7], got, err, landed)
	}

	aside := o.Commit("aside", "not landed", map[string]string{"b.txt": "b\n"})
	if _, err := OnOriginHead(ctx, o.Clone, aside); !errors.Is(err, ErrNotOnOriginHead) {
		t.Errorf("a commit only on a branch: %v, want ErrNotOnOriginHead", err)
	}
	for _, rev := range []string{"0123456789abcdef0123456789abcdef01234567", "--all"} {
		if _, err := OnOriginHead(ctx, o.Clone, rev); err == nil || errors.Is(err, ErrNotOnOriginHead) {
			t.Errorf("OnOriginHead(%s) = %v, want an error that it is not a commit", rev, err)
		}
	}
}

func TestValidBranch(t *testing.T) {
	ctx := context.Background()
	for name, ok := range map[string]bool{
		"eng-1-fix":        true,
		"bendoyle/eng-1-x": true,
		"has space":        false,
		"two..dots":        false,
		"-leading":         false,
		"ends.lock":        false,
		"":                 false,
	} {
		err := ValidBranch(ctx, name)
		if (err == nil) != ok {
			t.Errorf("ValidBranch(%q) = %v", name, err)
		}
	}
}

func TestHasChanges(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	check := func(when string, want bool) {
		t.Helper()
		got, err := HasChanges(ctx, o.Clone)
		if err != nil || got != want {
			t.Errorf("%s: HasChanges = %v, %v; want %v", when, got, err, want)
		}
	}
	check("a fresh clone", false)

	path := filepath.Join(o.Clone, "new.txt")
	if err := os.WriteFile(path, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check("an untracked file", true)

	o.Git(o.Clone, "add", "new.txt")
	o.Git(o.Clone, "commit", "-q", "-m", "add new.txt")
	check("a commit origin does not have", true)

	o.Git(o.Clone, "push", "-q", "origin", "HEAD:main")
	o.Git(o.Clone, "fetch", "-q", "origin")
	check("pushed to origin", false)

	if _, err := HasChanges(ctx, t.TempDir()); err == nil {
		t.Error("HasChanges outside a repo is not an error")
	}
}

// TestDiffFromBase: the diff covers a commit origin does not have, a change
// not yet committed and a new file, against where the branch left main, and
// leaves the checkout's index as it was. A later commit on origin's main is
// not in it.
func TestDiffFromBase(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(o.Clone, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(o.Clone, ".gitignore"), []byte("ignored.txt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	o.Git(o.Clone, "add", ".gitignore")
	o.Git(o.Clone, "commit", "-q", "-m", "ignore a file")
	write("README.md", "hello\nworld\n")
	write("new.txt", "brand new\n")
	write("ignored.txt", "secret\n")
	write("forced.txt", "ignored but staged\n")
	if err := os.WriteFile(filepath.Join(o.Clone, ".gitignore"), []byte("ignored.txt\nforced.txt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	o.Git(o.Clone, "add", "-f", "forced.txt")
	o.Commit("main", "later on main", map[string]string{"other.txt": "elsewhere\n"})
	o.Git(o.Clone, "fetch", "-q", "origin")
	statusBefore := o.Git(o.Clone, "status", "--porcelain")

	diff, err := DiffFromBase(ctx, o.Clone)
	if err != nil {
		t.Fatalf("DiffFromBase: %v", err)
	}
	got := string(diff)
	for _, want := range []string{
		"diff --git a/.gitignore b/.gitignore",
		"diff --git a/README.md b/README.md",
		"+world",
		"diff --git a/new.txt b/new.txt",
		"+brand new",
		"diff --git a/forced.txt b/forced.txt",
		"+ignored but staged",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("diff lacks %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"b/ignored.txt", "other.txt"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("diff has %s:\n%s", unwanted, got)
		}
	}
	if after := o.Git(o.Clone, "status", "--porcelain"); after != statusBefore {
		t.Errorf("status changed:\nbefore %q\nafter  %q", statusBefore, after)
	}

	clean := gitorigin.New(t)
	if diff, err := DiffFromBase(ctx, clean.Clone); err != nil || len(diff) != 0 {
		t.Errorf("a fresh clone: diff %q, %v; want none", diff, err)
	}
}

func TestPatchID(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	id := func() string {
		t.Helper()
		got, err := PatchID(ctx, o.Clone)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := id(); got != "" {
		t.Fatalf("no change: %q, want none", got)
	}
	if err := os.WriteFile(filepath.Join(o.Clone, "x.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	uncommitted := id()
	if uncommitted == "" {
		t.Fatal("an untracked file has no patch ID")
	}
	o.Git(o.Clone, "add", "x.txt")
	o.Git(o.Clone, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "add x")
	if got := id(); got != uncommitted {
		t.Errorf("committed: %s, want the uncommitted %s", got, uncommitted)
	}
	o.Commit("main", "elsewhere on main", map[string]string{"other.txt": "other\n"})
	o.Git(o.Clone, "fetch", "-q", "origin")
	o.Git(o.Clone, "-c", "user.name=t", "-c", "user.email=t@example.com", "rebase", "-q", "origin/main")
	if got := id(); got != uncommitted {
		t.Errorf("after a clean rebase: %s, want %s", got, uncommitted)
	}
	squash := o.Commit("main", "ENG-1: squash", map[string]string{"x.txt": "x\n"})
	o.Git(o.Clone, "fetch", "-q", "origin")
	if got, err := CommitPatchID(ctx, o.Clone, squash); err != nil || got != uncommitted {
		t.Errorf("the squash on main: %q, %v; want %s", got, err, uncommitted)
	}
	if err := os.WriteFile(filepath.Join(o.Clone, "x.txt"), []byte("y\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := id(); got == uncommitted {
		t.Error("a changed file kept the patch ID")
	}
}

// TestChangedSince: a checkout changed since a time when a changed or
// untracked file was modified after it, a tracked file was deleted from a
// directory modified after it, or HEAD moved after it.
func TestChangedSince(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	since := time.Now().Add(time.Hour)
	check := func(when string, want bool) {
		t.Helper()
		got, err := ChangedSince(ctx, o.Clone, since)
		if err != nil || got != want {
			t.Errorf("%s: ChangedSince = %v, %v; want %v", when, got, err, want)
		}
	}
	touch := func(path string, at time.Time) {
		t.Helper()
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	check("a fresh clone", false)

	path := filepath.Join(o.Clone, "new dir", "new.txt")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check("an untracked file written before", false)
	touch(path, since.Add(time.Second))
	check("an untracked file written after", true)
	touch(path, since.Add(-time.Hour))

	tracked := strings.TrimSpace(o.Git(o.Clone, "ls-files"))
	tracked, _, _ = strings.Cut(tracked, "\n")
	if err := os.Remove(filepath.Join(o.Clone, tracked)); err != nil {
		t.Fatal(err)
	}
	touch(filepath.Dir(filepath.Join(o.Clone, tracked)), since.Add(-time.Hour))
	check("a file deleted before", false)
	touch(filepath.Dir(filepath.Join(o.Clone, tracked)), since.Add(time.Second))
	check("a file deleted after", true)
	touch(filepath.Dir(filepath.Join(o.Clone, tracked)), since.Add(-time.Hour))

	o.Git(o.Clone, "checkout", "-q", "--", tracked)
	touch(filepath.Dir(filepath.Join(o.Clone, tracked)), since.Add(-time.Hour))
	touch(path, since.Add(-time.Hour))
	check("the deleted file restored", false)
	commit := exec.Command("git", "commit", "-q", "--allow-empty", "-m", "empty")
	commit.Dir = o.Clone
	commit.Env = append(os.Environ(), fmt.Sprintf("GIT_COMMITTER_DATE=@%d +0000", since.Add(time.Minute).Unix()))
	if out, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %s: %v", out, err)
	}
	check("a commit after", true)

	if _, err := ChangedSince(ctx, t.TempDir(), since); err == nil {
		t.Error("ChangedSince outside a repo is not an error")
	}
}
