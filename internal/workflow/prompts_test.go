package workflow

import (
	"strings"
	"testing"

	"github.com/column/hopper/internal/brief"
)

// TestBriefMissingAsksAChatForItsTitle: the brief command a held turn is
// given names a chat, with its title or a placeholder, and never a task.
func TestBriefMissingAsksAChatForItsTitle(t *testing.T) {
	t.Parallel()
	f := brief.Fields{Goal: "- g", Status: "- s"}
	if got := briefMissing(f, false); strings.Contains(got, "--title") {
		t.Errorf("a task was asked for a title: %q", got)
	}
	if got := briefMissing(f, true); !strings.Contains(got, "hopper brief set --title '<what this chat is about, in a few words>' --goal") {
		t.Errorf("an untitled chat was not asked for a title: %q", got)
	}
	f.Title = "Ben's layout"
	if got := briefMissing(f, true); !strings.Contains(got, `--title 'Ben'\''s layout'`) {
		t.Errorf("a titled chat's command lost its title: %q", got)
	}
}
