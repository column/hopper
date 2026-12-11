package linear_test

import (
	"context"
	"errors"
	"testing"

	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/testkit/fakelinear"
)

func TestBlockThenBlockersReadsItBackWithoutOtherRelations(t *testing.T) {
	ctx := context.Background()
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{ID: "issue-a", Identifier: "ENG-1", Title: "A", State: "Backlog"})
	fake.AddIssue(fakelinear.Issue{ID: "issue-b", Identifier: "ENG-2", Title: "B", State: "Done"})
	fake.AddIssue(fakelinear.Issue{ID: "issue-c", Identifier: "ENG-3", Title: "C", State: "Backlog", Related: []string{"ENG-1"}})
	c := client(fake)

	if err := c.Block(ctx, "issue-a", "issue-c"); err != nil {
		t.Fatal(err)
	}
	if err := c.Block(ctx, "issue-b", "issue-c"); err != nil {
		t.Fatal(err)
	}
	got, err := c.Blockers(ctx, "ENG-3")
	if err != nil {
		t.Fatal(err)
	}
	want := []linear.Blocker{{Identifier: "ENG-1", State: "Backlog"}, {Identifier: "ENG-2", State: "Done"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("blockers = %+v", got)
	}
	if _, err := c.Blockers(ctx, "ENG-404"); !errors.Is(err, linear.ErrNotFound) {
		t.Errorf("missing issue: %v", err)
	}
}
