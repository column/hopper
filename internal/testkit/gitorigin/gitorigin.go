// Package gitorigin gives a test a bare repository to use as origin and a
// clone of it, both in temp directories. Nothing touches the network or the
// user's git config.
package gitorigin

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type Origin struct {
	t testing.TB
	// Bare is origin's path; its default branch is main.
	Bare string
	// Clone is a clone of origin, the "main checkout" a daemon config names.
	Clone string
	// work is a second clone the test commits through, so Clone only sees
	// origin's changes after a fetch.
	work string
}

// New makes origin with one commit on main and clones it. It sets the git
// environment for the whole test, so it cannot be used with t.Parallel
// unless the package's TestMain called Isolate.
func New(t testing.TB) *Origin {
	t.Helper()
	isolate(t)
	dir := t.TempDir()
	o := &Origin{
		t:     t,
		Bare:  filepath.Join(dir, "origin.git"),
		Clone: filepath.Join(dir, "clone"),
		work:  filepath.Join(dir, "work"),
	}
	o.Git(dir, "init", "--quiet", "--bare", "--initial-branch=main", o.Bare)
	o.Git(dir, "clone", "--quiet", o.Bare, o.work)
	o.Git(o.work, "symbolic-ref", "HEAD", "refs/heads/main")
	if err := os.WriteFile(filepath.Join(o.work, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write README.md: %v", err)
	}
	o.Git(o.work, "add", "--all")
	o.Git(o.work, "commit", "--quiet", "-m", "initial")
	o.Git(o.work, "push", "--quiet", "origin", "main")
	o.Git(dir, "clone", "--quiet", o.Bare, o.Clone)
	return o
}

var gitEnv = map[string]string{
	"GIT_CONFIG_GLOBAL":   os.DevNull,
	"GIT_CONFIG_NOSYSTEM": "1",
	"GIT_AUTHOR_NAME":     "hopper test",
	"GIT_AUTHOR_EMAIL":    "test@hopper.invalid",
	"GIT_COMMITTER_NAME":  "hopper test",
	"GIT_COMMITTER_EMAIL": "test@hopper.invalid",
}

var processIsolated bool

// Isolate sets the git environment for the rest of the run, so tests that
// call New can run in parallel. Call it from TestMain.
func Isolate() error {
	for k, v := range gitEnv {
		if err := os.Setenv(k, v); err != nil {
			return fmt.Errorf("set %s: %w", k, err)
		}
	}
	processIsolated = true
	return nil
}

func isolate(t testing.TB) {
	t.Helper()
	if processIsolated {
		return
	}
	for k, v := range gitEnv {
		t.Setenv(k, v)
	}
}

// Commit writes files on branch and pushes it to origin, creating the branch
// from main when it is new. It returns the new commit.
func (o *Origin) Commit(branch, msg string, files map[string]string) string {
	o.t.Helper()
	if o.has("refs/remotes/origin/" + branch) {
		o.Git(o.work, "checkout", "--quiet", "-B", branch, "origin/"+branch)
	} else if o.has("refs/heads/" + branch) {
		o.Git(o.work, "checkout", "--quiet", branch)
	} else {
		o.Git(o.work, "checkout", "--quiet", "-b", branch)
	}
	for name, body := range files {
		path := filepath.Join(o.work, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			o.t.Fatalf("make %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			o.t.Fatalf("write %s: %v", path, err)
		}
	}
	o.Git(o.work, "add", "--all")
	o.Git(o.work, "commit", "--quiet", "--allow-empty", "-m", msg)
	o.Git(o.work, "push", "--quiet", "origin", branch)
	o.Git(o.work, "checkout", "--quiet", "main")
	return o.Head(o.Bare, "refs/heads/"+branch)
}

// Head returns the commit ref points at in the repository at dir.
func (o *Origin) Head(dir, ref string) string {
	o.t.Helper()
	return o.Git(dir, "rev-parse", "--verify", ref+"^{commit}")
}

// Git runs git in dir and fails the test if it fails.
func (o *Origin) Git(dir string, args ...string) string {
	o.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		o.t.Fatalf("git %s in %s: %s: %v", strings.Join(args, " "), dir, out, err)
	}
	return strings.TrimSpace(string(out))
}

func (o *Origin) has(ref string) bool {
	cmd := exec.Command("git", "show-ref", "--verify", "--quiet", ref)
	cmd.Dir = o.work
	return cmd.Run() == nil
}
