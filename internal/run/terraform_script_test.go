package run

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeTerraform stands in for terraform: init writes the backend file the
// test names, as terraform does for a root with a backend block, and apply
// says it applied.
const fakeTerraform = `#!/bin/sh
case $1 in
init)
	mkdir -p .terraform
	if [ -n "$FAKE_BACKEND" ]; then printf '%s' "$FAKE_BACKEND" > .terraform/terraform.tfstate; fi
	;;
apply) echo "fake: applied as ${AWS_PROFILE:-default}" ;;
esac
`

// scriptRepo makes ~/column, a clone with one terraform root, as the
// bastion has it, and returns HOME and the commit.
func scriptRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	origin := filepath.Join(dir, "origin.git")
	git("init", "-q", "--bare", origin)
	repo := filepath.Join(home, "column")
	git("clone", "-q", origin, repo)
	root := filepath.Join(repo, "terraform", "scratch")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.tf"), []byte(`resource "terraform_data" "x" {}`), 0o600); err != nil {
		t.Fatal(err)
	}
	git("-C", repo, "add", "-A")
	git("-C", repo, "commit", "-qm", "root")
	git("-C", repo, "push", "-q", "origin", "HEAD:main")
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "terraform"), []byte(fakeTerraform), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return home, git("-C", repo, "rev-parse", "HEAD")
}

func TestAnApplyNeedsStateThatOutlivesTheBastion(t *testing.T) {
	home, ref := scriptRepo(t)
	tests := []struct {
		name    string
		backend string
		refused string
	}{
		{"no backend block", "", "has no backend block"},
		{"local state in the checkout", `{"backend": {"type": "local", "config": {"path": "state/x.tfstate"}}}`, "keeps local state"},
		{"local state outside the checkout", `{"backend": {"type": "local", "config": {"path": "/tmp/hopper-x.tfstate"}}}`, "keeps local state"},
		{"s3", `{"backend": {"type": "s3", "config": {"bucket": "b", "key": "k"}}}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			work := t.TempDir()
			if err := os.WriteFile(filepath.Join(work, TerraformScript), terraformScript, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(work, PlanFile), []byte("plan"), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", TerraformScript, TerraformApply, ref, "terraform/scratch", "prod", "sha")
			cmd.Dir = work
			cmd.Env = append(os.Environ(), "HOME="+home, "FAKE_BACKEND="+tt.backend)
			out, err := cmd.CombinedOutput()
			if tt.refused == "" {
				if err != nil || !strings.Contains(string(out), "fake: applied as prod") {
					t.Errorf("apply: %s: %v; want it applied", out, err)
				}
				return
			}
			if err == nil || !strings.Contains(string(out), tt.refused) || strings.Contains(string(out), "fake: applied") {
				t.Errorf("apply: %s: %v; want it refused with %q", out, err, tt.refused)
			}
		})
	}
}
