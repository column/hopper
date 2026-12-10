package task

import "testing"

func TestFoldSettings(t *testing.T) {
	defaults := Settings{AgentReview: true, BeforePR: true, BeforeReviewers: true, BeforeMerge: true}
	if got := FoldSettings(defaults, nil); got != defaults {
		t.Errorf("no events = %+v, want the defaults", got)
	}
	got := FoldSettings(defaults, []SettingChange{
		{SettingAgentReview, false},
		{SettingBeforeMerge, false},
		{SettingAgentReview, true},
		{"unknown", false},
	})
	want := Settings{AgentReview: true, BeforePR: true, BeforeReviewers: true, BeforeMerge: false}
	if got != want {
		t.Errorf("folded = %+v, want %+v", got, want)
	}
	for _, s := range AllSettings {
		if got.On(s) != (s != SettingBeforeMerge) {
			t.Errorf("On(%s) = %v", s, got.On(s))
		}
	}
}

func TestParseSetting(t *testing.T) {
	for in, want := range map[string]Setting{"agent-review": SettingAgentReview, "before_pr": SettingBeforePR, " Before-Merge ": SettingBeforeMerge} {
		if got, err := ParseSetting(in); err != nil || got != want {
			t.Errorf("ParseSetting(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := ParseSetting("auto_merge"); err == nil {
		t.Error("an unknown setting parsed")
	}
}
