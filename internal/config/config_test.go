package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const home = "/home/ben"

const designExample = `
concurrency: 20
worktrees_dir: ~/worktrees
default_repo: column
repos:
  column:  {path: ~/column,  github: column/column,  vendor: true, reviewers: ask, reviewbot: true}
  hopper:  {path: ~/hopper,  github: column/hopper,  reviewers: skip}
  tape:    {path: ~/tape,    github: column/tape,    reviewers: skip}
  trellis: {path: ~/trellis, github: column/trellis}
  rhino:   {path: ~/rhino,   github: column/rhino}
  website: {path: ~/website, github: column/website}
agents:
  coder:    {harness: claude, model: opus}
  reviewer: {harness: codex}                 # unset = the harness the coder is not using
review:      {auto: true, max_rounds: 5}
checkpoints: {before_pr: ask, before_reviewers: ask, before_merge: ask}   # ask or auto: each is the default of a per-task setting
linear:      {poll: 60s, close_state: Validation, agent_states: [In Progress, Validation]}   # what hopper ticket state accepts
github:      {poll: 30s}
spare:       {repo: column, harness: claude, max_age: 30m}
supervisor:  {max_failures: 3, start_stagger: 5s}
harness:
  claude: {command: [claude]}
  codex:  {command: [codex]}
`

func TestParseTheDesignExample(t *testing.T) {
	cfg, err := parse([]byte(designExample), home)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if cfg.Concurrency != 20 || cfg.WorktreesDir != "/home/ben/worktrees" || cfg.DefaultRepo != "column" {
		t.Errorf("top level: %+v", cfg)
	}
	if got := cfg.RepoNames(); !slices.Equal(got, []string{"column", "hopper", "rhino", "tape", "trellis", "website"}) {
		t.Errorf("repos: %v", got)
	}
	column, _ := cfg.Repo("column")
	want := Repo{Name: "column", Path: "/home/ben/column", GitHub: "column/column", Vendor: true, Reviewers: ReviewersAsk, Reviewbot: true, Land: LandPR}
	if column != want {
		t.Errorf("column: got %+v, want %+v", column, want)
	}
	trellis, _ := cfg.Repo("trellis")
	if trellis.Reviewers != ReviewersAsk || trellis.Vendor {
		t.Errorf("trellis takes the defaults: %+v", trellis)
	}
	if cfg.Agents.Coder != (Agent{Harness: "claude", Model: "opus"}) || cfg.Agents.Reviewer != (Agent{Harness: "codex"}) {
		t.Errorf("agents: %+v", cfg.Agents)
	}
	if cfg.Linear.Poll != time.Minute || cfg.GitHub.Poll != 30*time.Second || cfg.Spare.MaxAge != 30*time.Minute {
		t.Errorf("durations: %+v %+v %+v", cfg.Linear, cfg.GitHub, cfg.Spare)
	}
	if !slices.Equal(cfg.Linear.AgentStates, []string{"In Progress", "Validation"}) {
		t.Errorf("linear agent states: %v", cfg.Linear.AgentStates)
	}
	if cfg.Supervisor != (Supervisor{MaxFailures: 3, StartStagger: 5 * time.Second}) {
		t.Errorf("supervisor: %+v", cfg.Supervisor)
	}
	claude, ok := cfg.Harness("claude")
	if !ok || !slices.Equal(claude.Command(), []string{"claude"}) {
		t.Errorf("claude harness: %v %v", claude.Command(), ok)
	}
}

func TestAMissingFileIsTheDefaults(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(cfg.RepoNames()) != 0 {
		t.Errorf("repos: %v", cfg.RepoNames())
	}
	userHome, _ := os.UserHomeDir()
	if cfg.Concurrency != 20 || cfg.WorktreesDir != filepath.Join(userHome, "worktrees") || cfg.Checkpoints.BeforePR != CheckpointAsk {
		t.Errorf("defaults: %+v", cfg)
	}
	if !slices.Equal(cfg.Linear.AgentStates, []string{"In Progress", "Validation"}) {
		t.Errorf("an agent may move a ticket to %v by default, want In Progress and Validation", cfg.Linear.AgentStates)
	}
}

func TestLoadAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("concurrency: 1\nrepos:\n  hopper: {path: /src/hopper}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Concurrency != 1 {
		t.Errorf("concurrency: %d", cfg.Concurrency)
	}
	if r, ok := cfg.Repo("hopper"); !ok || r.Path != "/src/hopper" {
		t.Errorf("hopper: %+v %v", r, ok)
	}
}

func TestAnEmptyFileIsTheDefaults(t *testing.T) {
	cfg, err := parse([]byte("# nothing yet\n"), home)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if cfg.Concurrency != 20 || cfg.Review.MaxRounds != 5 {
		t.Errorf("defaults: %+v", cfg)
	}
}

func TestAPartialHarnessKeepsTheOtherDefault(t *testing.T) {
	cfg, err := parse([]byte("harness:\n  claude: {command: [/tmp/fake-agent, --claude]}\n"), home)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	claude, _ := cfg.Harness("claude")
	codex, ok := cfg.Harness("codex")
	if !slices.Equal(claude.Command(), []string{"/tmp/fake-agent", "--claude"}) || !ok || !slices.Equal(codex.Command(), []string{"codex"}) {
		t.Errorf("harness: claude %v, codex %v %v", claude.Command(), codex.Command(), ok)
	}
}

func TestTheValueCannotBeChangedThroughACopy(t *testing.T) {
	cfg, err := parse([]byte("harness:\n  claude: {command: [claude, --x]}\n"), home)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	h, _ := cfg.Harness("claude")
	h.Command()[0] = "changed"
	again, _ := cfg.Harness("claude")
	if again.Command()[0] != "claude" {
		t.Errorf("command changed through a copy: %v", again.Command())
	}
}

func TestErrorsNameTheKey(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string
	}{
		{"an unknown top-level key", "concurency: 3\n", "line 1: unknown key concurency"},
		{"an unknown nested key", "review: {auto: true, rounds: 2}\n", "unknown key rounds"},
		{"an unknown repo key", "repos:\n  x: {path: /x, vendored: true}\n", "line 2: unknown key vendored"},
		{"a checkpoint other than ask or auto", "checkpoints: {before_merge: yolo}\n", `checkpoints.before_merge: must be "ask" or "auto", got "yolo"`},
		{"an empty checkpoint", "checkpoints: {before_pr: ''}\n", `checkpoints.before_pr: must be "ask" or "auto", got ""`},
		{"a zero cap", "concurrency: 0\n", "concurrency: must be at least 1"},
		{"a repo without a path", "repos:\n  x: {github: a/x}\n", "repos.x.path: must be an absolute path"},
		{"a relative repo path", "repos:\n  x: {path: src/x}\n", "repos.x.path: must be an absolute path"},
		{"a repo name that is a path", "repos:\n  ../x: {path: /x}\n", "repos.../x: a repo name is"},
		{"a default repo that is not configured", "default_repo: nope\n", `default_repo: "nope" is not in repos`},
		{"an unknown reviewers value", "repos:\n  x: {path: /x, reviewers: always}\n", "repos.x.reviewers: must be ask or skip"},
		{"an unknown land value", "repos:\n  x: {path: /x, land: push}\n", `repos.x.land: must be pr or main, got "push"`},
		{"land main without a command", "repos:\n  x: {path: /x, land: main}\n", "repos.x.land_command: must be set with land: main"},
		{"a deploy command without a land command", "repos:\n  x: {path: /x, deploy_command: make deploy}\n", "repos.x.deploy_command: needs a land_command to deploy what it lands"},
		{"a prod-live comment on a land: main repo", "repos:\n  x: {path: /x, github: a/x, land: main, land_command: make land, prod_deploy_comment: true}\n",
			"repos.x.prod_deploy_comment: is for a repo that lands by PR"},
		{"a prod-live comment with no GitHub repo", "repos:\n  x: {path: /x, prod_deploy_comment: true}\n", "repos.x.prod_deploy_comment: needs github"},
		{"an unknown harness", "agents: {coder: {harness: gemini}}\n", `agents.coder.harness: "gemini" is not a harness`},
		{"a harness with no command", "harness:\n  codex: {command: []}\n", "harness.codex.command: must name a program"},
		{"a bad duration", "linear: {poll: soon}\n", "soon"},
		{"two documents", "concurrency: 2\n---\nconcurrency: 3\n", "more than one YAML document"},
		{"an App key without an ID", "github: {app_key: /k.pem}\n", "github.app_id: must be the App's ID"},
		{"an App without a key", "repos:\n  x: {path: /x, github: a/x}\ngithub: {app_id: 7}\n", "github.app_key: must be an absolute path"},
		{"an App over repos in two orgs", "repos:\n  x: {path: /x, github: a/x}\n  y: {path: /y, github: b/y}\ngithub: {app_id: 7, app_key: /k.pem}\n",
			"github.app_org: must be set when the repos are not all in one org (they are in [a b])"},
		{"an App org that is a path", "github: {app_id: 7, app_key: /k.pem, app_org: ../x}\n", `github.app_org: "../x" is not an org name`},
		{"a review team without its org", "github: {review_team: core-eng}\n", "github.review_team: must be a team as org/slug"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parse([]byte(tt.yaml), home)
			if err == nil {
				t.Fatalf("parse %q: no error", tt.yaml)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q does not contain %q", err, tt.want)
			}
		})
	}
}

