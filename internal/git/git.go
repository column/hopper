// Package git runs git. Every call goes through Run, which sets the working
// directory and a timeout, never prompts, and puts git's output in the error.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Timeout bounds one git command. A fetch of a large repo is the slowest.
const Timeout = 5 * time.Minute

// ErrNoOriginHead is returned when origin has no default branch to base on.
var ErrNoOriginHead = errors.New("origin has no HEAD")

// ErrNotOnOriginHead is returned for a commit origin's default branch does
// not have.
var ErrNotOnOriginHead = errors.New("not on origin's default branch")

// Run runs git in dir and returns its standard output. A failure is
// "git <subcmd>: <output>: <err>".
func Run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return run(ctx, dir, nil, args...)
}

func run(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	return runInput(ctx, dir, env, nil, args...)
}

func runInput(ctx context.Context, dir string, env []string, stdin []byte, args ...string) ([]byte, error) {
	if len(args) == 0 {
		return nil, errors.New("git: no subcommand")
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"), env...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		out := strings.TrimSpace(stderr.String() + "\n" + stdout.String())
		return stdout.Bytes(), fmt.Errorf("git %s: %s: %w", args[0], out, err)
	}
	return stdout.Bytes(), nil
}

// Output is Run with the output trimmed.
func Output(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := Run(ctx, dir, args...)
	return strings.TrimSpace(string(out)), err
}

// RefExists reports whether ref (a full name, refs/heads/x) exists in dir.
func RefExists(ctx context.Context, dir, ref string) (bool, error) {
	_, err := Run(ctx, dir, "show-ref", "--verify", "--quiet", ref)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

// IsAncestor reports whether commit a is b or one of its ancestors: whether
// b contains a. A commit dir does not have is an error.
func IsAncestor(ctx context.Context, dir, a, b string) (bool, error) {
	_, err := Run(ctx, dir, "merge-base", "--is-ancestor", a, b)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

// Fetch updates origin's refs, dropping ones deleted there.
func Fetch(ctx context.Context, dir string) error {
	_, err := Run(ctx, dir, "fetch", "--prune", "origin")
	return err
}

// OriginHead returns the commit origin/HEAD points at. When the clone never
// recorded origin's default branch, it asks origin once.
func OriginHead(ctx context.Context, dir string) (string, error) {
	const ref = "refs/remotes/origin/HEAD"
	ok, err := RefExists(ctx, dir, ref)
	if err != nil {
		return "", err
	}
	if !ok {
		if _, err := Run(ctx, dir, "remote", "set-head", "origin", "--auto"); err != nil {
			return "", fmt.Errorf("%w: %w", ErrNoOriginHead, err)
		}
	}
	return Output(ctx, dir, "rev-parse", "--verify", ref+"^{commit}")
}

// OnOriginHead fetches origin and returns the full ID of the commit rev
// names, once origin's default branch has it.
func OnOriginHead(ctx context.Context, dir, rev string) (string, error) {
	if strings.HasPrefix(rev, "-") {
		return "", fmt.Errorf("%q is not a commit", rev)
	}
	if err := Fetch(ctx, dir); err != nil {
		return "", err
	}
	sha, err := Output(ctx, dir, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("%s is not a commit in %s after a fetch: %w", rev, dir, err)
	}
	head, err := OriginHead(ctx, dir)
	if err != nil {
		return "", err
	}
	_, err = Run(ctx, dir, "merge-base", "--is-ancestor", sha, head)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", fmt.Errorf("%s: %w", sha, ErrNotOnOriginHead)
	}
	if err != nil {
		return "", err
	}
	return sha, nil
}

// HasChanges reports whether the checkout at dir differs from origin's
// default branch: a changed or untracked file, or a commit origin/HEAD does
// not have.
func HasChanges(ctx context.Context, dir string) (bool, error) {
	if dirty, err := Uncommitted(ctx, dir); err != nil || dirty {
		return dirty, err
	}
	base, err := OriginHead(ctx, dir)
	if err != nil {
		return false, err
	}
	ahead, err := Output(ctx, dir, "rev-list", "--count", base+"..HEAD")
	if err != nil {
		return false, err
	}
	return ahead != "0", nil
}

// DiffFromBase is the checkout at dir against where it left origin's default
// branch: committed, staged, unstaged and untracked (not ignored) changes, as
// one unified diff. The work is staged in a copy of the checkout's index, so
// its own index is left alone and a file it stages with add -f is kept.
func DiffFromBase(ctx context.Context, dir string) ([]byte, error) {
	head, err := OriginHead(ctx, dir)
	if err != nil {
		return nil, err
	}
	base, err := Output(ctx, dir, "merge-base", head, "HEAD")
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "hopper-diff")
	if err != nil {
		return nil, fmt.Errorf("make a scratch index: %w", err)
	}
	defer os.RemoveAll(tmp)
	scratch := filepath.Join(tmp, "index")
	env := []string{"GIT_INDEX_FILE=" + scratch}
	if err := copyIndex(ctx, dir, scratch); err != nil {
		return nil, err
	}
	if _, err := run(ctx, dir, env, "add", "--all"); err != nil {
		return nil, err
	}
	return run(ctx, dir, env, "diff", "--cached", "--no-color", "--no-ext-diff", "--no-textconv", base)
}

