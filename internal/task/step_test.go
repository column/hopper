package task

import "testing"

func TestStepOf(t *testing.T) {
	for _, c := range []struct {
		kind, stage string
		deployed    bool
		want        Step
	}{
		{"task", "queued", false, StepTodo},
		{"task", "coding", false, StepCoding},
		{"task", "review", false, StepCoding},
		{"task", "pr", false, StepShipping},
		{"task", "rollout", false, StepShipping},
		{"task", "landing", false, StepShipping},
		{"task", "landed", false, StepShipping},
		{"task", "landed", true, StepDone},
		{"task", "pr", true, StepDone},
		{"task", "closed", false, StepDone},
		{"plan", "implementing", false, ""},
		{"chat", "", false, ""},
	} {
		if got := StepOf(c.kind, c.stage, c.deployed); got != c.want {
			t.Errorf("StepOf(%s, %s, %v) = %q, want %q", c.kind, c.stage, c.deployed, got, c.want)
		}
	}
}
