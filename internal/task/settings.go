package task

import (
	"fmt"
	"strings"
)

// Setting is one of a task's toggles: whether the agent review runs, and
// whether Ben is asked at each checkpoint.
type Setting string

const (
	SettingAgentReview     Setting = "agent_review"
	SettingBeforePR        Setting = "before_pr"
	SettingBeforeReviewers Setting = "before_reviewers"
	SettingBeforeMerge     Setting = "before_merge"
)

// AllSettings is every setting, in the order the page shows them.
var AllSettings = []Setting{SettingAgentReview, SettingBeforePR, SettingBeforeReviewers, SettingBeforeMerge}

// ParseSetting reads a setting's name; a dash may stand for the underscore.
func ParseSetting(name string) (Setting, error) {
	s := Setting(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), "-", "_"))
	for _, known := range AllSettings {
		if s == known {
			return s, nil
		}
	}
	names := make([]string, len(AllSettings))
	for i, known := range AllSettings {
		names[i] = string(known)
	}
	return "", fmt.Errorf("no setting %q (settings: %s)", name, strings.Join(names, ", "))
}

// Settings are a task's toggles. A checkpoint that is on asks Ben with a
// card; off, hopper does the step itself.
type Settings struct {
	AgentReview     bool `json:"agent_review"`
	BeforePR        bool `json:"before_pr"`
	BeforeReviewers bool `json:"before_reviewers"`
	BeforeMerge     bool `json:"before_merge"`
}

// SettingChange is one setting.changed event.
type SettingChange struct {
	Setting Setting
	On      bool
}

// FoldSettings folds the task's setting events, oldest first, over the
// daemon's defaults.
func FoldSettings(defaults Settings, changes []SettingChange) Settings {
	s := defaults
	for _, c := range changes {
		s.set(c.Setting, c.On)
	}
	return s
}

// On reports whether setting is on.
func (s Settings) On(setting Setting) bool {
	switch setting {
	case SettingAgentReview:
		return s.AgentReview
	case SettingBeforePR:
		return s.BeforePR
	case SettingBeforeReviewers:
		return s.BeforeReviewers
	case SettingBeforeMerge:
		return s.BeforeMerge
	}
	return false
}

func (s *Settings) set(setting Setting, on bool) {
	switch setting {
	case SettingAgentReview:
		s.AgentReview = on
	case SettingBeforePR:
		s.BeforePR = on
	case SettingBeforeReviewers:
		s.BeforeReviewers = on
	case SettingBeforeMerge:
		s.BeforeMerge = on
	}
}