// PatchID is `git patch-id --stable` of DiffFromBase: the same for the same
// change, committed or not and whatever commit of origin's default branch it
// sits on, and different once the change is. No change is "".
func PatchID(ctx context.Context, dir string) (string, error) {
	diff, err := DiffFromBase(ctx, dir)
	if err != nil {
		return "", err
	}
	return PatchIDOf(ctx, dir, diff)
}

// PatchIDOf is `git patch-id --stable` of a diff DiffFromBase gave.
func PatchIDOf(ctx context.Context, dir string, diff []byte) (string, error) {
	if len(diff) == 0 {
		return "", nil
	}
	out, err := runInput(ctx, dir, nil, diff, "patch-id", "--stable")
	if err != nil {
		return "", err
	}
	id, _, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	return id, nil
}

// CommitPatchID is `git patch-id --stable` of commit's own change, which is
// PatchID's of the work it was squashed from.
func CommitPatchID(ctx context.Context, dir, commit string) (string, error) {
	if strings.HasPrefix(commit, "-") {
		return "", fmt.Errorf("%q is not a commit", commit)
	}
	diff, err := run(ctx, dir, nil, "show", "--format=", "--no-color", "--no-ext-diff", "--no-textconv", "--end-of-options", commit)
	if err != nil || len(diff) == 0 {
		return "", err
	}
	out, err := runInput(ctx, dir, nil, diff, "patch-id", "--stable")
	if err != nil {
		return "", err
	}
	id, _, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	return id, nil
}

// ChangedFiles are the files the commits on HEAD change since it left
// origin's default branch.
func ChangedFiles(ctx context.Context, dir string) ([]string, error) {
	head, err := OriginHead(ctx, dir)
	if err != nil {
		return nil, err
	}
	base, err := Output(ctx, dir, "merge-base", head, "HEAD")
	if err != nil {
		return nil, err
	}
	out, err := Run(ctx, dir, "diff", "--name-only", "-z", "--no-renames", base, "HEAD")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// copyIndex copies the checkout's index to scratch, or starts scratch from
// HEAD when the checkout has none yet.
func copyIndex(ctx context.Context, dir, scratch string) error {
	path, err := Output(ctx, dir, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		_, err = run(ctx, dir, []string{"GIT_INDEX_FILE=" + scratch}, "read-tree", "HEAD")
		return err
	}
	if err != nil {
		return fmt.Errorf("read the index: %w", err)
	}
	if err := os.WriteFile(scratch, data, 0o600); err != nil {
		return fmt.Errorf("copy the index: %w", err)
	}
	return nil
}

// ValidBranch checks name is a valid branch name.
func ValidBranch(ctx context.Context, name string) error {
	if strings.HasPrefix(name, "-") {
		return fmt.Errorf("branch %q starts with '-'", name)
	}
	_, err := Run(ctx, "", "check-ref-format", "--branch", name)
	return err
}

// ChangedSince reports whether the checkout at dir changed at or after since:
// HEAD moved (a commit, rebase, reset or checkout), or a changed or untracked
// file, or the directory of a deleted one, was modified.
func ChangedSince(ctx context.Context, dir string, since time.Time) (bool, error) {
	moved, err := Output(ctx, dir, "log", "-g", "-1", "--date=unix", "--format=%gd", "HEAD")
	if err != nil {
		return false, err
	}
	if at, ok := strings.CutPrefix(moved, "HEAD@{"); ok {
		secs, err := strconv.ParseInt(strings.TrimSuffix(at, "}"), 10, 64)
		if err != nil {
			return false, fmt.Errorf("read HEAD's reflog time %q: %w", moved, err)
		}
		if !time.Unix(secs, 0).Before(since.Truncate(time.Second)) {
			return true, nil
		}
	}
	status, err := Run(ctx, dir, "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return false, err
	}
	entries := strings.Split(string(status), "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		if e[0] == 'R' || e[0] == 'C' {
			i++ // the entry after a rename or copy is its source
		}
		path := filepath.Join(dir, e[3:])
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			info, err = os.Lstat(filepath.Dir(path))
		}
		if err != nil {
			return false, fmt.Errorf("stat %s: %w", path, err)
		}
		if !info.ModTime().Before(since) {
			return true, nil
		}
	}
	return false, nil
}
