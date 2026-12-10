package linear_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/testkit/fakelinear"
)

func TestCreateIssueUnderAParentIsACandidateWithItsLabel(t *testing.T) {
	ctx := context.Background()
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "The parent", State: "In Progress", Project: "proj-1"})
	fake.AddProject(fakelinear.Project{ID: "proj-1", SlugID: "abc123", Name: "hopper"})
	fake.AddLabel("repo:trellis")

	created, err := client(fake).CreateIssue(ctx, linear.NewIssue{
		Title: "Fix the thing", Description: "Make it so.", Parent: "ENG-1", State: linear.Todo, Label: "REPO:trellis",
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Identifier != "ENG-2" || created.Title != "Fix the thing" || created.URL == "" {
		t.Errorf("created = %+v", created)
	}
	got, _ := fake.Issue("ENG-2")
	if got.Parent != "ENG-1" || got.Project != "proj-1" || got.State != "Todo" || got.NotMine || got.Description != "Make it so." {
		t.Errorf("the fake has %+v", got)
	}
	_, children, err := client(fake).IssueChildren(ctx, "ENG-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	child := find(t, children, "ENG-2")
	if !child.Candidate() || linear.RepoFromLabels(child.Labels) != "trellis" {
		t.Errorf("child = %+v", child)
	}
}

func TestCreateIssueInAProjectIsAssignedToTheKeysUser(t *testing.T) {
	ctx := context.Background()
	fake := fakelinear.New(t)
	fake.AddProject(fakelinear.Project{ID: "proj-1", SlugID: "abc123", Name: "hopper"})

	created, err := client(fake).CreateIssue(ctx, linear.NewIssue{
		Title: "From a chat", Project: "proj-1", State: linear.InProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	if fake.State(created.Identifier) != "In Progress" {
		t.Errorf("state = %q", fake.State(created.Identifier))
	}
	_, issues, err := client(fake).ProjectIssues(ctx, "proj-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := identifiers(issues); !slices.Equal(got, []string{created.Identifier}) {
		t.Errorf("the project lists %v, want the new issue as the key's user's", got)
	}
}

func TestCreateIssueRefusals(t *testing.T) {
	ctx := context.Background()
	fake := fakelinear.New(t)
	fake.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "The parent", State: "In Progress"})
	c := client(fake)

	if _, err := c.CreateIssue(ctx, linear.NewIssue{Title: "x", State: linear.Todo}); err == nil {
		t.Error("created an issue with no parent or project")
	}
	if _, err := c.CreateIssue(ctx, linear.NewIssue{Title: "x", Parent: "ENG-1", Project: "abc", State: linear.Todo}); err == nil {
		t.Error("created an issue with a parent and a project")
	}
	if _, err := c.CreateIssue(ctx, linear.NewIssue{Title: "x", Parent: "ENG-404", State: linear.Todo}); !errors.Is(err, linear.ErrNotFound) {
		t.Errorf("missing parent: %v", err)
	}
	if _, err := c.CreateIssue(ctx, linear.NewIssue{Title: "x", Parent: "ENG-1", State: "Shipping"}); err == nil || !strings.Contains(err.Error(), `"Shipping"`) {
		t.Errorf("unknown state: %v", err)
	}
	if _, err := c.CreateIssue(ctx, linear.NewIssue{Title: "x", Parent: "ENG-1", State: linear.Todo, Label: "repo:nope"}); !errors.Is(err, linear.ErrNotFound) {
		t.Errorf("missing label: %v", err)
	}
	if created := fake.Created(); len(created) != 0 {
		t.Errorf("refused issues were created: %v", created)
	}
}

func TestCreateIssueRefusesAProjectOfSeveralTeams(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"viewer":{"id":"u"},"project":{"id":"p","name":"Shared","teams":{"nodes":[
			{"id":"a","states":{"nodes":[{"id":"s","name":"Todo"}]}},
			{"id":"b","states":{"nodes":[{"id":"s","name":"Todo"}]}}]}}}}`))
	}))
	defer srv.Close()
	c := linear.New("lin_api_test")
	c.URL = srv.URL
	_, err := c.CreateIssue(context.Background(), linear.NewIssue{Title: "x", Project: "p", State: linear.Todo})
	if err == nil || !strings.Contains(err.Error(), "belongs to 2 teams") {
		t.Errorf("err = %v", err)
	}
}
