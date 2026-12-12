// Package config reads the daemon's YAML file once at start. The result is a
// value: its maps and slices are unexported and handed out as copies, so a
// Config passed by value cannot be changed under another holder.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// DefaultPath is where the daemon looks when --config is not given.
const DefaultPath = "~/.config/hopper/config.yaml"

type Checkpoint string

// A checkpoint's policy is the default of its per-task setting: ask raises
// Ben's card; auto does the step without one. Auto never bypasses GitHub's
// approvals or checks.
const (
	CheckpointAsk  Checkpoint = "ask"
	CheckpointAuto Checkpoint = "auto"
)

type Reviewers string

const (
	ReviewersAsk  Reviewers = "ask"
	ReviewersSkip Reviewers = "skip"
)

// Land is how a repo's approved work reaches its main branch: through a PR,
// or landed on main by the coder with the repo's land command.
type Land string

const (
	LandPR   Land = "pr"
	LandMain Land = "main"
)

const (
	HarnessClaude = "claude"
	HarnessCodex  = "codex"
)

type Config struct {
	Concurrency  int
	WorktreesDir string
	DefaultRepo  string
	Agents       Agents
	Review       Review
	Checkpoints  Checkpoints
	Linear       Linear
	GitHub       GitHub
	Spare        Spare
	Supervisor   Supervisor

	repos   map[string]Repo
	harness map[string]Harness
}

type Repo struct {
	Name      string
	Path      string
	GitHub    string
	Vendor    bool
	Reviewers Reviewers
	Reviewbot bool
	Land      Land
	// LandCommand and DeployCommand are how the coder lands on main and
	// deploys: by default in a land: main repo, and in a pr repo when Ben
	// asks for it. {title} in LandCommand is the ticket's ID and title.
	LandCommand   string
	DeployCommand string
	// ProdDeployComment says a merged PR's shipping ends on the deploy
	// bot's prod-live comment on its ticket, not at the merge.
	ProdDeployComment bool
}

type Agents struct {
	Coder    Agent
	Reviewer Agent
}

// Agent is a harness and model; an empty Harness on the reviewer means the
// harness the coder is not using.
type Agent struct {
	Harness string
	Model   string
}

// ReviewerHarness is the harness the reviewer runs: its own, or when that is
// unset the harness the coder is not using.
func (a Agents) ReviewerHarness() string {
	if a.Reviewer.Harness != "" {
		return a.Reviewer.Harness
	}
	if a.Coder.Harness == HarnessCodex {
		return HarnessClaude
	}
	return HarnessCodex
}

type Review struct {
	Auto      bool
	MaxRounds int
}

type Checkpoints struct {
	BeforePR        Checkpoint
	BeforeReviewers Checkpoint
	BeforeMerge     Checkpoint
}

type Linear struct {
	Poll       time.Duration
	CloseState string
	// AgentStates are the states an agent may move a ticket to.
	AgentStates []string
}

type GitHub struct {
	Poll time.Duration
	// App is the GitHub App the daemon reads PRs through; the zero value
	// reads them with the gh login.
	App GitHubApp
	// ReviewTeam, "org/slug", is the team Ben picks reviewers from: his
	// reviewers card lists reviewbot, then its members by login. Empty
	// suggests code owners instead.
	ReviewTeam string
}

// GitHubApp is a read-only GitHub App installed on Org. ID 0 is none.
type GitHubApp struct {
	ID int64
	// Key is the path of its private key.
	Key string
	Org string
}

// Spare keeps one warm chat ready for each of Repos.
type Spare struct {
	Repos   []string
	Harness string
	MaxAge  time.Duration
}

type Supervisor struct {
	MaxFailures  int
	StartStagger time.Duration
}

type Harness struct {
	command []string
}

func (h Harness) Command() []string { return slices.Clone(h.command) }

// Repo returns the named repo.
func (c Config) Repo(name string) (Repo, bool) {
	r, ok := c.repos[name]
	return r, ok
}

// RepoNames returns the configured repos in name order.
func (c Config) RepoNames() []string {
	return slices.Sorted(maps.Keys(c.repos))
}

// Harness returns the named harness's launch settings.
func (c Config) Harness(name string) (Harness, bool) {
	h, ok := c.harness[name]
	return h, ok
}

// Default is the configuration with no file: the defaults and no repos.
func Default() Config {
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}
	cfg, err := fromFile(defaultFile(), home)
	if err != nil {
		panic(fmt.Sprintf("the default config is invalid: %v", err))
	}
	return cfg
}

