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
	if got := briefMissing(f, brief.KindTicket); strings.Contains(got, "--title") {
		t.Errorf("a task was asked for a title: %q", got)
	}
	if got := briefMissing(f, brief.KindChat); !strings.Contains(got, "hopper brief set --title '<what this chat is about, in a few words>' --goal") {
		t.Errorf("an untitled chat was not asked for a title: %q", got)
	}
	f.Title = "Ben's layout"
	if got := briefMissing(f, brief.KindChat); !strings.Contains(got, `--title 'Ben'\''s layout'`) {
		t.Errorf("a titled chat's command lost its title: %q", got)
	}
}

// TestBriefMissingAsksForTheKindsFields: a ticket's command carries --next,
// a plan's --where and --next, filled in from the brief, and a chat's
// neither.
func TestBriefMissingAsksForTheKindsFields(t *testing.T) {
	t.Parallel()
	f := brief.Fields{Goal: "g", Next: "Run the checks"}
	if got := briefMissing(f, brief.KindTicket); !strings.Contains(got, "hopper brief set --goal 'g' --next 'Run the checks'\n") {
		t.Errorf("a ticket's command = %q", got)
	}
	f.Where = "2 of 5 done"
	if got := briefMissing(f, brief.KindPlan); !strings.Contains(got, "hopper brief set --goal 'g' --where '2 of 5 done' --next 'Run the checks'\n") {
		t.Errorf("a plan's command = %q", got)
	}
	if got := briefMissing(brief.Fields{Goal: "g"}, brief.KindPlan); !strings.Contains(got, "--where '<where the plan stands>' --next '<the next step>'") {
		t.Errorf("an unwritten plan's command = %q", got)
	}
	if got := briefMissing(f, brief.KindChat); strings.Contains(got, "--next") || strings.Contains(got, "--where") {
		t.Errorf("a chat was asked for a ticket's fields: %q", got)
	}
}

// TestTheMessagesAfterADeployAndOnAPlanAskForTheBrief: the retro, which may
// be the first message after a deploy hopper recorded itself, asks for Live;
// the plan's approvals and its retro ask for the plan brief.
func TestTheMessagesAfterADeployAndOnAPlanAskForTheBrief(t *testing.T) {
	t.Parallel()
	if got := retroMessage(Ticket{ID: "ENG-2"}, retroRoute{}); !strings.HasSuffix(got, liveLine) {
		t.Errorf("retro = %q, want it to end asking for Live", got)
	}
	for name, got := range map[string]string{
		"approved": planApproved("ENG-1"),
		"filing":   planFilingApproved("ENG-1"),
		"retro":    planRetro("ENG-1", []string{"ENG-2"}, ""),
	} {
		if !strings.HasSuffix(got, planBriefLine) {
			t.Errorf("%s = %q, want it to end asking for the plan brief", name, got)
		}
	}
}

// TestPlanKickoffNamesTheWakesAndTheBrief: the plan agent learns what wakes
// it now, and to keep the plan brief's fields current.
func TestPlanKickoffNamesTheWakesAndTheBrief(t *testing.T) {
	t.Parallel()
	got := planKickoff(Ticket{ID: "ENG-1"}, "/tmp/plan", false, "Plan it")
	for _, want := range []string{"done or dropped", "checks finish", "Ben decides something", "`hopper brief set --where`", "`--next`", "`--decision`"} {
		if !strings.Contains(got, want) {
			t.Errorf("kickoff lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "when one lands") {
		t.Errorf("kickoff still wakes on a landing alone:\n%s", got)
	}
}
