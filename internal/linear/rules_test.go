package linear

import (
	"slices"
	"testing"
)

func TestRepoFromLabels(t *testing.T) {
	tests := []struct {
		name   string
		labels []string
		want   string
	}{
		{name: "no labels", want: ""},
		{name: "unrelated labels", labels: []string{"human", "Website"}, want: ""},
		{name: "repo label", labels: []string{"claudecode", "repo:trellis"}, want: "trellis"},
		{name: "case and spacing", labels: []string{"Repo: Rhino"}, want: "rhino"},
		{name: "upper case prefix", labels: []string{"REPO:hopper"}, want: "hopper"},
		{name: "bare prefix ignored", labels: []string{"repo:"}, want: ""},
		{name: "blank name ignored", labels: []string{"repo:  ", "repo:column"}, want: "column"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RepoFromLabels(tt.labels); got != tt.want {
				t.Fatalf("RepoFromLabels(%v) = %q, want %q", tt.labels, got, tt.want)
			}
		})
	}
}

func TestResolvedState(t *testing.T) {
	for state, want := range map[string]bool{
		"Done": true, "done": true, "Completed": true, "Validation": true,
		"Canceled": true, "Cancelled": true, "Todo": false, "In Progress": false,
		"In Review": false, "Backlog": false, "": false, "unknown": false,
	} {
		if got := ResolvedState(state); got != want {
			t.Errorf("ResolvedState(%q) = %t, want %t", state, got, want)
		}
	}
}

func TestCandidate(t *testing.T) {
	tests := []struct {
		name  string
		issue Issue
		want  bool
	}{
		{"todo leaf", Issue{State: "Todo"}, true},
		{"state in any case", Issue{State: "todo"}, true},
		{"in progress", Issue{State: "In Progress"}, false},
		{"backlog", Issue{State: "Backlog"}, false},
		{"has children", Issue{State: "Todo", HasChildren: true}, false},
		{"human label", Issue{State: "Todo", Labels: []string{"repo:hopper", "Human"}}, false},
	}
	for _, tt := range tests {
		if got := tt.issue.Candidate(); got != tt.want {
			t.Errorf("%s: Candidate() = %t, want %t", tt.name, got, tt.want)
		}
	}
}

func TestNotReady(t *testing.T) {
	tests := []struct {
		name   string
		issue  Issue
		key    string
		reason string
	}{
		{"todo leaf", Issue{State: "Todo", StateType: "unstarted"}, "", ""},
		{"backlog", Issue{State: "Backlog", StateType: "backlog"}, "Backlog", "Not in Todo (Backlog)"},
		{"triage", Issue{State: "Triage", StateType: "triage"}, "Triage", "Not in Todo (Triage)"},
		{"started", Issue{State: "In Progress", StateType: "started"}, "", ""},
		{"started and for a person", Issue{State: "In Review", StateType: "started", Labels: []string{"human"}}, "", ""},
		{"human label", Issue{State: "Todo", StateType: "unstarted", Labels: []string{"Human"}}, "human", "Labelled human in Linear"},
		{"has children", Issue{State: "Todo", StateType: "unstarted", HasChildren: true}, "sub-issues", "Has sub-issues in Linear"},
	}
	for _, tt := range tests {
		key, reason := tt.issue.NotReady()
		if key != tt.key || reason != tt.reason {
			t.Errorf("%s: NotReady() = %q, %q, want %q, %q", tt.name, key, reason, tt.key, tt.reason)
		}
	}
}

func TestUnresolved(t *testing.T) {
	issue := Issue{Blockers: []Blocker{
		{Identifier: "ENG-1", State: "Done"},
		{Identifier: "ENG-2", State: "In Progress"},
		{Identifier: "ENG-3", State: "Validation"},
		{Identifier: "ENG-4", State: "Canceled"},
	}}
	got := issue.Unresolved(nil)
	if want := []Blocker{{Identifier: "ENG-2", State: "In Progress"}}; !slices.Equal(got, want) {
		t.Errorf("Unresolved(nil) = %v, want %v", got, want)
	}
	open := func(ticket string) Work {
		if ticket == "ENG-3" {
			return WorkOpen
		}
		return WorkNone
	}
	got = issue.Unresolved(open)
	if want := []Blocker{{Identifier: "ENG-2", State: "In Progress"}, {Identifier: "ENG-3", State: "Validation"}}; !slices.Equal(got, want) {
		t.Errorf("Unresolved with ENG-3 open in hopper = %v, want %v", got, want)
	}
	merged := func(ticket string) Work {
		if ticket == "ENG-2" {
			return WorkMerged
		}
		return WorkNone
	}
	if got := issue.Unresolved(merged); got != nil {
		t.Errorf("Unresolved with ENG-2's PR merged = %v, want none", got)
	}
	if got := (Issue{}).Unresolved(open); got != nil {
		t.Errorf("an issue with no blockers: %v", got)
	}
}

func TestProjectRefID(t *testing.T) {
	tests := []struct {
		name, ref, want string
	}{
		{"overview URL", "https://linear.app/column-na/project/infra-fed-failover-internalapps-migration-d55706a74ef2/overview", "d55706a74ef2"},
		{"URL without a view", "https://linear.app/column-na/project/infra-ecr-improvements-89204bfeef75", "89204bfeef75"},
		{"trailing slash", "https://linear.app/column-na/project/infra-ecr-improvements-89204bfeef75/", "89204bfeef75"},
		{"query string", "https://linear.app/column-na/project/infra-ecr-improvements-89204bfeef75/issues?filter=all", "89204bfeef75"},
		{"bare slug ID", "89204bfeef75", "89204bfeef75"},
		{"UUID keeps its dashes", "916faa92-375d-4742-a529-f72abbf85c26", "916faa92-375d-4742-a529-f72abbf85c26"},
		{"whitespace", "  89204bfeef75  ", "89204bfeef75"},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		if got := projectRefID(tt.ref); got != tt.want {
			t.Errorf("%s: projectRefID(%q) = %q, want %q", tt.name, tt.ref, got, tt.want)
		}
	}
}
