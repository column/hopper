package session

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/column/hopper/internal/harness"
)

// Claude Code keeps a worktree's trust on its repository's main checkout:
// "Yes, I trust this folder and its repository" in ~/worktrees/column/ENG-39256
// wrote hasTrustDialogAccepted for ~/column. hopper writes the same, and only
// for the repos in its config.
func TestTrustIsWrittenOnlyInsideTheConfiguredRepos(t *testing.T) {
	ctx := context.Background()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	repo, worktree := filepath.Join(base, "column"), filepath.Join(base, "worktrees", "ENG-1")
	other, otherWorktree := filepath.Join(base, "other"), filepath.Join(base, "worktrees", "other-1")
	plain := filepath.Join(base, "scratch")
	for _, r := range []struct{ repo, wt string }{{repo, worktree}, {other, otherWorktree}} {
		git("init", "-q", r.repo)
		git("-C", r.repo, "commit", "-q", "--allow-empty", "-m", "first")
		git("-C", r.repo, "worktree", "add", "-q", r.wt)
	}
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	claude, err := harness.Lookup(harness.Claude)
	if err != nil {
		t.Fatal(err)
	}

	r := NewTmuxRunner(nil, t.TempDir(), "hopper").WithRepos([]string{repo})
	for _, dir := range []string{worktree, otherWorktree, plain, other} {
		if err := r.trustFolders(ctx, claude, dir, ""); err != nil {
			t.Fatalf("trust %s: %v", dir, err)
		}
	}

	data, err := os.ReadFile(filepath.Join(config, ".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Projects map[string]struct {
			HasTrustDialogAccepted bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	var trusted []string
	for dir, p := range got.Projects {
		if p.HasTrustDialogAccepted {
			trusted = append(trusted, dir)
		}
	}
	slices.Sort(trusted)
	if want := []string{repo, worktree}; !slices.Equal(trusted, want) {
		t.Errorf("trusted %q, want only the configured repo's worktree and its main checkout %q", trusted, want)
	}
}
