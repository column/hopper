// Package gh is hopper's one wrapper for the GitHub CLI. Every call goes
// through Runner, so a test or a scratch daemon can put a fake gh on PATH.
package gh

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

// Timeout bounds one gh command.
const Timeout = 30 * time.Second

// ErrRateLimit is GitHub refusing a call because the token is over its
// primary or secondary rate limit. Callers back off rather than retry.
var ErrRateLimit = errors.New("github rate limit exceeded")

// Runner runs gh. Stdout is returned; a failure is an *Error.
type Runner interface {
	Run(ctx context.Context, dir string, args ...string) ([]byte, error)
}

// Error is a gh command that failed. It matches ErrRateLimit when gh said
// the rate limit was hit.
type Error struct {
	Args   []string
	Stdout []byte
	Stderr string
	Err    error
}

func (e *Error) Error() string {
	sub := strings.Join(e.Args[:min(2, len(e.Args))], " ")
	if e.Stderr == "" {
		return fmt.Sprintf("gh %s: %v", sub, e.Err)
	}
	return fmt.Sprintf("gh %s: %s: %v", sub, e.Stderr, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

func (e *Error) Is(target error) bool {
	return target == ErrRateLimit && IsRateLimitText(e.Stderr)
}

// IsRateLimitText reports whether gh or GitHub said the rate limit was hit.
func IsRateLimitText(s string) bool {
	l := strings.ToLower(s)
	return strings.Contains(l, "rate limit") || strings.Contains(l, "ratelimited") || strings.Contains(l, "abuse detection")
}

// CLI runs the gh on PATH, or Path when set.
type CLI struct {
	Path string
}

func (c CLI) Run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	name := c.Path
	if name == "" {
		name = "gh"
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = fmt.Errorf("%w (after %s)", ctx.Err(), Timeout)
		}
		return stdout.Bytes(), &Error{Args: args, Stdout: stdout.Bytes(), Stderr: strings.TrimSpace(stderr.String()), Err: err}
	}
	return stdout.Bytes(), nil
}