func TestReviewTeam(t *testing.T) {
	cfg, err := parse([]byte("github: {review_team: column/rhino-eng}\n"), home)
	if err != nil || cfg.GitHub.ReviewTeam != "column/rhino-eng" {
		t.Errorf("review_team = %q, %v", cfg.GitHub.ReviewTeam, err)
	}
	if cfg, err := parse([]byte(designExample), home); err != nil || cfg.GitHub.ReviewTeam != "" {
		t.Errorf("unset review_team = %q, %v", cfg.GitHub.ReviewTeam, err)
	}
}

func TestGitHubApp(t *testing.T) {
	cfg, err := parse([]byte(designExample), home)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GitHub.App != (GitHubApp{}) {
		t.Errorf("without app_id, App = %+v, want none", cfg.GitHub.App)
	}
	cfg, err = parse([]byte(strings.Replace(designExample, "github:      {poll: 30s}",
		"github:      {poll: 30s, app_id: 6145536, app_key: ~/.config/hopper/github-app.pem}", 1)), home)
	if err != nil {
		t.Fatal(err)
	}
	want := GitHubApp{ID: 6145536, Key: "/home/ben/.config/hopper/github-app.pem", Org: "column"}
	if cfg.GitHub.App != want {
		t.Errorf("App = %+v, want %+v", cfg.GitHub.App, want)
	}
	cfg, err = parse([]byte("github: {app_id: 7, app_key: /k.pem, app_org: other}\n"), home)
	if err != nil || cfg.GitHub.App.Org != "other" {
		t.Errorf("app_org: %+v, %v", cfg.GitHub.App, err)
	}
}

func TestARepoLandsOnMainWithItsCommands(t *testing.T) {
	cfg, err := parse([]byte(`repos:
  hopper: {path: ~/hopper, land: main, land_command: 'make land TITLE="{title}"', deploy_command: make deploy-local}
  tape: {path: ~/tape, land: main, land_command: make land}
  column: {path: ~/column, github: column/column, prod_deploy_comment: true}
  site: {path: ~/site, land_command: make land}
`), home)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	hopper, _ := cfg.Repo("hopper")
	if hopper.Land != LandMain || hopper.LandCommand != `make land TITLE="{title}"` || hopper.DeployCommand != "make deploy-local" {
		t.Errorf("hopper: %+v", hopper)
	}
	if tape, _ := cfg.Repo("tape"); tape.Land != LandMain || tape.DeployCommand != "" {
		t.Errorf("tape, with no deploy command: %+v", tape)
	}
	if column, _ := cfg.Repo("column"); column.Land != LandPR || column.LandCommand != "" || !column.ProdDeployComment {
		t.Errorf("column takes the default, pr: %+v", column)
	}
	if site, _ := cfg.Repo("site"); site.Land != LandPR || site.LandCommand != "make land" || site.ProdDeployComment {
		t.Errorf("site opens PRs by default and lands when Ben asks: %+v", site)
	}
}

func TestLoadNamesTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("bogus: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("load: %v", err)
	}
}

func TestTheDevboxExampleLoads(t *testing.T) {
	cfg, err := Load(filepath.Join("..", "..", "deploy", "devbox", "config.yaml"))
	if err != nil {
		t.Fatalf("load the example: %v", err)
	}
	if cfg.DefaultRepo != "column" || len(cfg.RepoNames()) != 6 {
		t.Errorf("example: %+v %v", cfg, cfg.RepoNames())
	}
}
