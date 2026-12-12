package workflow

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/validate"
)

var testModels = map[string][]string{
	config.HarnessClaude: {"fable", "opus", "sonnet", "haiku"},
	config.HarnessCodex:  {"gpt-6.3-astra", "gpt-6.2-sol"},
}

// withModels gives the harness a config file whose coder is Claude on opus
// and whose reviewer is Codex on gpt-6.3-astra, and lists testModels.
func withModels(t *testing.T) (*harness, string, *int) {
	t.Helper()
	h, path := configured(t)
	asked := 0
	h.flow.listModels = func(_ context.Context, name string, _ []string) ([]string, error) {
		asked++
		return testModels[name], nil
	}
	for _, edit := range []struct {
		value any
		path  []string
	}{
		{"opus", []string{"agents", "coder", "model"}},
		{"codex", []string{"agents", "reviewer", "harness"}},
		{"gpt-6.3-astra", []string{"agents", "reviewer", "model"}},
	} {
		if _, err := setConfig(t, h, edit.value, edit.path...); err != nil {
			t.Fatalf("set %v: %v", edit.path, err)
		}
	}
	return h, path, &asked
}

func settingAt(settings []config.Setting, key string) config.Setting {
	for _, s := range settings {
		if strings.Join(s.Path, ".") == key {
			return s
		}
	}
	return config.Setting{}
}

func TestAModelIsAChoiceOfItsHarnessesModels(t *testing.T) {
	h, _, _ := withModels(t)
	settings, err := h.flow.ConfigSettings(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	coder := settingAt(settings, "agents.coder.model")
	if coder.Kind != config.KindChoice || !slices.Equal(coder.Options, []string{"", "fable", "opus", "sonnet", "haiku"}) {
		t.Errorf("coder model = %s %v, want a choice of the default and Claude's models", coder.Kind, coder.Options)
	}
	reviewer := settingAt(settings, "agents.reviewer.model")
	if reviewer.Kind != config.KindChoice || !slices.Equal(reviewer.Options, []string{"", "gpt-6.3-astra", "gpt-6.2-sol"}) {
		t.Errorf("reviewer model = %s %v, want a choice of the default and Codex's models", reviewer.Kind, reviewer.Options)
	}
	_, err = setConfig(t, h, "gpt-6.3-astra", "agents", "coder", "model")
	if !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a Codex model on the Claude coder: err = %v, want it refused", err)
	}
}

func TestSwappingHarnessesClearsModelsTheNewHarnessDoesNotRun(t *testing.T) {
	h, path, _ := withModels(t)
	settings, err := setConfig(t, h, "codex", "agents", "coder", "harness")
	if err != nil {
		t.Fatal(err)
	}
	if s := settingAt(settings, "agents.coder.model"); s.Value != "" || !slices.Contains(s.Options, "gpt-6.2-sol") {
		t.Errorf("coder model after moving to Codex = %q of %v, want the default of Codex's models", s.Value, s.Options)
	}
	if got := h.flow.config().Agents.Reviewer.Model; got != "gpt-6.3-astra" {
		t.Errorf("reviewer model = %q, want gpt-6.3-astra kept: its harness did not change", got)
	}
	if _, err := setConfig(t, h, "claude", "agents", "reviewer", "harness"); err != nil {
		t.Fatal(err)
	}
	if _, err := setConfig(t, h, "sonnet", "agents", "reviewer", "model"); err != nil {
		t.Fatal(err)
	}
	if got := h.flow.config().Agents; got.Coder != (config.Agent{Harness: "codex"}) || got.Reviewer != (config.Agent{Harness: "claude", Model: "sonnet"}) {
		t.Errorf("running agents = %+v, want a Codex coder on its default and a Claude reviewer on sonnet", got)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "opus") || strings.Contains(string(data), "astra") {
		t.Errorf("file kept a model its harness does not run:\n%s", data)
	}
}

func TestAModelNotListedStaysWhileItsRolesHarnessDoes(t *testing.T) {
	h, path, _ := withModels(t)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), "opus", "claude-opus-5-5", 1)), 0o640); err != nil {
		t.Fatal(err)
	}
	settings, err := setConfig(t, h, "", "agents", "reviewer", "harness")
	if err != nil {
		t.Fatal(err)
	}
	if got := h.flow.config().Agents; got.Coder.Model != "claude-opus-5-5" || got.Reviewer.Model != "gpt-6.3-astra" {
		t.Errorf("agents = %+v, want both models kept: neither role's harness changed", got)
	}
	if s := settingAt(settings, "agents.coder.model"); !slices.Contains(s.Options, "claude-opus-5-5") {
		t.Errorf("coder model options %v leave out the model the file holds", s.Options)
	}
}

func TestModelsAreListedOnceAnHour(t *testing.T) {
	h, _, asked := withModels(t)
	before := *asked
	now := h.flow.now()
	for range 3 {
		h.flow.Models(h.ctx)
	}
	if *asked != before {
		t.Errorf("listed %d more times within the hour, want none", *asked-before)
	}
	h.flow.now = func() time.Time { return now.Add(modelsFresh) }
	h.flow.Models(h.ctx)
	if *asked != before+2 {
		t.Errorf("listed %d more times after an hour, want one per harness", *asked-before)
	}
}

func TestAHarnessThatCannotListItsModelsTakesText(t *testing.T) {
	h, _ := configured(t)
	h.flow.listModels = func(_ context.Context, name string, _ []string) ([]string, error) {
		if name == config.HarnessCodex {
			return nil, errors.New("codex: no such subcommand")
		}
		return testModels[name], nil
	}
	settings, err := h.flow.ConfigSettings(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s := settingAt(settings, "agents.reviewer.model"); s.Kind != config.KindText {
		t.Errorf("reviewer model on Codex = %s, want text when Codex lists nothing", s.Kind)
	}
	if s := settingAt(settings, "agents.coder.model"); s.Kind != config.KindChoice {
		t.Errorf("coder model on Claude = %s, want a choice", s.Kind)
	}
}
