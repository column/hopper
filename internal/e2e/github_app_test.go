package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
	"github.com/column/hopper/internal/testkit/fakegh"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// TestGitHubAppReadsAndKeepsItsToken: with a GitHub App configured, the
// daemon finds and reads the PR over GitHub's API with an installation token
// it minted, while the PR is opened, as every write is, with the gh login.
// The token is nowhere an agent or Ben's tools can see: not in the coder's
// environment, tmux's, the daemon's log or the database.
func TestGitHubAppReadsAndKeepsItsToken(t *testing.T) {
	parallel(t)
	origin := gitorigin.New(t)
	worktrees := filepath.Join(t.TempDir(), "worktrees")
	github := fakegh.New(t, "column/hopper")
	api := fakegh.NewServer(t, github, "column")
	envDump := filepath.Join(t.TempDir(), "coder.env")
	open := openPR("Use the `pr` skill for e2e")
	open.Steps = append([]fakeagent.Step{{Run: []string{"sh", "-c", "env > " + envDump}}}, open.Steps...)
	d := startDaemonWith(t, setup{
		rules: append([]fakeagent.Rule{open}, beforePRRules()...),
		config: fmt.Sprintf(`worktrees_dir: %q
default_repo: hopper
repos:
  hopper: {path: %q, github: column/hopper, reviewers: skip}
github: {poll: 250ms, app_id: %d, app_key: %q}
`, worktrees, origin.Clone, fakegh.AppID, api.KeyPath),
		env: []string{"HOPPER_E2E_GITHUB_API=" + api.URL()},
		gh:  github,
	})
	task := d.queueTask("e2e: github app")
	before, _ := d.card(task, 1)
	d.http("POST", "/v1/requests/"+before.ID+"/answer", map[string]any{"option": 1}, nil)
	d.waitFor("the PR is found with CI running", func() bool {
		detail := d.prDetail(task)
		return detail.PR != nil && detail.PR.Number == 1 && detail.PR.CI == "pending"
	})
	github.UpdatePR(1, func(p *fakegh.PR) {
		p.Checks = []fakegh.Check{{Name: "build", Status: "COMPLETED", Conclusion: "SUCCESS"}}
	})
	d.waitFor("the passing check is read", func() bool { return d.prDetail(task).PR.CI == "passing" })

	var cliReads, appReads []string
	created := false
	for _, call := range github.State().Calls {
		joined := strings.Join(call, " ")
		switch {
		case call[0] == "http":
			appReads = append(appReads, joined)
		case call[0] == "api", call[0] == "pr" && call[1] == "list":
			cliReads = append(cliReads, joined)
		case call[0] == "pr" && call[1] == "create":
			created = true
		}
	}
	if len(cliReads) > 0 {
		t.Errorf("reads went through the gh login: %q", cliReads)
	}
	if !slices.Contains(appReads, "http GET /repos/column/hopper/pulls") || !slices.Contains(appReads, "http POST /graphql") {
		t.Errorf("reads through the App = %q, want the branch's pulls and the status query", appReads)
	}
	if !created {
		t.Error("the coder's gh pr create did not go through the gh login")
	}

	tokens := api.Tokens()
	if len(tokens) == 0 {
		t.Fatal("no installation token was minted")
	}
	key, err := os.ReadFile(api.KeyPath)
	if err != nil {
		t.Fatal(err)
	}
	keyBody := strings.Split(strings.TrimSpace(string(key)), "\n")[1]
	seen := map[string]string{
		"the coder's environment": d.readFile(envDump),
		"the daemon's log":        d.readFile(d.daemonLog),
		"hopper events":           d.hopper("events", "--limit", "1000"),
	}
	if !strings.Contains(seen["the coder's environment"], "HOPPER_SESSION=") {
		t.Fatalf("the coder's environment was not captured:\n%s", seen["the coder's environment"])
	}
	tmuxEnv, err := exec.Command("tmux", "-L", d.tmuxServer, "show-environment", "-g").CombinedOutput()
	if err != nil {
		t.Fatalf("tmux show-environment: %s: %v", tmuxEnv, err)
	}
	seen["tmux's environment"] = string(tmuxEnv)
	for _, name := range []string{"hopper.db", "hopper.db-wal"} {
		if data, err := os.ReadFile(filepath.Join(d.home, name)); err == nil {
			seen[name] = string(data)
		}
	}
	for where, text := range seen {
		for _, tok := range tokens {
			if strings.Contains(text, tok) {
				t.Errorf("%s holds an installation token", where)
			}
		}
		if strings.Contains(text, keyBody) {
			t.Errorf("%s holds the App's private key", where)
		}
	}
}
