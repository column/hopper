package config

import (
	"slices"
)

// SettingKind is how the page edits a setting's value.
type SettingKind string

const (
	KindBool     SettingKind = "bool"     // a bool
	KindInt      SettingKind = "int"      // an int, at least Min
	KindDuration SettingKind = "duration" // text Go reads as a duration: 30s, 5m
	KindChoice   SettingKind = "choice"   // one of Options; "" for an optional one left unset
	KindChoices  SettingKind = "choices"  // a list of Options
	KindText     SettingKind = "text"
	KindList     SettingKind = "list" // a list of text
)

// Setting is one key of the config file, for a page that shows and edits it.
// Live settings apply as soon as they are saved; the rest at the daemon's
// next start.
type Setting struct {
	Path    []string    `json:"path"`
	Group   string      `json:"group"`
	Label   string      `json:"label"`
	Help    string      `json:"help,omitempty"`
	Kind    SettingKind `json:"kind"`
	Options []string    `json:"options,omitempty"`
	Min     int         `json:"min,omitempty"`
	Live    bool        `json:"live"`
	// Basic settings are the few changed day to day; the page folds the
	// rest under Advanced.
	Basic bool `json:"basic,omitempty"`
	Value any  `json:"value"`
	// Running is the value the daemon runs with, when it is not Value: a
	// setting saved since the start that applies at the next one.
	Running any `json:"running,omitempty"`
}

type settingDef struct {
	Setting
	get func(Config) any
}

func (c Config) harnessNames() []string { return sortedKeys(c.harness) }

// Models are the models each harness offers, by harness name. A harness
// with none listed takes a model as text.
type Models map[string][]string

// modelSetting is the setting of a role's model run by harness h: a choice
// of h's models when they are known, else text. "" is the harness's
// default, and a model the list lacks stays a choice, so the page shows what
// the file holds.
func modelSetting(s Setting, models Models, h, current string) Setting {
	list := models[h]
	if len(list) == 0 {
		s.Kind, s.Help = KindText, "Empty is the harness's default."
		return s
	}
	s.Kind = KindChoice
	s.Options = append([]string{""}, list...)
	if current != "" && !slices.Contains(list, current) {
		s.Options = append(s.Options, current)
	}
	return s
}

