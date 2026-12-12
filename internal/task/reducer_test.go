package task

import (
	"testing"
	"time"
)

func TestReduce(t *testing.T) {
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	created := t0.Add(-time.Hour)
	idle := []Session{{Running: false, LastEventAt: t0.Add(2 * time.Minute)}}
	running := []Session{{Running: false, LastEventAt: t0.Add(3 * time.Minute)}, {Running: true, LastEventAt: t0.Add(time.Minute)}}
	tests := []struct {
		rule       int
		name       string
		pending    string
		in         Input
		wantState  State
		wantReason string
		wantSince  time.Time
	}{
		{
			rule: 2, name: "one open request",
			in:        Input{Stage: "coding", Sessions: idle, OpenRequests: []Request{{Title: "Tabs or spaces?", CreatedAt: t0}}},
			wantState: NeedsYou, wantReason: "Tabs or spaces?", wantSince: t0,
		},
		{
			rule: 2, name: "the oldest of several requests, plus a count",
			in: Input{Stage: "coding", Sessions: idle, OpenRequests: []Request{
				{Title: "newer", CreatedAt: t0.Add(time.Minute)},
				{Title: "oldest", CreatedAt: t0},
				{Title: "newest", CreatedAt: t0.Add(time.Hour)},
			}},
			wantState: NeedsYou, wantReason: "oldest (+2 more)", wantSince: t0,
		},
		{
			rule: 2, name: "an ask from the laptop is the task's wait, over a run's",
			in: Input{Stage: "coding", Sessions: idle, Waits: []Wait{{Reason: "Run on bastion: roll the pods", Since: t0}},
				Asks: []Request{{Title: "Enter your YubiKey PIN: the bastion for 4 approved steps is waiting on it", CreatedAt: t0.Add(time.Minute)}}},
			wantState: Waiting, wantReason: "Enter your YubiKey PIN: the bastion for 4 approved steps is waiting on it", wantSince: t0.Add(time.Minute),
		},
		{
			rule: 2, name: "an open request wins over a running turn",
			in:        Input{Stage: "coding", Sessions: running, OpenRequests: []Request{{Title: "q", CreatedAt: t0}}},
			wantState: NeedsYou, wantReason: "q", wantSince: t0,
		},
		{
			rule: 3, name: "a session mid-turn shows the stage and the next step",
			in:        Input{Stage: "coding", Sessions: running, BriefTodo: []string{"write the reducer", "test it"}},
			wantState: Working, wantReason: "coding: write the reducer", wantSince: t0.Add(time.Minute),
		},
		{
			rule: 3, name: "a session mid-turn with no brief yet",
			in:        Input{Stage: "coding", CreatedAt: created, Sessions: running},
			wantState: Working, wantReason: "coding", wantSince: t0.Add(time.Minute),
		},
		{
			rule: 3, name: "a paused task whose turn is still running works until it ends",
			in:        Input{Stage: "coding", Sessions: running, Paused: "the schema changed", PausedAt: t0},
			wantState: Working, wantReason: "coding", wantSince: t0.Add(time.Minute),
		},
		{
			rule: 4, name: "a paused task waits to be resumed, before its other waits",
			in: Input{Stage: "coding", Sessions: idle, Paused: "the schema changed", PausedAt: t0.Add(4 * time.Minute),
				Waits: []Wait{{Reason: "CI", Since: t0}}},
			wantState: Waiting, wantReason: "Paused: the schema changed", wantSince: t0.Add(4 * time.Minute),
		},
		{
			rule: 4, name: "a wait shows its reason and since when",
			in:        Input{Stage: "coding", Sessions: idle, Waits: []Wait{{Reason: "Run on laptop: list clusters", Since: t0.Add(5 * time.Minute)}}},
			wantState: Waiting, wantReason: "Run on laptop: list clusters", wantSince: t0.Add(5 * time.Minute),
		},
		{
			rule: 4, name: "the oldest of several waits, plus a count",
			in: Input{Stage: "coding", Sessions: idle, Waits: []Wait{
				{Reason: "newer", Since: t0.Add(time.Hour)},
				{Reason: "oldest", Since: t0},
			}},
			wantState: Waiting, wantReason: "oldest (+1 more)", wantSince: t0,
		},
		{
			rule: 4, name: "a running turn wins over a wait",
			in:        Input{Stage: "coding", Sessions: running, Waits: []Wait{{Reason: "w", Since: t0}}},
			wantState: Working, wantReason: "coding", wantSince: t0.Add(time.Minute),
		},
		{
			rule: 4, name: "an open request wins over a wait",
			in:        Input{Stage: "coding", Sessions: idle, OpenRequests: []Request{{Title: "q", CreatedAt: t0}}, Waits: []Wait{{Reason: "w", Since: t0}}},
			wantState: NeedsYou, wantReason: "q", wantSince: t0,
		},
		{
			rule: 4, name: "between turns of the agent review",
			in:        Input{Stage: "review", Sessions: idle, AgentReview: "Agent review: the coder is answering round 1"},
			wantState: Working, wantReason: "Agent review: the coder is answering round 1", wantSince: t0.Add(2 * time.Minute),
		},
		{
			rule: 4, name: "an open request wins over the agent review",
			in:        Input{Stage: "review", Sessions: idle, AgentReview: "r", OpenRequests: []Request{{Title: "q", CreatedAt: t0}}},
			wantState: NeedsYou, wantReason: "q", wantSince: t0,
		},
		{
			rule: 5, name: "queued over the concurrency cap",
			in:        Input{Kind: "task", Stage: "queued", CreatedAt: created, OverCap: true},
			wantState: Waiting, wantReason: "In line to start", wantSince: created,
		},
		{
			rule: 5, name: "a wait wins over the line",
			in:        Input{Kind: "task", Stage: "queued", CreatedAt: created, OverCap: true, Waits: []Wait{{Reason: "Blocked by ENG-2", Since: t0}}},
			wantState: Waiting, wantReason: "Blocked by ENG-2", wantSince: t0,
		},
		{
			rule: 5, name: "an open request wins over the line",
			in:        Input{Kind: "task", Stage: "queued", CreatedAt: created, OverCap: true, OpenRequests: []Request{{Title: "Could not start ENG-1: boom", CreatedAt: t0}}},
			wantState: NeedsYou, wantReason: "Could not start ENG-1: boom", wantSince: t0,
		},
		{
			rule: 5, name: "queued, and the daemon stopped trying to start it",
			in:        Input{Kind: "task", Stage: "queued", CreatedAt: created, StartFailed: "git fetch: no network"},
			wantState: NeedsYou, wantReason: "Not started: git fetch: no network", wantSince: created,
		},
		{
			rule: 5, name: "the cap does not apply once a task has started",
			in:        Input{Kind: "task", Stage: "coding", CreatedAt: created, OverCap: true},
			wantState: NeedsYou, wantReason: "no session is running", wantSince: created,
		},
		{
			rule: 5, name: "queued with no kind is a task",
			in:        Input{Stage: "queued", CreatedAt: created},
			wantState: Working, wantReason: "Starting", wantSince: created,
		},
		{
			rule: 5, name: "queued under the cap (5a)",
			in:        Input{Kind: "task", Stage: "queued", CreatedAt: created},
			wantState: Working, wantReason: "Starting", wantSince: created,
		},
		{
			rule: 6, name: "an idle chat with nothing open is Ben's turn (6a)",
			in:        Input{Kind: "chat", CreatedAt: created, Sessions: idle},
			wantState: NeedsYou, wantReason: "Your turn", wantSince: t0.Add(2 * time.Minute),
		},
		{
			rule: 6, name: "an idle chat that stopped with todos open (6a)",
			in:        Input{Kind: "chat", CreatedAt: created, Sessions: idle, BriefTodo: []string{"a", "b"}},
			wantState: NeedsYou, wantReason: "Stopped with 2 todos open", wantSince: t0.Add(2 * time.Minute),
		},
		{
			rule: 3, name: "a working chat shows its first todo with no stage before it",
			in:        Input{Kind: "chat", CreatedAt: created, Sessions: running, BriefTodo: []string{"read the logs"}},
			wantState: Working, wantReason: "read the logs", wantSince: t0.Add(time.Minute),
		},
		{
			rule: 6, name: "idle with nothing asked",
			in:        Input{Stage: "coding", CreatedAt: created, Sessions: idle},
			wantState: NeedsYou, wantReason: "idle, nothing asked", wantSince: t0.Add(2 * time.Minute),
		},
		{
			rule: 6, name: "idle with every todo finished",
			in:        Input{Stage: "coding", CreatedAt: created, Sessions: idle, BriefDone: 2},
			wantState: NeedsYou, wantReason: ReasonFinished, wantSince: t0.Add(2 * time.Minute),
		},
		{
			rule: 6, name: "idle with a todo still open is not finished",
			in:        Input{Stage: "coding", CreatedAt: created, Sessions: idle, BriefTodo: []string{"demo"}, BriefDone: 2},
			wantState: NeedsYou, wantReason: "idle, nothing asked", wantSince: t0.Add(2 * time.Minute),
		},
		{
			rule: 6, name: "no live session",
			in:        Input{Stage: "coding", CreatedAt: created},
			wantState: NeedsYou, wantReason: "no session is running", wantSince: created,
		},
		{
			rule: 6, name: "a session that has not reported yet is as old as the task",
			in:        Input{Stage: "coding", CreatedAt: created, Sessions: []Session{{}}},
			wantState: NeedsYou, wantReason: "idle, nothing asked", wantSince: created,
		},
		{
			rule: 6, name: "a plan whose session has not started",
			in:        Input{Kind: "plan", Stage: "shaping", CreatedAt: created},
			wantState: Working, wantReason: ReasonStarting, wantSince: created,
		},
		{
			rule: 6, name: "a closed ticket reopened for a later check, its checker not started",
			in:        Input{Kind: "task", Stage: "checking", CreatedAt: created},
			wantState: Working, wantReason: ReasonChecking, wantSince: created,
		},
		{
			rule: 6, name: "a checker hopper stopped trying to start",
			in:        Input{Kind: "task", Stage: "checking", CreatedAt: created, StartFailed: "no repo"},
			wantState: NeedsYou, wantReason: "Checker not started: no repo", wantSince: created,
		},
		{
			rule: 6, name: "a plan hopper stopped trying to start",
			in:        Input{Kind: "plan", Stage: "shaping", CreatedAt: created, StartFailed: "no repo"},
			wantState: NeedsYou, wantReason: "Not started: no repo", wantSince: created,
		},
		{
			rule: 6, name: "a plan idle while it is shaped",
			in:        Input{Kind: "plan", Stage: "shaping", CreatedAt: created, Sessions: idle},
			wantState: NeedsYou, wantReason: "idle, nothing asked", wantSince: t0.Add(2 * time.Minute),
		},
		{
			rule: 6, name: "a plan being filed",
			in:        Input{Kind: "plan", Stage: "filing", CreatedAt: created, Sessions: idle},
			wantState: Working, wantReason: ReasonFiling, wantSince: t0.Add(2 * time.Minute),
		},
		{
			rule: 6, name: "a plan whose tickets are being worked waits on them",
			in:        Input{Kind: "plan", Stage: "implementing", CreatedAt: created, Sessions: idle},
			wantState: Waiting, wantReason: ReasonImplementing, wantSince: t0.Add(2 * time.Minute),
		},
		{
			rule: 6, name: "a done plan is Ben's to close",
			in:        Input{Kind: "plan", Stage: "done", CreatedAt: created, Sessions: idle},
			wantState: NeedsYou, wantReason: ReasonPlanDone, wantSince: t0.Add(2 * time.Minute),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.pending != "" {
				t.Skipf("rule %d pending: %s", tt.rule, tt.pending)
			}
			got := Reduce(tt.in)
			want := Verdict{tt.wantState, tt.wantReason, tt.wantSince}
			if got != want {
				t.Errorf("rule %d: got %+v, want %+v", tt.rule, got, want)
			}
		})
	}
}