// Load reads the file at path, after expanding a leading "~/". A missing file
// gives Default. An unknown key or an invalid value is an error naming it.
func Load(path string) (Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Config{}, fmt.Errorf("find the home directory: %w", err)
	}
	path = expandHome(path, home)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return fromFile(defaultFile(), home)
	}
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	cfg, err := parse(data, home)
	if err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

// Parse reads a config from YAML, as Load does from a file.
func Parse(data []byte) (Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Config{}, fmt.Errorf("find the home directory: %w", err)
	}
	return parse(data, home)
}

func parse(data []byte, home string) (Config, error) {
	f := defaultFile()
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, plainYAMLError(err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("more than one YAML document; the config is one")
	}
	return fromFile(f, home)
}

// file mirrors the YAML. Decoding starts from defaultFile, so a key the file
// leaves out keeps its default, and a harness or repo map gains entries.
type file struct {
	Concurrency  int                    `yaml:"concurrency"`
	WorktreesDir string                 `yaml:"worktrees_dir"`
	DefaultRepo  string                 `yaml:"default_repo"`
	Repos        map[string]repoFile    `yaml:"repos"`
	Agents       agentsFile             `yaml:"agents"`
	Review       reviewFile             `yaml:"review"`
	Checkpoints  checkpointsFile        `yaml:"checkpoints"`
	Linear       linearFile             `yaml:"linear"`
	GitHub       githubFile             `yaml:"github"`
	Spare        spareFile              `yaml:"spare"`
	Supervisor   supervisorFile         `yaml:"supervisor"`
	Harness      map[string]harnessFile `yaml:"harness"`
}

type repoFile struct {
	Path          string `yaml:"path"`
	GitHub        string `yaml:"github"`
	Vendor        bool   `yaml:"vendor"`
	Reviewers     string `yaml:"reviewers"`
	Reviewbot     bool   `yaml:"reviewbot"`
	Land          string `yaml:"land"`
	LandCommand   string `yaml:"land_command"`
	DeployCommand string `yaml:"deploy_command"`
	// ProdDeployComment is column's: its release deploy comments on the
	// ticket.
	ProdDeployComment bool `yaml:"prod_deploy_comment"`
}

type agentFile struct {
	Harness string `yaml:"harness"`
	Model   string `yaml:"model"`
}

type agentsFile struct {
	Coder    agentFile `yaml:"coder"`
	Reviewer agentFile `yaml:"reviewer"`
}

type reviewFile struct {
	Auto      bool `yaml:"auto"`
	MaxRounds int  `yaml:"max_rounds"`
}

type checkpointsFile struct {
	BeforePR        string `yaml:"before_pr"`
	BeforeReviewers string `yaml:"before_reviewers"`
	BeforeMerge     string `yaml:"before_merge"`
}

type linearFile struct {
	Poll        time.Duration `yaml:"poll"`
	CloseState  string        `yaml:"close_state"`
	AgentStates []string      `yaml:"agent_states"`
}

var teamPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$`)

type githubFile struct {
	Poll   time.Duration `yaml:"poll"`
	AppID  int64         `yaml:"app_id"`
	AppKey string        `yaml:"app_key"`
	AppOrg string        `yaml:"app_org"`
	// ReviewTeam is GitHub.ReviewTeam.
	ReviewTeam string `yaml:"review_team"`
}

type spareFile struct {
	// Repo is the one repo of a config from before repos.
	Repo    string        `yaml:"repo"`
	Repos   []string      `yaml:"repos"`
	Harness string        `yaml:"harness"`
	MaxAge  time.Duration `yaml:"max_age"`
}

type supervisorFile struct {
	MaxFailures  int           `yaml:"max_failures"`
	StartStagger time.Duration `yaml:"start_stagger"`
}

type harnessFile struct {
	Command []string `yaml:"command"`
}

func defaultFile() file {
	return file{
		Concurrency:  20,
		WorktreesDir: "~/worktrees",
		Agents:       agentsFile{Coder: agentFile{Harness: HarnessClaude}},
		Review:       reviewFile{Auto: true, MaxRounds: 5},
		Checkpoints:  checkpointsFile{BeforePR: "ask", BeforeReviewers: "ask", BeforeMerge: "ask"},
		Linear:       linearFile{Poll: 60 * time.Second, CloseState: "Validation", AgentStates: []string{"In Progress", "Validation"}},
		GitHub:       githubFile{Poll: 30 * time.Second},
		Spare:        spareFile{Harness: HarnessClaude, MaxAge: 30 * time.Minute},
		Supervisor:   supervisorFile{MaxFailures: 3, StartStagger: 5 * time.Second},
		Harness: map[string]harnessFile{
			HarnessClaude: {Command: []string{"claude"}},
			HarnessCodex:  {Command: []string{"codex"}},
		},
	}
}

// fromFile checks the decoded file and builds the Config.
func fromFile(f file, home string) (Config, error) {
	cfg := Config{
		Concurrency:  f.Concurrency,
		WorktreesDir: expandHome(f.WorktreesDir, home),
		DefaultRepo:  f.DefaultRepo,
		Agents: Agents{
			Coder:    Agent(f.Agents.Coder),
			Reviewer: Agent(f.Agents.Reviewer),
		},
		Review: Review{Auto: f.Review.Auto, MaxRounds: f.Review.MaxRounds},
		Checkpoints: Checkpoints{
			BeforePR:        Checkpoint(f.Checkpoints.BeforePR),
			BeforeReviewers: Checkpoint(f.Checkpoints.BeforeReviewers),
			BeforeMerge:     Checkpoint(f.Checkpoints.BeforeMerge),
		},
		Linear:     Linear(f.Linear),
		GitHub:     GitHub{Poll: f.GitHub.Poll, ReviewTeam: f.GitHub.ReviewTeam},
		Spare:      Spare{Harness: f.Spare.Harness, MaxAge: f.Spare.MaxAge},
		Supervisor: Supervisor(f.Supervisor),
		repos:      map[string]Repo{},
		harness:    map[string]Harness{},
	}
	var errs []error
	check := func(ok bool, key, format string, args ...any) {
		if !ok {
			errs = append(errs, fmt.Errorf("%s: %s", key, fmt.Sprintf(format, args...)))
		}
	}
	check(cfg.Concurrency >= 1, "concurrency", "must be at least 1, got %d", cfg.Concurrency)
	check(filepath.IsAbs(cfg.WorktreesDir), "worktrees_dir", "must be an absolute path or start with ~/, got %q", f.WorktreesDir)
	for name, r := range f.Repos {
		key := "repos." + name
		check(validName(name), key, "a repo name is letters, digits, '-', '_' and '.'")
		check(filepath.IsAbs(expandHome(r.Path, home)), key+".path", "must be an absolute path or start with ~/, got %q", r.Path)
		reviewers := Reviewers(r.Reviewers)
		if reviewers == "" {
			reviewers = ReviewersAsk
		}
		check(reviewers == ReviewersAsk || reviewers == ReviewersSkip, key+".reviewers", "must be ask or skip, got %q", r.Reviewers)
		land := Land(r.Land)
		if land == "" {
			land = LandPR
		}
		check(land == LandPR || land == LandMain, key+".land", "must be pr or main, got %q", r.Land)
		landCommand, deployCommand := strings.TrimSpace(r.LandCommand), strings.TrimSpace(r.DeployCommand)
		check(land != LandMain || landCommand != "", key+".land_command", "must be set with land: main")
		check(deployCommand == "" || landCommand != "", key+".deploy_command", "needs a land_command to deploy what it lands")
		check(!r.ProdDeployComment || land == LandPR, key+".prod_deploy_comment", "is for a repo that lands by PR")
		check(!r.ProdDeployComment || r.GitHub != "", key+".prod_deploy_comment", "needs github, the repo its PRs merge in")
		cfg.repos[name] = Repo{
			Name:          name,
			Path:          expandHome(r.Path, home),
			GitHub:        r.GitHub,
			Vendor:        r.Vendor,
			Reviewers:     reviewers,
			Reviewbot:     r.Reviewbot,
			Land:          land,
			LandCommand:   landCommand,
			DeployCommand: deployCommand,

			ProdDeployComment: r.ProdDeployComment,
		}
	}
	if cfg.DefaultRepo != "" {
		_, ok := cfg.repos[cfg.DefaultRepo]
		check(ok, "default_repo", "%q is not in repos", cfg.DefaultRepo)
	}
	if f.Spare.Repo != "" {
		_, ok := cfg.repos[f.Spare.Repo]
		check(ok, "spare.repo", "%q is not in repos", f.Spare.Repo)
		cfg.Spare.Repos = append(cfg.Spare.Repos, f.Spare.Repo)
	}
	for _, name := range f.Spare.Repos {
		_, ok := cfg.repos[name]
		check(ok, "spare.repos", "%q is not in repos", name)
		if !slices.Contains(cfg.Spare.Repos, name) {
			cfg.Spare.Repos = append(cfg.Spare.Repos, name)
		}
	}
	for name, h := range f.Harness {
		check(name == HarnessClaude || name == HarnessCodex, "harness."+name, "the harnesses are claude and codex")
		check(len(h.Command) > 0 && h.Command[0] != "", "harness."+name+".command", "must name a program")
		cfg.harness[name] = Harness{command: slices.Clone(h.Command)}
	}
	knownHarness := func(key, name string, optional bool) {
		if name == "" && optional {
			return
		}
		_, ok := cfg.harness[name]
		check(ok, key, "%q is not a harness", name)
	}
	knownHarness("agents.coder.harness", cfg.Agents.Coder.Harness, false)
	knownHarness("agents.reviewer.harness", cfg.Agents.Reviewer.Harness, true)
	knownHarness("spare.harness", cfg.Spare.Harness, false)
	check(cfg.Review.MaxRounds >= 1, "review.max_rounds", "must be at least 1, got %d", cfg.Review.MaxRounds)
	for key, c := range map[string]Checkpoint{
		"checkpoints.before_pr":        cfg.Checkpoints.BeforePR,
		"checkpoints.before_reviewers": cfg.Checkpoints.BeforeReviewers,
		"checkpoints.before_merge":     cfg.Checkpoints.BeforeMerge,
	} {
		check(c == CheckpointAsk || c == CheckpointAuto, key, "must be %q or %q, got %q", CheckpointAsk, CheckpointAuto, c)
	}
	check(cfg.Linear.Poll > 0, "linear.poll", "must be positive")
	check(cfg.Linear.CloseState != "", "linear.close_state", "must be set")
	check(!slices.Contains(cfg.Linear.AgentStates, ""), "linear.agent_states", "must not hold an empty state")
	check(cfg.GitHub.Poll > 0, "github.poll", "must be positive")
	check(cfg.GitHub.ReviewTeam == "" || teamPattern.MatchString(cfg.GitHub.ReviewTeam), "github.review_team", "must be a team as org/slug, like column/core-eng")
	cfg.GitHub.App = githubApp(f.GitHub, cfg.repos, home, check)
	check(cfg.Spare.MaxAge > 0, "spare.max_age", "must be positive")
	check(cfg.Supervisor.MaxFailures >= 1, "supervisor.max_failures", "must be at least 1, got %d", cfg.Supervisor.MaxFailures)
	check(cfg.Supervisor.StartStagger >= 0, "supervisor.start_stagger", "must not be negative")
	if len(errs) > 0 {
		slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
		return Config{}, errors.Join(errs...)
	}
	return cfg, nil
}

// githubApp is the github.app_* keys checked, with app_org defaulting to the
// one owner of the repos.
func githubApp(f githubFile, repos map[string]Repo, home string, check func(bool, string, string, ...any)) GitHubApp {
	if f.AppID == 0 && f.AppKey == "" && f.AppOrg == "" {
		return GitHubApp{}
	}
	check(f.AppID > 0, "github.app_id", "must be the App's ID when app_key or app_org is set")
	key := expandHome(f.AppKey, home)
	check(f.AppKey != "" && filepath.IsAbs(key), "github.app_key", "must be an absolute path or start with ~/, got %q", f.AppKey)
	org := f.AppOrg
	if org == "" {
		owners := map[string]bool{}
		for _, r := range repos {
			if owner, _, ok := strings.Cut(r.GitHub, "/"); ok {
				owners[owner] = true
			}
		}
		if len(owners) == 1 {
			org = slices.Collect(maps.Keys(owners))[0]
		}
		check(org != "", "github.app_org", "must be set when the repos are not all in one org (they are in %v)", slices.Sorted(maps.Keys(owners)))
	}
	check(org == "" || validName(org), "github.app_org", "%q is not an org name", org)
	return GitHubApp{ID: f.AppID, Key: key, Org: org}
}

var unknownField = regexp.MustCompile(`field (\S+) not found in type \S+`)

// plainYAMLError says "unknown key x" where yaml names a Go type.
func plainYAMLError(err error) error {
	var typeErr *yaml.TypeError
	if !errors.As(err, &typeErr) {
		return err
	}
	lines := make([]string, len(typeErr.Errors))
	for i, e := range typeErr.Errors {
		lines[i] = unknownField.ReplaceAllString(e, "unknown key $1")
	}
	return errors.New(strings.Join(lines, "; "))
}

func validName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.'
		if !ok {
			return false
		}
	}
	return true
}

func expandHome(path, home string) string {
	if home == "" {
		return path
	}
	if path == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return path
}

// ResolvePath is path with a leading "~/" expanded, as Load reads it.
func ResolvePath(path string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the home directory: %w", err)
	}
	return expandHome(path, home), nil
}
