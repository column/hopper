package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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