// settingDefs is every key of the file, in the order the page shows them.
func settingDefs(c Config, models Models) []settingDef {
	harnesses := c.harnessNames()
	repos := c.RepoNames()
	ask := []string{string(CheckpointAsk), string(CheckpointAuto)}
	defs := []settingDef{
		{Setting{Path: []string{"agents", "coder", "harness"}, Group: "Agents", Label: "Coder harness", Kind: KindChoice, Options: harnesses, Live: true, Basic: true},
			func(c Config) any { return c.Agents.Coder.Harness }},
		{modelSetting(Setting{Path: []string{"agents", "coder", "model"}, Group: "Agents", Label: "Coder model", Live: true, Basic: true}, models, c.Agents.Coder.Harness, c.Agents.Coder.Model),
			func(c Config) any { return c.Agents.Coder.Model }},
		{Setting{Path: []string{"agents", "reviewer", "harness"}, Group: "Agents", Label: "Reviewer harness", Help: "Unset is the harness the coder is not using.", Kind: KindChoice, Options: append([]string{""}, harnesses...), Live: true, Basic: true},
			func(c Config) any { return c.Agents.Reviewer.Harness }},
		{modelSetting(Setting{Path: []string{"agents", "reviewer", "model"}, Group: "Agents", Label: "Reviewer model", Live: true, Basic: true}, models, c.Agents.ReviewerHarness(), c.Agents.Reviewer.Model),
			func(c Config) any { return c.Agents.Reviewer.Model }},

		{Setting{Path: []string{"review", "auto"}, Group: "Review", Label: "Agent review", Help: "A reviewer agent reviews finished code first. A task's own setting overrides it.", Kind: KindBool, Live: true, Basic: true},
			func(c Config) any { return c.Review.Auto }},
		{Setting{Path: []string{"review", "max_rounds"}, Group: "Review", Label: "Most review rounds", Kind: KindInt, Min: 1, Live: true, Basic: true},
			func(c Config) any { return c.Review.MaxRounds }},
		{Setting{Path: []string{"checkpoints", "before_pr"}, Group: "Review", Label: "Before the PR", Help: "Ask raises a card; auto goes ahead. A task's own setting overrides it.", Kind: KindChoice, Options: ask, Live: true, Basic: true},
			func(c Config) any { return string(c.Checkpoints.BeforePR) }},
		{Setting{Path: []string{"checkpoints", "before_reviewers"}, Group: "Review", Label: "Before reviewers", Kind: KindChoice, Options: ask, Live: true, Basic: true},
			func(c Config) any { return string(c.Checkpoints.BeforeReviewers) }},
		{Setting{Path: []string{"checkpoints", "before_merge"}, Group: "Review", Label: "Before the merge", Kind: KindChoice, Options: ask, Live: true, Basic: true},
			func(c Config) any { return string(c.Checkpoints.BeforeMerge) }},

		{Setting{Path: []string{"concurrency"}, Group: "Queue", Label: "Tasks at once", Help: "Tasks in coding or review at once; the rest wait in line.", Kind: KindInt, Min: 1, Live: true, Basic: true},
			func(c Config) any { return c.Concurrency }},
		{Setting{Path: []string{"default_repo"}, Group: "Queue", Label: "Default repo", Kind: KindChoice, Options: append([]string{""}, repos...), Live: true, Basic: true},
			func(c Config) any { return c.DefaultRepo }},
		{Setting{Path: []string{"spare", "repos"}, Group: "Queue", Label: "Warm chats", Help: "Repos that keep a chat started and ready.", Kind: KindChoices, Options: repos, Live: true, Basic: true},
			func(c Config) any { return nonNil(c.Spare.Repos) }},
		{Setting{Path: []string{"spare", "harness"}, Group: "Queue", Label: "Warm chat harness", Kind: KindChoice, Options: harnesses, Live: true},
			func(c Config) any { return c.Spare.Harness }},
		{Setting{Path: []string{"spare", "max_age"}, Group: "Queue", Label: "Warm chat age", Help: "A warm chat older than this is replaced.", Kind: KindDuration, Live: true},
			func(c Config) any { return FormatDuration(c.Spare.MaxAge) }},
		{Setting{Path: []string{"worktrees_dir"}, Group: "Queue", Label: "Worktrees", Kind: KindText},
			func(c Config) any { return c.WorktreesDir }},

		{Setting{Path: []string{"linear", "close_state"}, Group: "Linear", Label: "Close state", Help: "Where a finished ticket moves.", Kind: KindText, Live: true},
			func(c Config) any { return c.Linear.CloseState }},
		{Setting{Path: []string{"linear", "agent_states"}, Group: "Linear", Label: "Agent states", Help: "The states an agent may move its ticket to.", Kind: KindList, Live: true},
			func(c Config) any { return nonNil(c.Linear.AgentStates) }},
		{Setting{Path: []string{"linear", "poll"}, Group: "Linear", Label: "Poll", Kind: KindDuration},
			func(c Config) any { return FormatDuration(c.Linear.Poll) }},

		{Setting{Path: []string{"github", "review_team"}, Group: "GitHub", Label: "Review team", Help: "org/slug of the team the reviewers card lists. Empty suggests code owners.", Kind: KindText, Live: true},
			func(c Config) any { return c.GitHub.ReviewTeam }},
		{Setting{Path: []string{"github", "poll"}, Group: "GitHub", Label: "Poll", Kind: KindDuration},
			func(c Config) any { return FormatDuration(c.GitHub.Poll) }},
		{Setting{Path: []string{"github", "app_id"}, Group: "GitHub", Label: "App ID", Help: "0 reads PRs with the gh login.", Kind: KindInt},
			func(c Config) any { return int(c.GitHub.App.ID) }},
		{Setting{Path: []string{"github", "app_key"}, Group: "GitHub", Label: "App key file", Kind: KindText},
			func(c Config) any { return c.GitHub.App.Key }},
		{Setting{Path: []string{"github", "app_org"}, Group: "GitHub", Label: "App org", Help: "Empty is the one org of the repos.", Kind: KindText},
			func(c Config) any { return c.GitHub.App.Org }},

		{Setting{Path: []string{"supervisor", "max_failures"}, Group: "Sessions", Label: "Restarts before giving up", Kind: KindInt, Min: 1},
			func(c Config) any { return c.Supervisor.MaxFailures }},
		{Setting{Path: []string{"supervisor", "start_stagger"}, Group: "Sessions", Label: "Start stagger", Kind: KindDuration},
			func(c Config) any { return FormatDuration(c.Supervisor.StartStagger) }},
	}
	for _, name := range harnesses {
		defs = append(defs, settingDef{Setting{Path: []string{"harness", name, "command"}, Group: "Sessions", Label: name + " command", Help: "The program and its fixed flags.", Kind: KindList},
			func(c Config) any { h, _ := c.Harness(name); return nonNil(h.Command()) }})
	}
	for _, name := range repos {
		group := "Repo " + name
		repo := func(c Config) Repo { r, _ := c.Repo(name); return r }
		p := func(key string) []string { return []string{"repos", name, key} }
		defs = append(defs,
			settingDef{Setting{Path: p("reviewers"), Group: group, Label: "Reviewers", Help: "Ask raises a reviewers card; skip asks for none.", Kind: KindChoice, Options: []string{string(ReviewersAsk), string(ReviewersSkip)}, Live: true, Basic: true},
				func(c Config) any { return string(repo(c).Reviewers) }},
			settingDef{Setting{Path: p("reviewbot"), Group: group, Label: "Reviewbot", Kind: KindBool, Live: true},
				func(c Config) any { return repo(c).Reviewbot }},
			settingDef{Setting{Path: p("land"), Group: group, Label: "Lands by", Help: "pr: a pull request. main: the coder lands on main with the land command.", Kind: KindChoice, Options: []string{string(LandPR), string(LandMain)}, Live: true, Basic: true},
				func(c Config) any { return string(repo(c).Land) }},
			settingDef{Setting{Path: p("land_command"), Group: group, Label: "Land command", Help: "{title} is the ticket's ID and title.", Kind: KindText, Live: true},
				func(c Config) any { return repo(c).LandCommand }},
			settingDef{Setting{Path: p("deploy_command"), Group: group, Label: "Deploy command", Kind: KindText, Live: true},
				func(c Config) any { return repo(c).DeployCommand }},
			settingDef{Setting{Path: p("prod_deploy_comment"), Group: group, Label: "Ends on the prod-live comment", Help: "A merged PR ships when the deploy bot comments that every service deployed.", Kind: KindBool, Live: true},
				func(c Config) any { return repo(c).ProdDeployComment }},
			settingDef{Setting{Path: p("vendor"), Group: group, Label: "Vendor", Help: "Run go mod vendor in each new worktree.", Kind: KindBool, Live: true},
				func(c Config) any { return repo(c).Vendor }},
			settingDef{Setting{Path: p("path"), Group: group, Label: "Checkout", Kind: KindText},
				func(c Config) any { return repo(c).Path }},
			settingDef{Setting{Path: p("github"), Group: group, Label: "GitHub repo", Kind: KindText},
				func(c Config) any { return repo(c).GitHub }},
		)
	}
	return defs
}

