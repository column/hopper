package pr

import (
	"slices"
	"testing"
)

func TestRerunOf(t *testing.T) {
	tests := []struct {
		name, app, url string
		want           Rerun
		ok             bool
	}{
		{"github actions", "github-actions", "https://github.com/column/hopper/actions/runs/48456711922/job/1374", Rerun{Tool: RerunGH, Run: "48456711922"}, true},
		{"github actions run page", "github-actions", "https://github.com/column/hopper/actions/runs/48456711922", Rerun{Tool: RerunGH, Run: "48456711922"}, true},
		{"depot", "depot-code-access", "https://depot.dev/orgs/zplb3wf156/workflows/k1d8btm9gw?job=brpl5w75gj&repo=column%2Fcolumn",
			Rerun{Tool: RerunDepot, Org: "zplb3wf156", Workflow: "k1d8btm9gw"}, true},
		{"another app", "buildkite", "https://buildkite.com/column/x/builds/1", Rerun{}, false},
		{"a status context", "", "https://ci/lint", Rerun{}, false},
		{"actions app with another host", "github-actions", "https://evil.example/column/hopper/actions/runs/1", Rerun{}, false},
		{"depot app with another host", "depot-code-access", "https://evil.example/orgs/a/workflows/b", Rerun{}, false},
		{"plain http", "github-actions", "http://github.com/column/hopper/actions/runs/1", Rerun{}, false},
		{"depot ids that are flags", "depot-code-access", "https://depot.dev/orgs/--org/workflows/x", Rerun{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := RerunOf(tt.app, tt.url)
			if got != tt.want || ok != tt.ok {
				t.Errorf("RerunOf = %+v, %v; want %+v, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestReruns(t *testing.T) {
	checks := []Check{
		{Name: "test", App: "github-actions", URL: "https://github.com/column/hopper/actions/runs/5/job/1"},
		{Name: "vet", App: "github-actions", URL: "https://github.com/column/hopper/actions/runs/5/job/2"},
		{Name: "shard 3", App: "depot-code-access", URL: "https://depot.dev/orgs/o1/workflows/w1?job=j3"},
		{Name: "shard 4", App: "depot-code-access", URL: "https://depot.dev/orgs/o1/workflows/w1?job=j4"},
		{Name: "lint", URL: "https://ci/lint"},
	}
	reruns, left := Reruns(checks)
	want := []Rerun{{Tool: RerunGH, Run: "5"}, {Tool: RerunDepot, Org: "o1", Workflow: "w1"}}
	if !slices.Equal(reruns, want) || !slices.Equal(left, []string{"lint"}) {
		t.Errorf("Reruns = %+v, %v", reruns, left)
	}
}
