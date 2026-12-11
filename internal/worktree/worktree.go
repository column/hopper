// Package worktree makes, prepares and removes the git worktree a task works
// in. Ported from tape's internal/worktree, with contexts and value types.
package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/column/hopper/internal/git"
)

// Worktree is one task's checkout of a repo.
type Worktree struct {
	// Repo is the main checkout, whose origin the branch is based on.
	Repo string
	// Dir is where the worktree goes.
	Dir    string
	Branch string
}

const (
	vendorTimeout = 10 * time.Minute
	maxBranchLen  = 60
)

// Create makes the worktree on Branch. A directory that is already a worktree
// is reused as it is. Otherwise origin is fetched and the branch is the local
// one if it exists, else origin's, else a new one at origin/HEAD.
func Create(ctx context.Context, w Worktree) error {
	if err := w.check(); err != nil {
		return err
	}
	reused, err := existing(ctx, w)
	if err != nil || reused {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(w.Dir), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(w.Dir), err)
	}
	if err := git.Fetch(ctx, w.Repo); err != nil {
		return err
	}
	local, err := git.RefExists(ctx, w.Repo, "refs/heads/"+w.Branch)
	if err != nil {
		return err
	}
	if local {
		_, err := git.Run(ctx, w.Repo, "worktree", "add", "--quiet", w.Dir, w.Branch)
		return err
	}
	remote, err := git.RefExists(ctx, w.Repo, "refs/remotes/origin/"+w.Branch)
	if err != nil {
		return err
	}
	if remote {
		_, err := git.Run(ctx, w.Repo, "worktree", "add", "--quiet", "--track", "-b", w.Branch, w.Dir, "origin/"+w.Branch)
		return err
	}
	base, err := git.OriginHead(ctx, w.Repo)
	if err != nil {
		return err
	}
	_, err = git.Run(ctx, w.Repo, "worktree", "add", "--quiet", "--no-track", "-b", w.Branch, w.Dir, base)
	return err
}

// CreateDetached makes a worktree with no branch, its HEAD detached at
// origin/HEAD after a fetch, as a chat works in. Branch is not used. A
// directory that is already a worktree is reused as it is.
func CreateDetached(ctx context.Context, w Worktree) error {
	if err := w.checkPaths(); err != nil {
		return err
	}
	reused, err := existing(ctx, w)
	if err != nil || reused {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(w.Dir), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(w.Dir), err)
	}
	if err := git.Fetch(ctx, w.Repo); err != nil {
		return err
	}
	base, err := git.OriginHead(ctx, w.Repo)
	if err != nil {
		return err
	}
	_, err = git.Run(ctx, w.Repo, "worktree", "add", "--quiet", "--detach", w.Dir, base)
	return err
}

// CheckoutNewBranch makes branch at the worktree's HEAD and checks it out in
// place, keeping whatever the worktree has changed. A branch of that name
// that exists already is an error.
func CheckoutNewBranch(ctx context.Context, dir, branch string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("worktree dir %q is not an absolute path", dir)
	}
	if err := git.ValidBranch(ctx, branch); err != nil {
		return fmt.Errorf("branch %q is not a valid branch name", branch)
	}
	_, err := git.Run(ctx, dir, "switch", "--quiet", "--no-track", "-c", branch)
	return err
}

// existing reports whether Dir is already a linked worktree of Repo. A
// directory that is something else is an error rather than something to use
// or delete.
func existing(ctx context.Context, w Worktree) (bool, error) {
	if _, err := os.Stat(w.Dir); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("stat %s: %w", w.Dir, err)
	}
	if err := linkedWorktreeOf(ctx, w.Repo, w.Dir); err != nil {
		return false, fmt.Errorf("%w; move it aside to start here", err)
	}
	return true, nil
}

// linkedWorktreeOf checks dir is a linked worktree, not a main checkout, of
// the repository repo belongs to. In a linked worktree .git is a file and the
// git dir differs from the common dir; in a main checkout they are the same.
func linkedWorktreeOf(ctx context.Context, repo, dir string) error {
	info, err := os.Lstat(filepath.Join(dir, ".git"))
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s is not a git worktree", dir)
	}
	if err != nil {
		return fmt.Errorf("stat %s: %w", filepath.Join(dir, ".git"), err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is a main checkout, not a linked worktree", dir)
	}
	gitDir, common, err := gitDirs(ctx, dir)
	if err != nil {
		return err
	}
	if gitDir == common {
		return fmt.Errorf("%s is a main checkout, not a linked worktree", dir)
	}
	_, repoCommon, err := gitDirs(ctx, repo)
	if err != nil {
		return err
	}
	if common != repoCommon {
		return fmt.Errorf("%s is a worktree of another repository than %s", dir, repo)
	}
	return nil
}

