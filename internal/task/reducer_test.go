package task

import (
	"testing"
	"time"
)

func TestReduce(t *testing.T) {
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	idle := []Session{{Running: false}}
	running := []Session{{Running: false}, {Running: true}}
	tests := []struct {
		rule       int
		name       string
		pending    string
		in         Input
		wantState  State
		wantReason string
	}{
		{rule: 1, name: "snoozed until a date that has not passed", pending: "snoozes are not built yet"},
		{
			rule: 2, name: "one open request",
			in:        Input{Stage: "coding", Sessions: idle, OpenRequests: []Request{{Title: "Tabs or spaces?", CreatedAt: t0}}},
			wantState: NeedsYou, wantReason: "Tabs or spaces?",
		},
		{
			rule: 2, name: "the oldest of several requests, plus a count",
			in: Input{Stage: "coding", Sessions: idle, OpenRequests: []Request{
				{Title: "newer", CreatedAt: t0.Add(time.Minute)},
				{Title: "oldest", CreatedAt: t0},
				{Title: "newest", CreatedAt: t0.Add(time.Hour)},
			}},
			wantState: NeedsYou, wantReason: "oldest (+2 more)",
		},
		{
			rule: 2, name: "an open request wins over a running turn",
			in:        Input{Stage: "coding", Sessions: running, OpenRequests: []Request{{Title: "q", CreatedAt: t0}}},
			wantState: NeedsYou, wantReason: "q",
		},
		{
			rule: 3, name: "a session mid-turn shows the stage and the next step",
			in:        Input{Stage: "coding", Sessions: running, BriefNext: []string{"write the reducer", "test it"}},
			wantState: Working, wantReason: "coding: write the reducer",
		},
		{
			rule: 3, name: "a session mid-turn with no brief yet",
			in:        Input{Stage: "coding", Sessions: running},
			wantState: Working, wantReason: "coding",
		},
		{rule: 4, name: "a wait exists", pending: "waits are not built yet"},
		{rule: 5, name: "queued over the concurrency cap", pending: "the concurrency cap is not built yet"},
		{
			rule: 6, name: "idle with nothing asked",
			in:        Input{Stage: "coding", Sessions: idle},
			wantState: NeedsYou, wantReason: "idle, nothing asked",
		},
		{
			rule: 6, name: "no live session",
			in:        Input{Stage: "coding"},
			wantState: NeedsYou, wantReason: "no session is running",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.pending != "" {
				t.Skipf("rule %d pending: %s", tt.rule, tt.pending)
			}
			state, reason := Reduce(tt.in)
			if state != tt.wantState || reason != tt.wantReason {
				t.Errorf("rule %d: got %q %q, want %q %q", tt.rule, state, reason, tt.wantState, tt.wantReason)
			}
		})
	}
}
