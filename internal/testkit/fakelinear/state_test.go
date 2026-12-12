package fakelinear

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func call(t *testing.T, h http.Handler, method, path string, in, out any) int {
	t.Helper()
	var body bytes.Buffer
	if in != nil {
		if err := json.NewEncoder(&body).Encode(in); err != nil {
			t.Fatal(err)
		}
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, &body)
	req.Header.Set("Authorization", "lin_api_fake")
	h.ServeHTTP(rec, req)
	if out != nil && rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %v: %s", method, path, err, rec.Body)
		}
	}
	return rec.Code
}

// TestStateSurvivesReopen drives the control API and a GraphQL comment, then
// opens the state file again and finds all of it.
func TestStateSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "linear.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if code := call(t, s, "POST", "/fake/projects", Project{ID: "project-scratch", SlugID: "scratch", Name: "scratch"}, nil); code != 200 {
		t.Fatalf("add project: %d", code)
	}
	call(t, s, "POST", "/fake/labels", map[string]string{"name": "repo:scratch"}, nil)
	var parent, child Issue
	call(t, s, "POST", "/fake/issues", Issue{Title: "Parent", Project: "scratch", State: "In Progress"}, &parent)
	call(t, s, "POST", "/fake/issues", Issue{Title: "Child", Parent: parent.Identifier}, &child)
	if parent.Identifier != "ENG-1" || child.Identifier != "ENG-2" || parent.Project != "project-scratch" {
		t.Fatalf("added %+v and %+v", parent, child)
	}
	if code := call(t, s, "POST", "/fake/issues/ENG-2", IssueEdit{State: "Nope"}, nil); code != http.StatusBadRequest {
		t.Errorf("an unknown state answered %d", code)
	}
	call(t, s, "POST", "/fake/issues/ENG-2", IssueEdit{State: "Duplicate"}, nil)
	call(t, s, "POST", "/fake/issues/ENG-2/comments", Comment{Body: "From Linear", Author: "Ann"}, nil)
	gql := map[string]any{
		"query":     "mutation CreateComment($issueId: String!, $body: String!) { commentCreate }",
		"variables": map[string]any{"issueId": "ENG-2", "body": "From hopper"},
	}
	var reply struct{ Errors []gqlError }
	call(t, s, "POST", "/graphql", gql, &reply)
	if len(reply.Errors) > 0 {
		t.Fatalf("CreateComment: %v", reply.Errors)
	}

	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := again.Issue("ENG-2")
	if !ok || got.State != "Duplicate" || got.Parent != "ENG-1" || len(got.Comments) != 2 {
		t.Fatalf("after reopening, ENG-2 = %+v", got)
	}
	if got.Comments[0].Author != "Ann" || !got.Comments[1].Mine || got.Comments[1].ID == got.Comments[0].ID {
		t.Errorf("comments = %+v", got.Comments)
	}
	var next Issue
	call(t, again, "POST", "/fake/issues", Issue{Title: "Third", Parent: "ENG-1"}, &next)
	if next.Identifier != "ENG-3" {
		t.Errorf("the next issue is %s", next.Identifier)
	}
	call(t, again, "POST", "/fake/issues/ENG-3/comments", Comment{Body: "later"}, nil)
	if c := again.Comments("ENG-3"); len(c) != 1 || c[0].ID == got.Comments[1].ID || !c[0].CreatedAt.After(got.Comments[1].CreatedAt) {
		t.Errorf("a comment after reopening = %+v", c)
	}
}

// TestIdentifiersIgnoreCase adds issues named in lower case through the
// control API and GraphQL, and finds one issue per identifier, each child
// under its parent's identifier.
func TestIdentifiersIgnoreCase(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "linear.json"))
	if err != nil {
		t.Fatal(err)
	}
	call(t, s, "POST", "/fake/projects", Project{ID: "project-scratch", SlugID: "scratch", Name: "scratch"}, nil)
	var parent, next, child Issue
	call(t, s, "POST", "/fake/issues", Issue{Identifier: "eng-1", Title: "Parent", Project: "scratch"}, &parent)
	if code := call(t, s, "POST", "/fake/issues", Issue{Identifier: "ENG-1", Title: "Again", Project: "scratch"}, nil); code != http.StatusBadRequest {
		t.Errorf("a second ENG-1 answered %d", code)
	}
	call(t, s, "POST", "/fake/issues", Issue{Title: "Next", Project: "scratch"}, &next)
	call(t, s, "POST", "/fake/issues", Issue{Title: "Child", Parent: "eng-1", BlockedBy: []string{"eng-2"}}, &child)
	if parent.Identifier != "ENG-1" || parent.ID != "issue-eng-1" || next.Identifier != "ENG-2" {
		t.Fatalf("added %+v and %+v", parent, next)
	}
	if child.Parent != "ENG-1" || len(child.BlockedBy) != 1 || child.BlockedBy[0] != "ENG-2" {
		t.Errorf("child = %+v", child)
	}
	gql := map[string]any{
		"query": "mutation CreateIssue($input: IssueCreateInput!) { issueCreate }",
		"variables": map[string]any{"input": map[string]any{
			"teamId": teamID, "title": "Filed", "stateId": "state-Backlog", "assigneeId": viewerID, "parentId": "issue-eng-1",
		}},
	}
	var reply struct{ Errors []gqlError }
	call(t, s, "POST", "/graphql", gql, &reply)
	if len(reply.Errors) > 0 {
		t.Fatalf("CreateIssue: %v", reply.Errors)
	}
	ids := map[string]bool{}
	children := 0
	for _, i := range s.issues {
		if ids[i.ID] {
			t.Errorf("two issues have ID %s", i.ID)
		}
		ids[i.ID] = true
		if i.Parent == "ENG-1" {
			children++
		}
	}
	if len(s.issues) != 4 || children != 2 {
		t.Errorf("issues = %d, children of ENG-1 = %d", len(s.issues), children)
	}
}

// TestFailedSaveLeavesNoChange fails to save a comment, then finds neither
// the fake nor its file holding it, and a read saves nothing.
func TestFailedSaveLeavesNoChange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "linear.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	call(t, s, "POST", "/fake/projects", Project{ID: "project-scratch", SlugID: "scratch", Name: "scratch"}, nil)
	call(t, s, "POST", "/fake/issues", Issue{Title: "One", Project: "scratch"}, nil)

	s.path = filepath.Join(dir, "missing", "linear.json")
	if code := call(t, s, "POST", "/fake/issues/ENG-1/comments", Comment{Body: "lost"}, nil); code != http.StatusBadRequest {
		t.Fatalf("a comment that could not be saved answered %d", code)
	}
	gql := map[string]any{
		"query":     "mutation CreateComment($issueId: String!, $body: String!) { commentCreate }",
		"variables": map[string]any{"issueId": "ENG-1", "body": "lost too"},
	}
	var reply struct{ Errors []gqlError }
	call(t, s, "POST", "/graphql", gql, &reply)
	if len(reply.Errors) == 0 {
		t.Fatal("CreateComment that could not be saved succeeded")
	}
	if c := s.Comments("ENG-1"); len(c) != 0 {
		t.Errorf("after failed saves, ENG-1 has comments %+v", c)
	}

	s.path = path
	call(t, s, "GET", "/fake/issues", nil, nil)
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if c := again.Comments("ENG-1"); len(c) != 0 {
		t.Errorf("the file has comments %+v", c)
	}
	var made Comment
	call(t, s, "POST", "/fake/issues/ENG-1/comments", Comment{Body: "kept"}, &made)
	if made.ID != "comment-1" {
		t.Errorf("the next comment is %s", made.ID)
	}
}
