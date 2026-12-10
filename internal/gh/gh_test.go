package gh

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func script(t *testing.T, body string) CLI {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return CLI{Path: path}
}

func TestRun(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	out, err := script(t, `echo "$PWD|$GH_PROMPT_DISABLED|$*"`).Run(ctx, dir, "pr", "view", "1")
	if err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(dir)
	if got := strings.TrimSpace(string(out)); got != resolved+"|1|pr view 1" && got != dir+"|1|pr view 1" {
		t.Errorf("stdout = %q", got)
	}
}

func TestRunFailure(t *testing.T) {
	ctx := context.Background()
	_, err := script(t, `echo '{"partial":true}'; echo "no pull requests found" >&2; exit 1`).Run(ctx, "", "pr", "view", "x")
	var ghErr *Error
	if !errors.As(err, &ghErr) {
		t.Fatalf("err = %v, want *Error", err)
	}
	if ghErr.Stderr != "no pull requests found" || !strings.Contains(string(ghErr.Stdout), "partial") {
		t.Errorf("err = %+v", ghErr)
	}
	if !strings.HasPrefix(err.Error(), "gh pr view: no pull requests found: exit status 1") {
		t.Errorf("message = %q", err)
	}
	if errors.Is(err, ErrRateLimit) {
		t.Error("a missing PR reads as a rate limit")
	}

	_, err = script(t, `echo "API rate limit exceeded for user ID 1." >&2; exit 1`).Run(ctx, "", "api", "graphql")
	if !errors.Is(err, ErrRateLimit) {
		t.Errorf("err = %v, want ErrRateLimit", err)
	}
}
