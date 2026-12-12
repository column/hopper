package task

import "testing"

func TestStepOf(t *testing.T) {
	for _, c := range []struct {
		kind, stage          string
		deployed, validating bool
		want                 Step
	}{
		{"task", "queued", false, false, StepTodo},
		{"task", "coding", false, false, StepCoding},
		{"task", "review", false, false, StepCoding},
		{"task", "pr", false, false, StepShipping},
		{"task", "rollout", false, false, StepShipping},
		{"task", "landing", false, false, StepShipping},
		{"task", "landed", false, false, StepShipping},
		{"task", "landed", true, false, StepDone},
		{"task", "pr", true, false, StepDone},
		{"task", "closed", false, false, StepDone},
		{"task", "landed", true, true, StepValidating},
		{"task", "pr", false, true, StepValidating},
		{"task", "closed", false, true, StepValidating},
		{"task", "coding", false, true, StepCoding},
		{"task", "checking", true, false, StepValidating},
		{"plan", "implementing", false, false, ""},
		{"chat", "", false, false, ""},
	} {
		if got := StepOf(c.kind, c.stage, c.deployed, c.validating); got != c.want {
			t.Errorf("StepOf(%s, %s, %v, %v) = %q, want %q", c.kind, c.stage, c.deployed, c.validating, got, c.want)
		}
	}
}
