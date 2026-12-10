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
	"strings"
	"time"
)

// Timeout bounds one git command. A fetch of a large repo is the slowest.
const Timeout = 5 * time.Minute

// ErrNoOriginHead is returned when origin has no default branch to base on.
var ErrNoOriginHead = errors.New("origin has no HEAD")

// Run runs git in dir and returns its standard output. A failure is
// "git <subcmd>: <output>: <err>".
func Run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if len(args) == 0 {
		return nil, errors.New("git: no subcommand")
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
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

// HasChanges reports whether the checkout at dir differs from origin's
// default branch: a changed or untracked file, or a commit origin/HEAD does
// not have.
func HasChanges(ctx context.Context, dir string) (bool, error) {
	status, err := Output(ctx, dir, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return false, err
	}
	if status != "" {
		return true, nil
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

// ValidBranch checks name is a valid branch name.
func ValidBranch(ctx context.Context, name string) error {
	if strings.HasPrefix(name, "-") {
		return fmt.Errorf("branch %q starts with '-'", name)
	}
	_, err := Run(ctx, "", "check-ref-format", "--branch", name)
	return err
}
