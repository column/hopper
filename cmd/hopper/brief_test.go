package main

import (
	"strings"
	"testing"
)

func TestBriefSetRefusesTheOldFlags(t *testing.T) {
	t.Setenv("HOPPER_SESSION", "")
	for _, tt := range []struct{ flag, want string }{
		{"--next", "--next is now --todo"},
		{"--decided", "--decided is gone: put what is finished in --done"},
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
