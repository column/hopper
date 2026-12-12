package config

import (
	"slices"
	"strings"
	"testing"
	"time"
)

const boxLike = `# hopper's config
concurrency: 5

repos:
  hopper: {path: /src/hopper, github: column/hopper, reviewers: skip}
agents:
  coder:    {harness: claude, model: opus}
  reviewer: {harness: codex}   # unset: the harness the coder is not using
spare: {repos: [hopper], harness: claude, max_age: 30m}
`

func edit(t *testing.T, data string, path []string, value any) string {
	t.Helper()
	out, err := Edit([]byte(data), path, value)
	if err != nil {
		t.Fatalf("edit %v: %v", path, err)
	}
	if _, err := Parse(out); err != nil {
		t.Fatalf("edit %v gave a config Parse refuses: %v\n%s", path, err, out)
	}
	return string(out)
}

func TestEditKeepsCommentsAndFlowStyle(t *testing.T) {
	out := edit(t, boxLike, []string{"agents", "coder", "model"}, "sonnet")
	for _, want := range []string{"# hopper's config", "# unset: the harness the coder is not using", "coder: {harness: claude, model: sonnet}"} {
		if !strings.Contains(out, want) {
			t.Errorf("edited file lacks %q:\n%s", want, out)
		}
	}
}

func TestEditAddsAKeyTheFileLeftToItsDefault(t *testing.T) {
	out := edit(t, boxLike, []string{"repos", "hopper", "reviewbot"}, true)
	if !strings.Contains(out, "hopper: {path: /src/hopper, github: column/hopper, reviewers: skip, reviewbot: true}") {
		t.Errorf("reviewbot not added in the repo's flow mapping:\n%s", out)
	}
	out = edit(t, out, []string{"review", "max_rounds"}, 3)
	cfg, _ := Parse([]byte(out))
	if cfg.Review.MaxRounds != 3 || !cfg.Review.Auto {
		t.Errorf("review = %+v, want max_rounds 3 beside the default auto", cfg.Review)
	}
}

func TestEditWritesEachKind(t *testing.T) {
	out := edit(t, boxLike, []string{"spare", "max_age"}, 45*time.Minute)
	out = edit(t, out, []string{"linear", "agent_states"}, []string{"In Progress", "Done"})
	out = edit(t, out, []string{"linear", "close_state"}, "true")
	cfg, err := Parse([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Spare.MaxAge != 45*time.Minute || !strings.Contains(out, "max_age: 45m") {
		t.Errorf("max_age = %v in\n%s", cfg.Spare.MaxAge, out)
	}
	if !slices.Equal(cfg.Linear.AgentStates, []string{"In Progress", "Done"}) {
		t.Errorf("agent_states = %v", cfg.Linear.AgentStates)
	}
	if cfg.Linear.CloseState != "true" {
		t.Errorf("close_state = %q, want the text true, quoted so YAML does not read a bool", cfg.Linear.CloseState)
	}
}

func TestEditAnEmptyFile(t *testing.T) {
	out := edit(t, "", []string{"concurrency"}, 2)
	if cfg, _ := Parse([]byte(out)); cfg.Concurrency != 2 {
		t.Errorf("concurrency = %d from\n%s", cfg.Concurrency, out)
	}
}

func TestSettingsShowARestartSettingSavedSinceTheStart(t *testing.T) {
	running, err := Parse([]byte(boxLike))
	if err != nil {
		t.Fatal(err)
	}
	file, err := Parse([]byte(edit(t, edit(t, boxLike, []string{"github", "poll"}, time.Minute), []string{"concurrency"}, 9)))
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]Setting{}
	for _, s := range Settings(file, running, nil) {
		byKey[strings.Join(s.Path, ".")] = s
	}
	if s := byKey["github.poll"]; s.Value != "1m" || s.Running != "30s" || s.Live {
		t.Errorf("github.poll = %+v, want 1m saved, 30s running", s)
	}
	if s := byKey["concurrency"]; s.Value != 9 || s.Running != nil || !s.Live {
		t.Errorf("concurrency = %+v, want a live 9", s)
	}
	if _, ok := byKey["repos.hopper.land"]; !ok {
		t.Error("no setting for the hopper repo's land")
	}
}

func TestWithLiveTakesOnlyTheLiveSettings(t *testing.T) {
	running, _ := Parse([]byte(boxLike))
	nextYAML := edit(t, boxLike, []string{"repos", "hopper", "path"}, "/elsewhere")
	nextYAML = edit(t, nextYAML, []string{"repos", "hopper", "reviewers"}, "ask")
	nextYAML = edit(t, nextYAML, []string{"github", "poll"}, time.Minute)
	nextYAML = edit(t, nextYAML, []string{"concurrency"}, 1)
	next, _ := Parse([]byte(nextYAML))
	got := running.WithLive(next)
	r, _ := got.Repo("hopper")
	if r.Path != "/src/hopper" || r.Reviewers != ReviewersAsk {
		t.Errorf("repo = %+v, want the running checkout with the saved reviewers", r)
	}
	if got.GitHub.Poll != running.GitHub.Poll || got.Concurrency != 1 {
		t.Errorf("poll %v concurrency %d, want the running poll and the saved concurrency", got.GitHub.Poll, got.Concurrency)
	}
}

func TestTheBasicSettingsAreTheFewChangedDayToDay(t *testing.T) {
	c, err := Parse([]byte(boxLike))
	if err != nil {
		t.Fatal(err)
	}
	var basic []string
	for _, s := range Settings(c, c, nil) {
		if !s.Basic {
			continue
		}
		if !s.Live {
			t.Errorf("%v is basic but applies only after a restart", s.Path)
		}
		if s.Path[0] != "repos" {
			basic = append(basic, strings.Join(s.Path, "."))
		}
	}
	want := []string{
		"agents.coder.harness", "agents.coder.model", "agents.reviewer.harness", "agents.reviewer.model",
		"review.auto", "review.max_rounds",
		"checkpoints.before_pr", "checkpoints.before_reviewers", "checkpoints.before_merge",
		"concurrency", "default_repo", "spare.repos",
	}
	if !slices.Equal(basic, want) {
		t.Errorf("basic settings = %v, want %v", basic, want)
	}
}
