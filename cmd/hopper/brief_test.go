package main

import (
	"strings"
	"testing"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/store"
)

func TestBriefSetRefusesTheOldFlags(t *testing.T) {
	t.Setenv("HOPPER_SESSION", "")
	for _, tt := range []struct{ flag, want string }{
		{"--decided", "--decided is gone"},
		{"--todo", "--todo is gone: todos are their own records now: `hopper todo add"},
		{"--done", "--done is gone"},
	} {
		t.Run(tt.flag, func(t *testing.T) {
			name := strings.TrimPrefix(tt.flag, "--")
			t.Cleanup(func() {
				f := briefSetCmd.Flags().Lookup(name)
				f.Changed = false
				if err := f.Value.(interface{ Replace([]string) error }).Replace(nil); err != nil {
					t.Errorf("reset %s: %v", tt.flag, err)
				}
			})
			rootCmd.SetArgs([]string{"brief", "set", "--goal", "g", "--status", "s", tt.flag, "close the ticket"})
			err := rootCmd.Execute()
			if err == nil || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "nothing was written") {
				t.Errorf("brief set %s = %v, want an error naming %q", tt.flag, err, tt.want)
			}
		})
	}
}

func TestBriefTextShowsEachField(t *testing.T) {
	b := &store.Brief{
		TaskID: "task_1", Goal: "g", Where: "2 of 5 done", Next: "Decide sg-4", Live: "Briefs on main", Status: "s",
		Decisions: []brief.Decision{{ID: "D-1", Text: "Plans first"}},
	}
	got := briefText(b)
	want := "Goal: g\n\nWhere it stands: 2 of 5 done\n\nLive: Briefs on main\n\nNext: Decide sg-4\n\nStatus: s\n\nDecisions:\n  D-1: Plans first\n"
	if !strings.HasSuffix(got, want) {
		t.Errorf("brief text = %q, want it to end %q", got, want)
	}
}
