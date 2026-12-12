package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/validate"
)

// config is the config the daemon runs with now.
func (s *Service) config() config.Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg
}

// ConfigSettings lists every setting of the config file, with the value the
// file holds and, for one that waits for a restart, the value running now.
func (s *Service) ConfigSettings(ctx context.Context) ([]config.Setting, error) {
	_, file, err := s.readConfigFile(ctx)
	if err != nil {
		return nil, err
	}
	return config.Settings(file, s.config(), s.Models(ctx)), nil
}

// SetConfigSetting writes one setting into the config file, keeping its
// comments, and applies it now when it is live. The whole file is checked as
// the daemon checks it at start, so a value it would refuse is refused here
// and the file is left as it was.
func (s *Service) SetConfigSetting(ctx context.Context, path []string, raw json.RawMessage) ([]config.Setting, error) {
	if s.configPath == "" {
		return nil, validate.Errorf("this daemon was started without a config file to edit")
	}
	models := s.Models(ctx)
	s.configWrite.Lock()
	defer s.configWrite.Unlock()
	data, file, err := s.readConfigFile(ctx)
	if err != nil {
		return nil, err
	}
	setting, ok := config.FindSetting(file, models, path)
	if !ok {
		return nil, validate.Errorf("%s is not a setting", strings.Join(path, "."))
	}
	value, err := settingValue(setting, raw)
	if err != nil {
		return nil, err
	}
	edited, err := config.Edit(data, path, value)
	if err != nil {
		return nil, err
	}
	next, err := config.Parse(edited)
	if err != nil {
		return nil, validate.Errorf("%s", err.Error())
	}
	if edited, next, err = clearStrandedModels(edited, file, next, models); err != nil {
		return nil, err
	}
	if err := writeConfigFile(s.configPath, edited); err != nil {
		return nil, err
	}
	if setting.Live {
		s.cfgMu.Lock()
		s.cfg = s.cfg.WithLive(next)
		s.cfgMu.Unlock()
		s.WakeStarts()
		s.WakeSpare()
	}
	slog.Info("config setting saved", "key", strings.Join(path, "."), "live", setting.Live)
	return config.Settings(next, s.config(), models), nil
}

// clearStrandedModels empties the model of a role whose harness the edit
// changed, when the new harness does not list it: opus left on a coder
// moved to Codex would stop it starting. A role whose harness stayed keeps
// its model, listed or not.
func clearStrandedModels(edited []byte, before, after config.Config, models config.Models) ([]byte, config.Config, error) {
	roles := []struct {
		role         string
		before, next string
		model        string
	}{
		{"coder", before.Agents.Coder.Harness, after.Agents.Coder.Harness, after.Agents.Coder.Model},
		{"reviewer", before.Agents.ReviewerHarness(), after.Agents.ReviewerHarness(), after.Agents.Reviewer.Model},
	}
	changed := false
	for _, r := range roles {
		list := models[r.next]
		if r.before == r.next || r.model == "" || len(list) == 0 || slices.Contains(list, r.model) {
			continue
		}
		var err error
		if edited, err = config.Edit(edited, []string{"agents", r.role, "model"}, ""); err != nil {
			return nil, config.Config{}, err
		}
		changed = true
		slog.Info("cleared a model its role's new harness does not run", "role", r.role, "harness", r.next, "model", r.model)
	}
	if !changed {
		return edited, after, nil
	}
	next, err := config.Parse(edited)
	if err != nil {
		return nil, config.Config{}, validate.Errorf("%s", err.Error())
	}
	return edited, next, nil
}

// modelsFresh is how long a harness's model list is kept before it is
// asked again; a new model shows within it.
const modelsFresh = time.Hour

type modelList struct {
	names []string
	at    time.Time
}