// Settings lists every setting of the file, with the value it holds, beside
// running, the config the daemon runs with.
func Settings(file, running Config, models Models) []Setting {
	defs := settingDefs(file, models)
	out := make([]Setting, 0, len(defs))
	for _, d := range defs {
		s := d.Setting
		s.Value = d.get(file)
		if !s.Live {
			if r := d.get(running); !equalValue(r, s.Value) {
				s.Running = r
			}
		}
		out = append(out, s)
	}
	return out
}

// FindSetting is the setting at path in c, if the file has one there.
func FindSetting(c Config, models Models, path []string) (Setting, bool) {
	for _, d := range settingDefs(c, models) {
		if slices.Equal(d.Path, path) {
			return d.Setting, true
		}
	}
	return Setting{}, false
}

// WithLive is c with next's live settings: what a saved file changes in a
// running daemon. Repos keep c's set and their checkouts; a repo next adds
// or drops waits for the start.
func (c Config) WithLive(next Config) Config {
	out := c
	out.Concurrency = next.Concurrency
	out.DefaultRepo = next.DefaultRepo
	out.Agents = next.Agents
	out.Review = next.Review
	out.Checkpoints = next.Checkpoints
	out.Linear.CloseState = next.Linear.CloseState
	out.Linear.AgentStates = slices.Clone(next.Linear.AgentStates)
	out.GitHub.ReviewTeam = next.GitHub.ReviewTeam
	out.Spare = Spare{Repos: slices.Clone(next.Spare.Repos), Harness: next.Spare.Harness, MaxAge: next.Spare.MaxAge}
	if _, ok := c.repos[out.DefaultRepo]; !ok {
		out.DefaultRepo = c.DefaultRepo
	}
	out.Spare.Repos = slices.DeleteFunc(out.Spare.Repos, func(name string) bool { _, ok := c.repos[name]; return !ok })
	out.repos = make(map[string]Repo, len(c.repos))
	for name, r := range c.repos {
		if n, ok := next.repos[name]; ok {
			r.Vendor, r.Reviewers, r.Reviewbot, r.Land, r.LandCommand, r.DeployCommand = n.Vendor, n.Reviewers, n.Reviewbot, n.Land, n.LandCommand, n.DeployCommand
			r.ProdDeployComment = n.ProdDeployComment
		}
		out.repos[name] = r
	}
	return out
}

func equalValue(a, b any) bool {
	as, aok := a.([]string)
	bs, bok := b.([]string)
	if aok || bok {
		return aok && bok && slices.Equal(as, bs)
	}
	return a == b
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return slices.Clone(s)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
