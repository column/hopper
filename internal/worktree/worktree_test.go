package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/gitorigin"
)

func newWorktree(t *testing.T, o *gitorigin.Origin, branch string) Worktree {
	t.Helper()
	return Worktree{Repo: o.Clone, Dir: filepath.Join(t.TempDir(), "worktrees", "hopper", "ENG-1"), Branch: branch}
}

func TestCreateANewBranchAtOriginHead(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	// The clone has not fetched this commit; Create must.
	latest := o.Commit("main", "after the clone", map[string]string{"new.txt": "x\n"})
	w := newWorktree(t, o, "eng-1-fix-it")

	if err := Create(ctx, w); err != nil {
		t.Fatalf("create: %v", err)
	}
	if got := o.Git(w.Dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "eng-1-fix-it" {
		t.Errorf("branch: %s", got)
	}
	if got := o.Head(w.Dir, "HEAD"); got != latest {
		t.Errorf("based on %s, want origin/HEAD %s", got, latest)
	}
	if upstream := o.Git(w.Dir, "for-each-ref", "--format=%(upstream)", "refs/heads/eng-1-fix-it"); upstream != "" {
		t.Errorf("a new branch tracks %q; it should track nothing until it is pushed", upstream)
	}
}

func TestCreateReusesAnExistingWorktree(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	w := newWorktree(t, o, "eng-1-x")
	if err := Create(ctx, w); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := os.WriteFile(filepath.Join(w.Dir, "work.txt"), []byte("in progress\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Create(ctx, w); err != nil {
		t.Fatalf("create again: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w.Dir, "work.txt")); err != nil {
		t.Errorf("reuse lost the work in progress: %v", err)
	}
}

func TestCreateChecksOutAnExistingLocalBranch(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	o.Git(o.Clone, "branch", "eng-1-x")
	o.Git(o.Clone, "commit", "--quiet", "--allow-empty", "-m", "unrelated work on main")
	local := o.Head(o.Clone, "refs/heads/eng-1-x")
	w := newWorktree(t, o, "eng-1-x")

	if err := Create(ctx, w); err != nil {
		t.Fatalf("create: %v", err)
	}
	if got := o.Head(w.Dir, "HEAD"); got != local {
		t.Errorf("HEAD %s, want the local branch at %s", got, local)
	}
}

func TestCreateChecksOutABranchFromOrigin(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	pushed := o.Commit("eng-1-x", "work pushed from elsewhere", map[string]string{"a.txt": "a\n"})
	w := newWorktree(t, o, "eng-1-x")

	if err := Create(ctx, w); err != nil {
		t.Fatalf("create: %v", err)
	}
	if got := o.Head(w.Dir, "HEAD"); got != pushed {
		t.Errorf("HEAD %s, want origin's branch at %s", got, pushed)
	}
	if upstream := o.Git(w.Dir, "for-each-ref", "--format=%(upstream:short)", "refs/heads/eng-1-x"); upstream != "origin/eng-1-x" {
		t.Errorf("upstream %q", upstream)
	}
}

func TestCreateRefusesADirectoryThatIsNotAWorktree(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	w := newWorktree(t, o, "eng-1-x")
	if err := os.MkdirAll(w.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Dir, "keep.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Create(ctx, w)
	if err == nil || !strings.Contains(err.Error(), "is not a git worktree") {
		t.Fatalf("create: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w.Dir, "keep.txt")); err != nil {
		t.Errorf("the directory was touched: %v", err)
	}
}

func TestCreateFailsWithGitsOutput(t *testing.T) {
	ctx := context.Background()
	notARepo := t.TempDir()
	err := Create(ctx, Worktree{Repo: notARepo, Dir: filepath.Join(t.TempDir(), "w"), Branch: "b"})
	if err == nil || !strings.HasPrefix(err.Error(), "git fetch: ") || !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("create: %v", err)
	}
}

func TestCreateFailsOnABranchCheckedOutElsewhere(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	w := newWorktree(t, o, "main")
	err := Create(ctx, w)
	if err == nil || !strings.HasPrefix(err.Error(), "git worktree: ") {
		t.Fatalf("create on main, which the clone has checked out: %v", err)
	}
}

func TestRemoveTheWorktreeAndItsBranch(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	w := newWorktree(t, o, "eng-1-x")
	if err := Create(ctx, w); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := os.WriteFile(filepath.Join(w.Dir, "dirty.txt"), []byte("uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := Remove(ctx, w); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(w.Dir); !os.IsNotExist(err) {
		t.Errorf("worktree dir still there: %v", err)
	}
	if out := o.Git(o.Clone, "branch", "--list", "eng-1-x"); out != "" {
		t.Errorf("local branch still there: %q", out)
	}
	if out := o.Git(o.Clone, "worktree", "list", "--porcelain"); strings.Contains(out, w.Dir) {
		t.Errorf("git still lists the worktree:\n%s", out)
	}
	if err := Remove(ctx, w); err != nil {
		t.Errorf("remove again: %v", err)
	}
}

func TestRemoveLeavesOriginsBranch(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	pushed := o.Commit("eng-1-x", "pushed", nil)
	w := newWorktree(t, o, "eng-1-x")
	if err := Create(ctx, w); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := Remove(ctx, w); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if got := o.Head(o.Bare, "refs/heads/eng-1-x"); got != pushed {
		t.Errorf("origin's branch moved to %s", got)
	}
}

func TestRemoveClearsADirectoryLeftWithNoGit(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	w := newWorktree(t, o, "eng-1-x")
	if err := Create(ctx, w); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(w.Dir, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Dir, "hook.log"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if u, err := FindUnpushed(ctx, w, ""); err != nil || u.Changes == 0 {
		t.Errorf("files left with no .git = %+v, %v; want them counted as changes", u, err)
	}
	if err := Remove(ctx, w); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(w.Dir); !os.IsNotExist(err) {
		t.Errorf("directory still there: %v", err)
	}
	if out := o.Git(o.Clone, "branch", "--list", "eng-1-x"); out != "" {
		t.Errorf("local branch still there: %q", out)
	}
	if out := o.Git(o.Clone, "worktree", "list", "--porcelain"); strings.Contains(out, w.Dir) {
		t.Errorf("git still lists the worktree:\n%s", out)
	}
}

func TestRemovePrunesAWorktreeWhoseDirectoryIsGone(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	w := newWorktree(t, o, "eng-1-x")
	if err := Create(ctx, w); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(w.Dir); err != nil {
		t.Fatal(err)
	}
	if err := Remove(ctx, w); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if out := o.Git(o.Clone, "worktree", "list", "--porcelain"); strings.Contains(out, w.Dir) {
		t.Errorf("git still lists the worktree:\n%s", out)
	}
	if out := o.Git(o.Clone, "branch", "--list", "eng-1-x"); out != "" {
		t.Errorf("local branch still there: %q", out)
	}
}

func TestFindUnpushedInADetachedWorktree(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	w := newWorktree(t, o, "")
	if err := CreateDetached(ctx, w); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Dir, "new.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	u, err := FindUnpushed(ctx, w, "")
	if err != nil || u != (Unpushed{Changes: 1}) {
		t.Fatalf("uncommitted = %+v, %v", u, err)
	}
	o.Git(w.Dir, "add", "-A")
	o.Git(w.Dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "work")
	u, err = FindUnpushed(ctx, w, "")
	if err != nil || u != (Unpushed{Commits: 1}) || u.String("") != "1 commit not on any remote" {
		t.Fatalf("committed = %+v %q, %v", u, u.String(""), err)
	}
}

func TestPrepareVendors(t *testing.T) {
	ctx := context.Background()
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	o := gitorigin.New(t)
	o.Commit("main", "a module with a local dependency", map[string]string{
		"go.mod":        "module example.com/app\n\ngo 1.22\n\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => ./dep\n",
		"main.go":       "package main\n\nimport \"example.com/dep\"\n\nfunc main() { dep.Hello() }\n",
		"dep/go.mod":    "module example.com/dep\n\ngo 1.22\n",
		"dep/dep.go":    "package dep\n\nfunc Hello() {}\n",
		"dep/README.md": "local\n",
	})
	w := newWorktree(t, o, "eng-1-x")
	if err := Create(ctx, w); err != nil {
		t.Fatalf("create: %v", err)
	}

	if err := Prepare(ctx, w, false); err != nil {
		t.Fatalf("prepare without vendor: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w.Dir, "vendor")); !os.IsNotExist(err) {
		t.Fatalf("vendored without vendor set: %v", err)
	}
	if err := Prepare(ctx, w, true); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w.Dir, "vendor", "modules.txt")); err != nil {
		t.Errorf("no vendor/modules.txt: %v", err)
	}
}

func TestPrepareSkipsARepoThatIsNotAModule(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	w := newWorktree(t, o, "eng-1-x")
	if err := Create(ctx, w); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := Prepare(ctx, w, true); err != nil {
		t.Fatalf("prepare: %v", err)
	}
}

func TestPrepareFailsWithGosOutput(t *testing.T) {
	ctx := context.Background()
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	o := gitorigin.New(t)
	o.Commit("main", "a module with a missing dependency", map[string]string{
		"go.mod":  "module example.com/app\n\ngo 1.22\n\nrequire example.com/missing v1.0.0\n",
		"main.go": "package main\n\nimport _ \"example.com/missing\"\n\nfunc main() {}\n",
	})
	w := newWorktree(t, o, "eng-1-x")
	if err := Create(ctx, w); err != nil {
		t.Fatalf("create: %v", err)
	}
	err := Prepare(ctx, w, true)
	if err == nil || !strings.HasPrefix(err.Error(), "go mod vendor: ") {
		t.Fatalf("prepare: %v", err)
	}
}

func TestBranchName(t *testing.T) {
	tests := []struct {
		ticket, title, taskID, want string
	}{
		{"ENG-1", "Fix the thing", "t-1", "eng-1-fix-the-thing"},
		{"ENG-39204", "Config, worktrees, start and the concurrency cap", "t-1", "eng-39204-config-worktrees-start-and-the-concurrency-cap"},
		{"ENG-2", "A very long title that goes on and on well past the sixty character limit", "t-1", "eng-2-a-very-long-title-that-goes-on-and-on-well-past-the"},
		{"ENG-3", "Naïve: café → résumé!!", "t-1", "eng-3-na-ve-caf-r-sum"},
		{"ENG-4", "", "t-1", "eng-4"},
		{"", "Just a title", "t-g0xhsjzp", "just-a-title-t-g0xhsjzp"},
		{"", "A very long title that goes on and on well past the sixty character limit", "t-g0xhsjzp", "a-very-long-title-that-goes-on-and-on-well-past-t-g0xhsjzp"},
		{"", "!!", "t-g0xhsjzp", "t-g0xhsjzp"},
	}
	for _, tt := range tests {
		got := BranchName(tt.ticket, tt.title, tt.taskID)
		if got != tt.want {
			t.Errorf("BranchName(%q, %q, %q) = %q, want %q", tt.ticket, tt.title, tt.taskID, got, tt.want)
		}
		if len(got) > maxBranchLen {
			t.Errorf("BranchName(%q, %q, %q) is %d long", tt.ticket, tt.title, tt.taskID, len(got))
		}
	}
}

func TestRemoveRefusesTheMainCheckout(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	head := o.Head(o.Clone, "HEAD")
	for _, w := range []Worktree{
		{Repo: o.Clone, Dir: o.Clone, Branch: "main"},
		{Repo: o.Clone, Dir: o.Clone, Branch: "eng-1-x"},
	} {
		err := Remove(ctx, w)
		if err == nil || !strings.Contains(err.Error(), "is a main checkout") {
			t.Errorf("remove %+v: %v", w, err)
		}
	}
	if _, err := os.Stat(filepath.Join(o.Clone, "README.md")); err != nil {
		t.Fatalf("the main checkout lost its files: %v", err)
	}
	if got := o.Head(o.Clone, "HEAD"); got != head {
		t.Errorf("the main checkout's HEAD moved: %s", got)
	}
}

func TestRemoveRefusesTheMainCheckoutFromALinkedWorktree(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	w := newWorktree(t, o, "eng-1-x")
	if err := Create(ctx, w); err != nil {
		t.Fatalf("create: %v", err)
	}
	// Repo given as the linked worktree, Dir as the main checkout.
	err := Remove(ctx, Worktree{Repo: w.Dir, Dir: o.Clone, Branch: "eng-1-x"})
	if err == nil || !strings.Contains(err.Error(), "is a main checkout") {
		t.Errorf("remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(o.Clone, ".git", "HEAD")); err != nil {
		t.Fatalf("the main checkout's git dir is damaged: %v", err)
	}
}

func TestCreateRefusesTheMainCheckout(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	err := Create(ctx, Worktree{Repo: o.Clone, Dir: o.Clone, Branch: "eng-1-x"})
	if err == nil || !strings.Contains(err.Error(), "is a main checkout") {
		t.Errorf("create: %v", err)
	}
}

func TestAGitFailureDuringRemoveDeletesNothing(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	w := newWorktree(t, o, "eng-1-x")
	if err := Create(ctx, w); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := os.WriteFile(filepath.Join(w.Dir, "work.txt"), []byte("unsaved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The worktree still opens, but git's record of it no longer points
	// back, so `git worktree remove` refuses it.
	admin := o.Git(w.Dir, "rev-parse", "--path-format=absolute", "--git-dir")
	if err := os.WriteFile(filepath.Join(admin, "gitdir"), []byte(filepath.Join(t.TempDir(), "elsewhere", ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := Remove(ctx, w)
	if err == nil || !strings.HasPrefix(err.Error(), "git worktree: ") {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w.Dir, "work.txt")); err != nil {
		t.Errorf("a failed git remove deleted the worktree: %v", err)
	}
	if out := o.Git(o.Clone, "branch", "--list", "eng-1-x"); out == "" {
		t.Error("the branch was deleted although the worktree was not removed")
	}
}

func TestCreateDetachedAtOriginHeadThenBranchInPlace(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	latest := o.Commit("main", "after the clone", map[string]string{"new.txt": "x\n"})
	w := newWorktree(t, o, "")

	if err := CreateDetached(ctx, w); err != nil {
		t.Fatalf("create detached: %v", err)
	}
	if got := o.Git(w.Dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "HEAD" {
		t.Errorf("HEAD is on %s, want detached", got)
	}
	if got := o.Head(w.Dir, "HEAD"); got != latest {
		t.Errorf("based on %s, want origin/HEAD %s", got, latest)
	}
	if err := CreateDetached(ctx, w); err != nil {
		t.Errorf("create detached again: %v", err)
	}
	if err := os.WriteFile(filepath.Join(w.Dir, "work.txt"), []byte("chat work\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := CheckoutNewBranch(ctx, w.Dir, "eng-7-from-a-chat"); err != nil {
		t.Fatalf("check out a branch: %v", err)
	}
	if got := o.Git(w.Dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "eng-7-from-a-chat" {
		t.Errorf("branch: %s", got)
	}
	if _, err := os.Stat(filepath.Join(w.Dir, "work.txt")); err != nil {
		t.Errorf("the branch lost the chat's work: %v", err)
	}
	if upstream := o.Git(w.Dir, "for-each-ref", "--format=%(upstream)", "refs/heads/eng-7-from-a-chat"); upstream != "" {
		t.Errorf("the new branch tracks %q", upstream)
	}
	if err := CheckoutNewBranch(ctx, w.Dir, "eng-7-from-a-chat"); err == nil {
		t.Error("checked out an existing branch as a new one")
	}
	if err := CheckoutNewBranch(ctx, w.Dir, "-bad"); err == nil {
		t.Error("accepted a branch starting with '-'")
	}
}

func TestFindUnpushedCountsABranchSquashedOnMainAsLanded(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	w := newWorktree(t, o, "eng-1-land-it")
	if err := Create(ctx, w); err != nil {
		t.Fatal(err)
	}
	commit := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(w.Dir, name), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		o.Git(w.Dir, "add", "-A")
		o.Git(w.Dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", name)
	}
	commit("a.txt")
	commit("b.txt")
	base := o.Git(w.Dir, "rev-parse", "origin/main")
	squash := o.Git(w.Dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit-tree", "HEAD^{tree}", "-p", base, "-m", "ENG-1: land it")
	o.Git(w.Dir, "push", "-q", "origin", squash+":refs/heads/main")

	find := func(landed string) Unpushed {
		t.Helper()
		u, err := FindUnpushed(ctx, w, landed)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	if u := find(""); u != (Unpushed{Commits: 2}) {
		t.Errorf("without the landed commit: %+v, want the branch's 2 commits", u)
	}
	if u := find(squash); u.Any() {
		t.Errorf("landed as %s: %+v, want nothing unpushed", squash, u)
	}
	o.Git(w.Dir, "checkout", "-q", "--detach", squash)
	if u := find(squash); u.Any() {
		t.Errorf("detached at the landed commit: %+v", u)
	}
	o.Git(w.Dir, "checkout", "-q", "eng-1-land-it")
	commit("c.txt")
	if u := find(squash); u != (Unpushed{Commits: 3}) {
		t.Errorf("a commit after the land: %+v, want the branch's 3 commits", u)
	}
}

func TestRemoveADetachedWorktree(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	w := newWorktree(t, o, "")
	if err := CreateDetached(ctx, w); err != nil {
		t.Fatalf("create detached: %v", err)
	}
	if err := Remove(ctx, w); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(w.Dir); !os.IsNotExist(err) {
		t.Errorf("worktree dir still there: %v", err)
	}
	if err := Remove(ctx, w); err != nil {
		t.Errorf("remove again: %v", err)
	}
	if err := Create(ctx, w); err == nil {
		t.Error("Create made a worktree with no branch")
	}
}

func TestFindUnpushedSeesChangesAndCommitsNoRemoteHas(t *testing.T) {
	ctx := context.Background()
	o := gitorigin.New(t)
	w := newWorktree(t, o, "eng-1-fix-it")
	if err := Create(ctx, w); err != nil {
		t.Fatal(err)
	}
	find := func() Unpushed {
		t.Helper()
		u, err := FindUnpushed(ctx, w, "")
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	if u := find(); u.Any() {
		t.Errorf("a new worktree: %+v", u)
	}

	if err := os.WriteFile(filepath.Join(w.Dir, "new.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Dir, "README.md"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if u := find(); u != (Unpushed{Changes: 2}) || u.String(w.Branch) != "2 uncommitted changes" {
		t.Errorf("uncommitted: %+v %q", u, u.String(w.Branch))
	}

	o.Git(w.Dir, "add", "-A")
	o.Git(w.Dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "work")
	if u := find(); u != (Unpushed{Commits: 1}) || u.String(w.Branch) != "1 commit on eng-1-fix-it not on any remote" {
		t.Errorf("committed: %+v %q", u, u.String(w.Branch))
	}

	o.Git(w.Dir, "push", "-q", "origin", "eng-1-fix-it")
	if u := find(); u.Any() {
		t.Errorf("pushed: %+v", u)
	}

	o.Git(w.Dir, "checkout", "-q", "--detach")
	if err := os.WriteFile(filepath.Join(w.Dir, "detached.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	o.Git(w.Dir, "add", "-A")
	o.Git(w.Dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "detached work")
	if u := find(); u != (Unpushed{Commits: 1}) {
		t.Errorf("a commit on a detached HEAD: %+v", u)
	}
	o.Git(w.Dir, "checkout", "-q", "eng-1-fix-it")

	if err := Remove(ctx, w); err != nil {
		t.Fatal(err)
	}
	if u := find(); u.Any() {
		t.Errorf("removed: %+v", u)
	}
}