// Models are the models each configured harness offers, kept for
// modelsFresh. A harness that cannot list them is left out, so its model is
// set as text, and is asked again a minute later.
func (s *Service) Models(ctx context.Context) config.Models {
	if s.listModels == nil {
		return nil
	}
	cfg := s.config()
	s.modelsMu.Lock()
	defer s.modelsMu.Unlock()
	out := config.Models{}
	for _, name := range s.Harnesses() {
		cached, ok := s.models[name]
		if !ok || s.now().Sub(cached.at) >= modelsFresh {
			h, _ := cfg.Harness(name)
			names, err := s.listModels(ctx, name, h.Command())
			if err != nil {
				// Keep what was listed before, and ask again in a minute
				// rather than on every page load.
				slog.Warn("list a harness's models", "harness", name, "err", err)
				names = cached.names
				cached.at = s.now().Add(time.Minute - modelsFresh)
			} else {
				cached.at = s.now()
			}
			cached.names = names
			s.models[name] = cached
		}
		if len(cached.names) > 0 {
			out[name] = slices.Clone(cached.names)
		}
	}
	return out
}

// readConfigFile is the file's bytes and the config they give; a missing
// file is the defaults.
func (s *Service) readConfigFile(ctx context.Context) ([]byte, config.Config, error) {
	if err := ctx.Err(); err != nil {
		return nil, config.Config{}, err
	}
	if s.configPath == "" {
		return nil, s.config(), nil
	}
	data, err := os.ReadFile(s.configPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, config.Default(), nil
	}
	if err != nil {
		return nil, config.Config{}, fmt.Errorf("read config: %w", err)
	}
	file, err := config.Parse(data)
	if err != nil {
		return nil, config.Config{}, fmt.Errorf("config %s: %w", s.configPath, err)
	}
	return data, file, nil
}

// writeConfigFile replaces the file by a rename, so the deploy check and a
// restarting daemon never read half of it, and keeps its mode.
func writeConfigFile(path string, data []byte) error {
	mode := fs.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	return nil
}

// optionWords are a choice's options as an error names them, "" as unset.
func optionWords(options []string) []string {
	out := slices.Clone(options)
	for i, o := range out {
		if o == "" {
			out[i] = "unset"
		}
	}
	return out
}

// settingValue decodes the page's value for setting into what config.Edit
// writes, and checks it is one the setting takes.
func settingValue(setting config.Setting, raw json.RawMessage) (any, error) {
	key := strings.Join(setting.Path, ".")
	bad := func(want string) error { return validate.Errorf("%s takes %s", setting.Label, want) }
	switch setting.Kind {
	case config.KindBool:
		var v bool
		if json.Unmarshal(raw, &v) != nil {
			return nil, bad("true or false")
		}
		return v, nil
	case config.KindInt:
		var v int
		if json.Unmarshal(raw, &v) != nil || v < setting.Min {
			return nil, bad(fmt.Sprintf("a whole number of at least %d", setting.Min))
		}
		return v, nil
	case config.KindDuration:
		var v string
		if json.Unmarshal(raw, &v) != nil {
			return nil, bad("a duration such as 30s or 5m")
		}
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return nil, bad("a duration such as 30s or 5m")
		}
		return d, nil
	case config.KindChoice:
		var v string
		if json.Unmarshal(raw, &v) != nil || !slices.Contains(setting.Options, v) {
			return nil, bad("one of " + strings.Join(optionWords(setting.Options), ", "))
		}
		return v, nil
	case config.KindChoices:
		var v []string
		if json.Unmarshal(raw, &v) != nil {
			return nil, bad("a list of " + strings.Join(setting.Options, ", "))
		}
		for _, c := range v {
			if !slices.Contains(setting.Options, c) {
				return nil, bad("a list of " + strings.Join(setting.Options, ", "))
			}
		}
		return v, nil
	case config.KindText:
		var v string
		if json.Unmarshal(raw, &v) != nil {
			return nil, bad("text")
		}
		return strings.TrimSpace(v), nil
	case config.KindList:
		var v []string
		if json.Unmarshal(raw, &v) != nil {
			return nil, bad("a list of text")
		}
		out := make([]string, 0, len(v))
		for _, item := range v {
			if item = strings.TrimSpace(item); item != "" {
				out = append(out, item)
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("setting %s: unknown kind %q", key, setting.Kind)
}
