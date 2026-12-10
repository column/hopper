package workflow

import (
	"context"
	"slices"
	"testing"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/store"
)

// TestAStartRecordsTheCoderAndReviewerFromConfig: the start writes both rows
// before the session starts, a reviewer with no harness gets the one the
// coder is not using, and the session start finds the coder's row.
func TestAStartRecordsTheCoderAndReviewerFromConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		yaml string
		want []store.Agent
	}{
		{
			name: "defaults",
			want: []store.Agent{{Role: store.SessionRoleMain, Harness: "claude"}, {Role: store.SessionRoleReview, Harness: "codex"}},
		},
		{
			name: "codex coder",
			yaml: "agents: {coder: {harness: codex, model: gpt-5}}",
			want: []store.Agent{{Role: store.SessionRoleMain, Harness: "codex", Model: "gpt-5"}, {Role: store.SessionRoleReview, Harness: "claude"}},
		},
		{
			name: "both set",
			yaml: "agents: {coder: {harness: claude, model: opus}, reviewer: {harness: claude, model: sonnet}}",
			want: []store.Agent{{Role: store.SessionRoleMain, Harness: "claude", Model: "opus"}, {Role: store.SessionRoleReview, Harness: "claude", Model: "sonnet"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newStartRig(t, tt.yaml)
			var coderAtStart *store.Agent
			start := r.flow.startSession
			r.flow.startSession = func(ctx context.Context, taskID string) (*store.Session, error) {
				a, err := r.store.GetAgent(ctx, taskID, store.SessionRoleMain)
				if err != nil {
					t.Errorf("the coder's row is missing when the session starts: %v", err)
				}
				coderAtStart = a
				return start(ctx, taskID)
			}
			q := r.queue("ENG-1", "Fix the thing")
			r.poll()

			if r.task(q.ID).Stage != store.StageCoding {
				t.Fatalf("the task did not start: %+v", r.task(q.ID))
			}
			got, err := r.store.ListAgents(r.ctx, q.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !sameAgents(got, tt.want) {
				t.Errorf("agents = %+v, want %+v", got, tt.want)
			}
			if coderAtStart == nil || coderAtStart.Harness != tt.want[0].Harness || coderAtStart.Model != tt.want[0].Model {
				t.Errorf("the session start read %+v, want %+v", coderAtStart, tt.want[0])
			}
		})
	}
}

// TestAStartKeepsAgentRowsThatExist: rows that exist, as after a switch,
// are not overwritten from config when the start runs again.
func TestAStartKeepsAgentRowsThatExist(t *testing.T) {
	t.Parallel()
	r := newStartRig(t, "")
	q := r.queue("ENG-1", "Fix the thing")
	switched := store.Agent{TaskID: q.ID, Role: store.SessionRoleMain, Harness: "codex", Model: "gpt-5"}
	if _, err := r.store.SetAgentsIfAbsent(r.ctx, []store.Agent{switched}); err != nil {
		t.Fatal(err)
	}
	r.poll()

	got, err := r.store.ListAgents(r.ctx, q.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []store.Agent{{Role: store.SessionRoleMain, Harness: "codex", Model: "gpt-5"}, {Role: store.SessionRoleReview, Harness: "codex"}}
	if !sameAgents(got, want) {
		t.Errorf("agents = %+v, want %+v", got, want)
	}
}

func TestAgentsForDefaultsTheReviewerToTheOtherHarness(t *testing.T) {
	t.Parallel()
	for coder, reviewer := range map[string]string{config.HarnessClaude: config.HarnessCodex, config.HarnessCodex: config.HarnessClaude} {
		got := agentsFor("t-1", config.Agents{Coder: config.Agent{Harness: coder}})
		if got[1].Harness != reviewer {
			t.Errorf("coder %s: reviewer %s, want %s", coder, got[1].Harness, reviewer)
		}
	}
}

func sameAgents(got, want []store.Agent) bool {
	return slices.EqualFunc(got, want, func(g, w store.Agent) bool {
		return g.Role == w.Role && g.Harness == w.Harness && g.Model == w.Model
	})
}