func gitDirs(ctx context.Context, dir string) (gitDir, common string, err error) {
	out, err := git.Output(ctx, dir, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
	if err != nil {
		return "", "", err
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 2 {
		return "", "", fmt.Errorf("git rev-parse in %s: unexpected output %q", dir, out)
	}
	if gitDir, err = filepath.EvalSymlinks(lines[0]); err != nil {
		return "", "", fmt.Errorf("resolve %s: %w", lines[0], err)
	}
	if common, err = filepath.EvalSymlinks(lines[1]); err != nil {
		return "", "", fmt.Errorf("resolve %s: %w", lines[1], err)
	}
	return gitDir, common, nil
}

// Prepare readies a made worktree for an agent: with vendor set, it runs
// `go mod vendor` when the worktree is a Go module.
func Prepare(ctx context.Context, w Worktree, vendor bool) error {
	if !vendor {
		return nil
	}
	if _, err := os.Stat(filepath.Join(w.Dir, "go.mod")); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("stat go.mod: %w", err)
	}
	return goModVendor(ctx, w.Dir)
}

func goModVendor(ctx context.Context, dir string) error {
	ctx, cancel := context.WithTimeout(ctx, vendorTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "mod", "vendor")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("go mod vendor: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// Remove removes the worktree and its local branch, or only the worktree when
// Branch is empty, as for a chat's, whatever work in them is unpushed. Either
// one already gone counts as removed, and a directory left with no .git is
// cleared away, so callers pass only a directory hopper made. The branch on
// origin is left alone.
func Remove(ctx context.Context, w Worktree) error {
	check := w.check
	if w.Branch == "" {
		check = w.checkPaths
	}
	if err := check(); err != nil {
		return err
	}
	if err := removeDir(ctx, w); err != nil {
		return err
	}
	if _, err := git.Run(ctx, w.Repo, "worktree", "prune"); err != nil {
		return err
	}
	if w.Branch == "" {
		return nil
	}
	return deleteBranch(ctx, w.Repo, w.Branch)
}

// Unpushed is work in a worktree that removing it would lose: changed or
// untracked files, and commits on its branch that no remote ref has.
type Unpushed struct {
	Changes int
	Commits int
}

func (u Unpushed) Any() bool { return u.Changes > 0 || u.Commits > 0 }

// String says what is unpushed, as "3 uncommitted changes and 2 commits on
// eng-1-x not on any remote", or "... 2 commits not on any remote" for a
// detached worktree's.
func (u Unpushed) String(branch string) string {
	var parts []string
	if u.Changes > 0 {
		parts = append(parts, plural(u.Changes, "uncommitted change"))
	}
	switch {
	case u.Commits > 0 && branch == "":
		parts = append(parts, plural(u.Commits, "commit")+" not on any remote")
	case u.Commits > 0:
		parts = append(parts, fmt.Sprintf("%s on %s not on any remote", plural(u.Commits, "commit"), branch))
	}
	return strings.Join(parts, " and ")
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// FindUnpushed reports what Remove would lose. A worktree or branch already
// gone has nothing left to lose. With Branch empty, as for a chat's detached
// worktree, only the worktree is looked at. landed, when set, is a commit the
// work was squashed into on a remote: a head with its tree is landed, not
// unpushed.
func FindUnpushed(ctx context.Context, w Worktree, landed string) (Unpushed, error) {
	check := w.check
	if w.Branch == "" {
		check = w.checkPaths
	}
	if err := check(); err != nil {
		return Unpushed{}, err
	}
	var u Unpushed
	var heads []string
	dir := w.Repo
	if _, err := os.Stat(filepath.Join(w.Dir, ".git")); err == nil {
		status, err := git.Output(ctx, w.Dir, "status", "--porcelain", "--untracked-files=all")
		if err != nil {
			return Unpushed{}, fmt.Errorf("look for uncommitted changes in %s: %w", w.Dir, err)
		}
		if status != "" {
			u.Changes = len(strings.Split(status, "\n"))
		}
		heads = append(heads, "HEAD")
		dir = w.Dir
	} else if !errors.Is(err, os.ErrNotExist) {
		return Unpushed{}, fmt.Errorf("stat %s: %w", w.Dir, err)
	} else if u.Changes, err = countFiles(w.Dir); err != nil {
		return Unpushed{}, err
	}
	if w.Branch != "" {
		ok, err := git.RefExists(ctx, w.Repo, "refs/heads/"+w.Branch)
		if err != nil {
			return Unpushed{}, err
		}
		if ok {
			heads = append(heads, "refs/heads/"+w.Branch)
		}
	}
	if landed != "" {
		var err error
		if heads, err = withoutLanded(ctx, dir, heads, landed); err != nil {
			return Unpushed{}, err
		}
	}
	if len(heads) == 0 {
		return u, nil
	}
	count, err := git.Output(ctx, dir, append(append([]string{"rev-list", "--count"}, heads...), "--not", "--remotes")...)
	if err != nil {
		return Unpushed{}, fmt.Errorf("look for unpushed commits on %s: %w", w.Branch, err)
	}
	if u.Commits, err = strconv.Atoi(count); err != nil {
		return Unpushed{}, fmt.Errorf("count unpushed commits on %s: %q", w.Branch, count)
	}
	return u, nil
}

// countFiles counts what is left in a directory with no .git, which Remove
// deletes with no git to say whether it was pushed.
func countFiles(dir string) (int, error) {
	n := 0
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			n++
		}
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("look for files left in %s: %w", dir, err)
	}
	return n, nil
}

// withoutLanded drops the heads whose tree is landed's.
func withoutLanded(ctx context.Context, dir string, heads []string, landed string) ([]string, error) {
	tree, err := git.Output(ctx, dir, "rev-parse", "--verify", "--end-of-options", landed+"^{tree}")
	if err != nil {
		return nil, fmt.Errorf("read the tree of landed commit %s: %w", landed, err)
	}
	var kept []string
	for _, h := range heads {
		got, err := git.Output(ctx, dir, "rev-parse", "--verify", "--end-of-options", h+"^{tree}")
		if err != nil {
			return nil, fmt.Errorf("read the tree of %s: %w", h, err)
		}
		if got != tree {
			kept = append(kept, h)
		}
	}
	return kept, nil
}

func removeDir(ctx context.Context, w Worktree) error {
	if _, err := os.Stat(w.Dir); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("stat %s: %w", w.Dir, err)
	}
	// A directory with no .git is what a remove or create cut short leaves;
	// tape clears it away too.
	if _, err := os.Lstat(filepath.Join(w.Dir, ".git")); errors.Is(err, os.ErrNotExist) {
		return removeAllWithRetry(ctx, w.Dir)
	}
	if err := linkedWorktreeOf(ctx, w.Repo, w.Dir); err != nil {
		return fmt.Errorf("%w; not removing it", err)
	}
	_, gitErr := git.Run(ctx, w.Repo, "worktree", "remove", "--force", "--force", w.Dir)
	if _, err := os.Stat(w.Dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	// git deletes the .git file with the rest of the tree, then the directory.
	// An agent's hook can write a file in between, which fails that last
	// rmdir and leaves a shell with no .git. Only that shell is finished off;
	// a directory that still has .git is left alone, whatever git said.
	if _, err := os.Lstat(filepath.Join(w.Dir, ".git")); !errors.Is(err, os.ErrNotExist) {
		if gitErr != nil {
			return gitErr
		}
		return fmt.Errorf("%s is still a worktree after git worktree remove", w.Dir)
	}
	if err := removeAllWithRetry(ctx, w.Dir); err != nil {
		return errors.Join(gitErr, fmt.Errorf("remove what is left of %s: %w", w.Dir, err))
	}
	return nil
}

func removeAllWithRetry(ctx context.Context, dir string) error {
	var err error
	for range 5 {
		if err = os.RemoveAll(dir); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return err
}

func deleteBranch(ctx context.Context, repo, branch string) error {
	ok, err := git.RefExists(ctx, repo, "refs/heads/"+branch)
	if err != nil || !ok {
		return err
	}
	_, err = git.Run(ctx, repo, "branch", "-D", branch)
	return err
}

func (w Worktree) check() error {
	if err := w.checkPaths(); err != nil {
		return err
	}
	if w.Branch == "" || strings.HasPrefix(w.Branch, "-") {
		return fmt.Errorf("worktree branch %q is not a branch name", w.Branch)
	}
	return nil
}

func (w Worktree) checkPaths() error {
	switch {
	case !filepath.IsAbs(w.Repo):
		return fmt.Errorf("worktree repo %q is not an absolute path", w.Repo)
	case !filepath.IsAbs(w.Dir):
		return fmt.Errorf("worktree dir %q is not an absolute path", w.Dir)
	}
	return nil
}

// BranchName makes a branch from a ticket and a title: "eng-1-fix-the-thing",
// cut at a word to at most 60 characters. Without a ticket the task ID ends it,
// "fix-the-thing-task_2JxZ…", so two tasks with one title get two branches.
// The ID goes in as it is: a slug would lowercase its KSUID.
func BranchName(ticket, title, taskID string) string {
	if ticket != "" {
		return withWords(slug(ticket), title, maxBranchLen)
	}
	id := taskID
	name := withWords("", title, maxBranchLen-len(id)-1)
	if name == "" {
		return id
	}
	return name + "-" + id
}

func withWords(name, title string, limit int) string {
	for word := range strings.SplitSeq(slug(title), "-") {
		if word == "" || len(name)+1+len(word) > limit {
			break
		}
		if name == "" {
			name = word
			continue
		}
		name += "-" + word
	}
	return name
}

func slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
			continue
		}
		dash = true
	}
	return b.String()
}
