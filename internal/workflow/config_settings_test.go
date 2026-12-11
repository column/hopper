package workflow

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/validate"
)

const settingsYAML = `# Ben's config
concurrency: 5
review: {auto: true, max_rounds: 5}   # the agent review
`

func configured(t *testing.T) (*harness, string) {
	t.Helper()
	h := newHarness(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(settingsYAML), 0o640); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	h.flow.cfg, h.flow.configPath = cfg, path
	return h, path
}

func setConfig(t *testing.T, h *harness, value any, path ...string) ([]config.Setting, error) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return h.flow.SetConfigSetting(h.ctx, path, raw)
}

func TestALiveSettingIsSavedAndAppliesNow(t *testing.T) {
	h, path := configured(t)
	if _, err := setConfig(t, h, false, "review", "auto"); err != nil {
		t.Fatal(err)
	}
	if h.flow.config().Review.Auto {
		t.Error("review.auto still on in the running config")
	}
	got, err := h.flow.Settings(h.ctx, h.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.AgentReview {
		t.Error("a task with no setting of its own still has agent review on")
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "review: {auto: false, max_rounds: 5} # the agent review") || !strings.Contains(string(data), "# Ben's config") {
		t.Errorf("file lost its comments or the edit:\n%s", data)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want the file's 0640", info.Mode().Perm())
	}
}

func TestARestartSettingIsSavedButWaits(t *testing.T) {
	h, path := configured(t)
	settings, err := setConfig(t, h, "2m", "github", "poll")
	if err != nil {
		t.Fatal(err)
	}
	if h.flow.config().GitHub.Poll.String() != "30s" {
		t.Errorf("running poll = %v, want 30s until the restart", h.flow.config().GitHub.Poll)
	}
	for _, s := range settings {
		if strings.Join(s.Path, ".") == "github.poll" && (s.Value != "2m" || s.Running != "30s") {
			t.Errorf("github.poll = %+v, want 2m saved beside 30s running", s)
		}
	}
	if cfg, _ := config.Load(path); cfg.GitHub.Poll.String() != "2m0s" {
		t.Errorf("file poll = %v", cfg.GitHub.Poll)
	}
}

func TestAValueTheDaemonWouldRefuseLeavesTheFile(t *testing.T) {
	h, path := configured(t)
	for name, c := range map[string]struct {
		value any
		path  []string
	}{
		"below the minimum": {0, []string{"concurrency"}},
		"not a choice":      {"maybe", []string{"checkpoints", "before_pr"}},
		"not a duration":    {"soon", []string{"spare", "max_age"}},
		"not a team":        {"no slash", []string{"github", "review_team"}},
		"no such setting":   {1, []string{"nope"}},
	} {
		_, err := setConfig(t, h, c.value, c.path...)
		if !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("%s: err = %v, want invalid input", name, err)
		}
	}
	if data, _ := os.ReadFile(path); string(data) != settingsYAML {
		t.Errorf("file changed:\n%s", data)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("left %s.tmp behind", path)
	}
}
