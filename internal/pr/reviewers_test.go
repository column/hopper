package pr

import (
	"context"
	"slices"
	"testing"
)

func TestTeamChoices(t *testing.T) {
	t.Parallel()
	members := []string{"zed", "Ben", "alice", ReviewbotLogin, "Carol", "ALICE", ""}
	if got, want := TeamChoices(members, "ben", true), []string{ReviewbotLogin, "alice", "Carol", "zed"}; !slices.Equal(got, want) {
		t.Errorf("with reviewbot = %v, want %v", got, want)
	}
	if got, want := TeamChoices(members, "ben", false), []string{"alice", "Carol", "zed"}; !slices.Equal(got, want) {
		t.Errorf("without reviewbot = %v, want %v", got, want)
	}
}

type stubGH struct {
	args []string
	out  string
}

func (g *stubGH) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	g.args = args
	return []byte(g.out), nil
}

func TestTeamMembers(t *testing.T) {
	t.Parallel()
	g := &stubGH{out: `[{"login":"alice","id":1},{"login":"bob","id":2}]`}
	got, err := TeamMembers(context.Background(), g, "column/rhino-eng")
	if err != nil || !slices.Equal(got, []string{"alice", "bob"}) {
		t.Fatalf("members = %v, %v", got, err)
	}
	if !slices.Equal(g.args, []string{"api", "orgs/column/teams/rhino-eng/members?per_page=100"}) {
		t.Errorf("gh args = %q", g.args)
	}
	if _, err := TeamMembers(context.Background(), g, "rhino-eng"); err == nil {
		t.Error("a team without its org was read")
	}
}

func TestPeopleOnly(t *testing.T) {
	t.Parallel()
	for _, why := range []Why{WhyStuck, WhyDeferred, WhyRequired} {
		if !PeopleOnly(why, true) {
			t.Errorf("%s on a plan's ticket: want people only", why)
		}
		if PeopleOnly(why, false) {
			t.Errorf("%s on a standalone task: want reviewbot offered", why)
		}
	}
	for _, why := range []Why{WhyFirst, WhyAgain} {
		if PeopleOnly(why, true) {
			t.Errorf("%s on a plan's ticket: want reviewbot offered", why)
		}
	}
}
