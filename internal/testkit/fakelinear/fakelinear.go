// Package fakelinear is a Linear GraphQL server that answers the operations
// hopper's client sends, by operation name, from issues and projects a test
// sets up. It records every operation and every state move. New runs it
// in-process for a test; Open runs it over a JSON state file, as the
// fakelinear command does for a scratch daemon, with a control API under
// /fake/ for adding issues, moving them and commenting.
package fakelinear

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Issue is a ticket in the fake. Parent is the parent's identifier and
// Project a project's ID. BlockedBy lists the identifiers of the issues that
// block it, and Related those related to it in some other way. NotMine marks
// an issue assigned to someone other than the key's user.
type Issue struct {
	ID          string   `json:"id"`
	Identifier  string   `json:"identifier"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	State       string   `json:"state"`
	Labels      []string `json:"labels,omitempty"`
	Parent      string   `json:"parent,omitempty"`
	Project     string   `json:"project,omitempty"`
	BlockedBy   []string `json:"blocked_by,omitempty"`
	Related     []string `json:"related,omitempty"`
	NotMine     bool     `json:"not_mine,omitempty"`
	// DueDate is the YYYY-MM-DD day the issue is due, if it has one.
	DueDate  string    `json:"due_date,omitempty"`
	Comments []Comment `json:"comments,omitempty"`
}

// Comment is a comment on an issue. Mine marks one written by the key's own
// user, Viewer; Author names anyone else.
type Comment struct {
	ID     string `json:"id"`
	Author string `json:"author,omitempty"`
	// UserID is the author's user ID; empty is one made from Author.
	UserID    string    `json:"user_id,omitempty"`
	Body      string    `json:"body"`
	Bot       bool      `json:"bot,omitempty"`
	Mine      bool      `json:"mine,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Viewer is the user the fake's API key belongs to.
var Viewer = struct{ ID, Name string }{ID: "user-me", Name: "Ben Doyle"}

type Project struct {
	ID     string `json:"id"`
	SlugID string `json:"slug_id"`
	Name   string `json:"name"`
}

// Move is one state change a client asked for.
type Move struct {
	Identifier string
	From, To   string
}

// Block is one blocking relation a client added.
type Block struct {
	Blocker, Blocked string
}

// Posted is one comment a client posted.
type Posted struct {
	ID         string
	Identifier string
	Body       string
}

// stateTypes is the team's workflow, by state name.
var stateTypes = map[string]string{
	"Triage":      "triage",
	"Backlog":     "backlog",
	"Todo":        "unstarted",
	"In Progress": "started",
	"In Review":   "started",
	"Validation":  "completed",
	"Done":        "completed",
	"Canceled":    "canceled",
	"Duplicate":   "canceled",
}

type Server struct {
	// fatalf fails the test on a setup mistake; Open's server has none, and
	// its control API returns the error instead.
	fatalf func(format string, args ...any)
	srv    *httptest.Server
	// path is the state file Open loads and every change is saved to.
	path string
	// saved is the state file's last contents, which a failed change goes
	// back to.
	saved []byte

	mu          sync.Mutex
	issues      []*Issue
	projects    []Project
	labels      []string
	created     []string
	ops         []string
	moves       []Move
	posted      []Posted
	blocks      []Block
	rateLimited int
	comments    int
	lastComment time.Time
}

// The fake has one team, and the key's user is viewerID.
const (
	teamID   = "team-eng"
	teamKey  = "ENG"
	viewerID = "user-me"
)

// New starts a fake that stops when the test ends.
func New(t testing.TB) *Server {
	s := &Server{fatalf: t.Fatalf}
	s.srv = httptest.NewServer(s)
	t.Cleanup(s.srv.Close)
	return s
}

// URL is New's server's base URL.
func (s *Server) URL() string { return s.srv.URL }

func (s *Server) must(err error) {
	if err != nil {
		s.fatalf("%v", err)
	}
}

// AddIssue adds an issue, giving it an ID and Todo when they are empty.
func (s *Server) AddIssue(i Issue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.addIssue(i)
	s.must(err)
}

// addIssue adds an issue, giving it the next identifier, an ID and Todo when
// they are empty.
func (s *Server) addIssue(i Issue) (*Issue, error) {
	if i.Identifier == "" {
		i.Identifier = fmt.Sprintf("%s-%d", teamKey, s.nextNumber())
	}
	i.Identifier = strings.ToUpper(i.Identifier)
	if i.ID == "" {
		i.ID = "issue-" + strings.ToLower(i.Identifier)
	}
	if s.issue(i.Identifier) != nil || s.issueByID(i.ID) != nil {
		return nil, fmt.Errorf("fakelinear: %s already exists", i.Identifier)
	}
	if i.State == "" {
		i.State = "Todo"
	}
	if _, ok := stateTypes[i.State]; !ok {
		return nil, fmt.Errorf("fakelinear: unknown state %q", i.State)
	}
	comments := i.Comments
	i.Comments = nil
	s.issues = append(s.issues, &i)
	for _, c := range comments {
		s.addComment(&i, c)
	}
	return &i, nil
}

// AddLabel makes a workspace label that issues can be created with.
func (s *Server) AddLabel(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addLabel(name)
}

func (s *Server) addLabel(name string) {
	if !slices.Contains(s.labels, name) {
		s.labels = append(s.labels, name)
	}
}

// Issue is an issue as the fake has it now.
func (s *Server) Issue(identifier string) (Issue, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.issue(identifier)
	if i == nil {
		return Issue{}, false
	}
	return *i, true
}

// Created is the identifier of every issue a client created, in order.
func (s *Server) Created() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.created)
}

func (s *Server) AddProject(p Project) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.projects = append(s.projects, p)
}

// SetState moves an issue as someone in Linear would.
func (s *Server) SetState(identifier, state string) {
	s.update(identifier, func(i *Issue) { i.State = state })
}

func (s *Server) SetTitle(identifier, title string) {
	s.update(identifier, func(i *Issue) { i.Title = title })
}

func (s *Server) SetLabels(identifier string, labels ...string) {
	s.update(identifier, func(i *Issue) { i.Labels = labels })
}

// SetBlockedBy replaces the issues that block an issue.
func (s *Server) SetBlockedBy(identifier string, blockers ...string) {
	s.update(identifier, func(i *Issue) { i.BlockedBy = blockers })
}

// SetRelated replaces the issues related to an issue other than as blockers.
func (s *Server) SetRelated(identifier string, related ...string) {
	s.update(identifier, func(i *Issue) { i.Related = related })
}

// SetParent files an issue under another parent issue.
func (s *Server) SetParent(identifier, parent string) {
	s.update(identifier, func(i *Issue) { i.Parent = parent })
}

// AddComment adds a comment to an issue as someone in Linear would, giving it
// an ID and a creation time after every other comment's when they are empty,
// and returns its ID.
func (s *Server) AddComment(identifier string, c Comment) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.issue(identifier)
	if i == nil {
		s.fatalf("fakelinear: no issue %s", identifier)
		return ""
	}
	return s.addComment(i, c).ID
}

func (s *Server) addComment(i *Issue, c Comment) Comment {
	s.comments++
	if c.ID == "" {
		c.ID = fmt.Sprintf("comment-%d", s.comments)
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now().UTC().Truncate(time.Millisecond)
		if !c.CreatedAt.After(s.lastComment) {
			c.CreatedAt = s.lastComment.Add(time.Millisecond)
		}
	}
	if c.CreatedAt.After(s.lastComment) {
		s.lastComment = c.CreatedAt
	}
	if c.Mine {
		c.Author = Viewer.Name
	}
	i.Comments = append(i.Comments, c)
	return c
}

// Comments is every comment on an issue, in the order they were made.
func (s *Server) Comments(identifier string) []Comment {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.issue(identifier); i != nil {
		return slices.Clone(i.Comments)
	}
	return nil
}

func (s *Server) update(identifier string, f func(*Issue)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.must(s.updateLocked(identifier, f))
}

func (s *Server) updateLocked(identifier string, f func(*Issue)) error {
	i := s.issue(identifier)
	if i == nil {
		return fmt.Errorf("fakelinear: no issue %s", identifier)
	}
	f(i)
	return nil
}

// State is an issue's state now.
func (s *Server) State(identifier string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.issue(identifier); i != nil {
		return i.State
	}
	return ""
}

// RateLimit makes the next n operations fail as Linear does when the key is
// over its budget.
func (s *Server) RateLimit(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rateLimited = n
}

// Ops is the name of every operation received, in order.
func (s *Server) Ops() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.ops)
}

// Posted is every comment a client posted.
func (s *Server) Posted() []Posted {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.posted)
}

// Blocks are the blocking relations clients added, in order.
func (s *Server) Blocks() []Block {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.blocks)
}

// Moves is every state change a client made.
func (s *Server) Moves() []Move {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.moves)
}

// mutations are the operations that change the fake's state.
var mutations = map[string]bool{"BlockIssue": true, "CreateComment": true, "CreateIssue": true, "UpdateIssueText": true, "MoveIssue": true}

var opName = regexp.MustCompile(`^\s*(?:query|mutation)\s+(\w+)`)

type reply struct {
	Data   any        `json:"data,omitempty"`
	Errors []gqlError `json:"errors,omitempty"`
}

type gqlError struct {
	Message    string         `json:"message"`
	Extensions map[string]any `json:"extensions,omitempty"`
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/fake/") {
		s.control(w, r)
		return
	}
	s.serve(w, r)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	m := opName.FindStringSubmatch(req.Query)
	if m == nil {
		write(w, http.StatusBadRequest, reply{Errors: []gqlError{{Message: "fakelinear: the operation has no name"}}})
		return
	}
	op := m[1]
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ops = append(s.ops, op)
	if r.Header.Get("Authorization") == "" {
		write(w, http.StatusBadRequest, reply{Errors: []gqlError{{Message: "Authentication required"}}})
		return
	}
	if s.rateLimited > 0 {
		s.rateLimited--
		write(w, http.StatusBadRequest, reply{Errors: []gqlError{{Message: "Rate limit exceeded", Extensions: map[string]any{"code": "RATELIMITED"}}}})
		return
	}
	data, err := s.answer(op, req.Variables)
	if mutations[op] {
		err = s.commit(err)
	}
	if err != nil {
		write(w, http.StatusOK, reply{Errors: []gqlError{{Message: err.Error()}}})
		return
	}
	write(w, http.StatusOK, reply{Data: data})
}

func write(w http.ResponseWriter, status int, body reply) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (s *Server) answer(op string, vars map[string]any) (any, error) {
	str := func(name string) string { v, _ := vars[name].(string); return v }
	switch op {
	case "IssueChildren":
		p := s.issue(str("id"))
		if p == nil {
			return map[string]any{"issue": nil}, nil
		}
		children, err := s.page(vars, func(i *Issue) bool { return i.Parent == p.Identifier })
		if err != nil {
			return nil, err
		}
		return map[string]any{"issue": map[string]any{
			"id": p.ID, "identifier": p.Identifier, "title": p.Title,
			"children": children,
		}}, nil
	case "ProjectIssues":
		p := s.project(str("id"))
		if p == nil {
			return map[string]any{"project": nil}, nil
		}
		issues, err := s.page(vars, func(i *Issue) bool { return i.Project == p.ID })
		if err != nil {
			return nil, err
		}
		return map[string]any{"project": map[string]any{
			"id": p.ID, "slugId": p.SlugID, "name": p.Name,
			"issues": issues,
		}}, nil
	case "IssueBlockers":
		ids, err := idsIn(vars)
		if err != nil {
			return nil, err
		}
		var nodes []any
		for _, id := range ids {
			i := s.issue(id)
			if i == nil {
				continue
			}
			rels, err := s.relations(i, vars)
			if err != nil {
				return nil, err
			}
			nodes = append(nodes, map[string]any{"id": i.ID, "inverseRelations": rels})
		}
		return map[string]any{"issues": map[string]any{"nodes": nonNil(nodes)}}, nil
	case "IssueRelations":
		i := s.issue(str("id"))
		if i == nil {
			return map[string]any{"issue": nil}, nil
		}
		rels, err := s.relations(i, vars)
		if err != nil {
			return nil, err
		}
		return map[string]any{"issue": map[string]any{"id": i.ID, "identifier": i.Identifier, "inverseRelations": rels}}, nil
	case "AllChildren":
		parent := s.issue(str("id"))
		if parent == nil {
			return map[string]any{"issue": nil}, nil
		}
		var nodes []any
		for _, i := range s.issues {
			if i.Parent != parent.Identifier {
				continue
			}
			labels := []any{}
			for _, l := range i.Labels {
				labels = append(labels, map[string]any{"name": l})
			}
			nodes = append(nodes, map[string]any{
				"id": i.ID, "identifier": i.Identifier, "title": i.Title, "description": i.Description,
				"state":  map[string]any{"name": i.State, "type": stateTypes[i.State]},
				"labels": map[string]any{"nodes": labels},
			})
		}
		return map[string]any{"issue": map[string]any{"id": parent.ID, "children": map[string]any{
			"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""}, "nodes": nonNil(nodes),
		}}}, nil
	case "BlockIssue":
		in, _ := vars["input"].(map[string]any)
		str := func(name string) string { v, _ := in[name].(string); return v }
		blocker, blocked := s.issueByID(str("issueId")), s.issueByID(str("relatedIssueId"))
		if blocker == nil || blocked == nil || str("type") != "blocks" {
			return nil, fmt.Errorf("fakelinear: BlockIssue wants two issue IDs and type blocks, got %v", in)
		}
		if !slices.Contains(blocked.BlockedBy, blocker.Identifier) {
			blocked.BlockedBy = append(blocked.BlockedBy, blocker.Identifier)
		}
		s.blocks = append(s.blocks, Block{Blocker: blocker.Identifier, Blocked: blocked.Identifier})
		return map[string]any{"issueRelationCreate": map[string]any{"success": true}}, nil
	case "Issue":
		i := s.issue(str("id"))
		if i == nil {
			return map[string]any{"issue": nil}, nil
		}
		return map[string]any{"issue": map[string]any{"id": i.ID, "identifier": i.Identifier, "title": i.Title}}, nil
	case "Project":
		p := s.project(str("id"))
		if p == nil {
			return map[string]any{"project": nil}, nil
		}
		return map[string]any{"project": map[string]any{"id": p.ID, "slugId": p.SlugID, "name": p.Name}}, nil
	case "Ticket":
		i := s.issue(str("id"))
		if i == nil {
			return map[string]any{"issue": nil}, nil
		}
		var comments []any
		for _, c := range i.Comments {
			node := map[string]any{"body": c.Body, "createdAt": c.CreatedAt.Format(time.RFC3339), "user": nil, "botActor": nil}
			switch {
			case c.Bot:
				node["botActor"] = map[string]any{"name": c.Author}
			case c.Mine:
				node["user"] = map[string]any{"name": Viewer.Name}
			default:
				node["user"] = map[string]any{"name": c.Author}
			}
			comments = append(comments, node)
		}
		return map[string]any{"issue": map[string]any{
			"id": i.ID, "identifier": i.Identifier, "title": i.Title, "description": i.Description,
			"url":      "https://linear.app/fake/issue/" + i.Identifier,
			"state":    map[string]any{"name": i.State},
			"comments": map[string]any{"nodes": nonNil(comments)},
		}}, nil
	case "Viewer":
		return map[string]any{"viewer": map[string]any{"id": Viewer.ID, "name": Viewer.Name}}, nil
	case "Comments":
		return s.commentsPage(vars)
	case "CreateComment":
		i := s.issue(str("issueId"))
		if i == nil || str("body") == "" {
			return nil, fmt.Errorf("fakelinear: cannot comment %q on %q", str("body"), str("issueId"))
		}
		c := s.addComment(i, Comment{Body: str("body"), Mine: true})
		s.posted = append(s.posted, Posted{ID: c.ID, Identifier: i.Identifier, Body: c.Body})
		return map[string]any{"commentCreate": map[string]any{"success": true, "comment": map[string]any{
			"id": c.ID, "url": commentURL(i, c), "createdAt": c.CreatedAt.Format(time.RFC3339Nano),
		}}}, nil
	case "IssueStates":
		i := s.issue(str("id"))
		if i == nil {
			return map[string]any{"issue": nil}, nil
		}
		return map[string]any{"issue": map[string]any{
			"id":    i.ID,
			"state": map[string]any{"name": i.State, "type": stateTypes[i.State]},
			"team":  team(),
		}}, nil
	case "IssueTarget":
		i := s.issue(str("id"))
		if i == nil {
			return map[string]any{"viewer": viewer(), "issue": nil}, nil
		}
		var project any
		if p := s.project(i.Project); p != nil {
			project = map[string]any{"id": p.ID}
		}
		return map[string]any{"viewer": viewer(), "issue": map[string]any{"id": i.ID, "project": project, "team": team()}}, nil
	case "ProjectTarget":
		p := s.project(str("id"))
		if p == nil {
			return map[string]any{"viewer": viewer(), "project": nil}, nil
		}
		return map[string]any{"viewer": viewer(), "project": map[string]any{
			"id": p.ID, "name": p.Name, "teams": map[string]any{"nodes": []any{team()}},
		}}, nil
	case "IssueLabel":
		var nodes []any
		for _, l := range s.labels {
			if strings.EqualFold(l, str("name")) {
				nodes = append(nodes, map[string]any{"id": "label-" + l, "name": l, "team": nil})
			}
		}
		return map[string]any{"issueLabels": map[string]any{"nodes": nonNil(nodes)}}, nil
	case "CreateIssue":
		in, _ := vars["input"].(map[string]any)
		i, err := s.create(in)
		if err != nil {
			return nil, err
		}
		return map[string]any{"issueCreate": map[string]any{"success": true, "issue": map[string]any{
			"id": i.ID, "identifier": i.Identifier, "title": i.Title, "url": "https://linear.app/fake/issue/" + i.Identifier,
		}}}, nil
	case "UpdateIssueText":
		i := s.issueByID(str("id"))
		if i == nil || str("title") == "" {
			return nil, fmt.Errorf("fakelinear: cannot update the text of %q", str("id"))
		}
		i.Title, i.Description = str("title"), str("description")
		return map[string]any{"issueUpdate": map[string]any{"success": true}}, nil
	case "MoveIssue":
		i := s.issue(str("id"))
		to, ok := strings.CutPrefix(str("stateId"), "state-")
		if i == nil || !ok || stateTypes[to] == "" {
			return nil, fmt.Errorf("fakelinear: cannot move %q to %q", str("id"), str("stateId"))
		}
		s.moves = append(s.moves, Move{Identifier: i.Identifier, From: i.State, To: to})
		i.State = to
		return map[string]any{"issueUpdate": map[string]any{"success": true}}, nil
	}
	return nil, fmt.Errorf("fakelinear: unknown operation %s", op)
}

// commentsPage answers one page of the comments on the children of the issue
// or the issues of the project in $filter, made after its createdAt.gt. It
// insists on both filters, so a client that drops one fails.
func (s *Server) commentsPage(vars map[string]any) (map[string]any, error) {
	first, _ := vars["first"].(float64)
	if first <= 0 {
		return nil, fmt.Errorf("fakelinear: comments wants $first, got %v", vars["first"])
	}
	offset := 0
	if after, _ := vars["after"].(string); after != "" {
		n, err := strconv.Atoi(after)
		if err != nil {
			return nil, fmt.Errorf("fakelinear: bad cursor %q", after)
		}
		offset = n
	}
	filter, _ := vars["filter"].(map[string]any)
	gt, _ := dig(filter, "createdAt", "gt").(string)
	since, err := time.Parse(time.RFC3339Nano, gt)
	if err != nil {
		return nil, fmt.Errorf("fakelinear: comments wants filter.createdAt.gt, got %v", filter)
	}
	parentID, _ := dig(filter, "issue", "parent", "id", "eq").(string)
	projectID, _ := dig(filter, "issue", "project", "id", "eq").(string)
	issueID, _ := dig(filter, "issue", "id", "eq").(string)
	var in func(*Issue) bool
	switch {
	case issueID != "":
		one := s.issueByID(issueID)
		if one == nil {
			return nil, fmt.Errorf("fakelinear: no issue with ID %s", issueID)
		}
		in = func(i *Issue) bool { return i == one }
	case parentID != "":
		p := s.issue(parentID)
		if p == nil {
			return nil, fmt.Errorf("fakelinear: no parent issue %s", parentID)
		}
		in = func(i *Issue) bool { return i.Parent == p.Identifier }
	case projectID != "":
		in = func(i *Issue) bool { return i.Project == projectID }
	default:
		return nil, fmt.Errorf("fakelinear: comments wants filter.issue.parent.id.eq, filter.issue.project.id.eq or filter.issue.id.eq, got %v", filter)
	}
	var all []any
	for _, i := range s.issues {
		if !in(i) {
			continue
		}
		for _, c := range i.Comments {
			if !c.CreatedAt.After(since) {
				continue
			}
			node := map[string]any{
				"id": c.ID, "body": c.Body, "url": commentURL(i, c), "createdAt": c.CreatedAt.Format(time.RFC3339Nano),
				"issue": map[string]any{"identifier": i.Identifier}, "user": nil, "botActor": nil,
			}
			switch {
			case c.Bot:
				node["botActor"] = map[string]any{"name": c.Author}
			case c.Mine:
				node["user"] = map[string]any{"id": Viewer.ID, "name": Viewer.Name}
			default:
				node["user"] = map[string]any{"id": cmp.Or(c.UserID, "user-"+strings.ToLower(strings.ReplaceAll(c.Author, " ", "-"))), "name": c.Author}
			}
			all = append(all, node)
		}
	}
	end := min(offset+int(first), len(all))
	info := map[string]any{"hasNextPage": end < len(all), "endCursor": ""}
	if end < len(all) {
		info["endCursor"] = strconv.Itoa(end)
	}
	return map[string]any{"comments": map[string]any{"pageInfo": info, "nodes": nonNil(all[min(offset, end):end])}}, nil
}

func commentURL(i *Issue, c Comment) string {
	return "https://linear.app/fake/issue/" + i.Identifier + "#" + c.ID
}

func dig(m map[string]any, path ...string) any {
	var v any = m
	for _, key := range path {
		next, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = next[key]
	}
	return v
}

func viewer() map[string]any { return map[string]any{"id": viewerID} }

func team() map[string]any {
	var states []any
	for name := range stateTypes {
		states = append(states, map[string]any{"id": "state-" + name, "name": name})
	}
	return map[string]any{"id": teamID, "states": map[string]any{"nodes": states}}
}

// create files an issue from an issueCreate input, as Linear would, and
// insists on what hopper's client sends: the team, a state, an assignee and a
// parent or project.
func (s *Server) create(in map[string]any) (*Issue, error) {
	str := func(name string) string { v, _ := in[name].(string); return v }
	if str("teamId") != teamID || str("title") == "" {
		return nil, fmt.Errorf("fakelinear: CreateIssue wants teamId %s and a title, got %v", teamID, in)
	}
	state, ok := strings.CutPrefix(str("stateId"), "state-")
	if !ok || stateTypes[state] == "" {
		return nil, fmt.Errorf("fakelinear: CreateIssue: unknown state %q", str("stateId"))
	}
	i := &Issue{Title: str("title"), Description: str("description"), State: state, NotMine: str("assigneeId") != viewerID, DueDate: str("dueDate")}
	if id := str("parentId"); id != "" {
		parent := s.issue(id)
		if parent == nil {
			return nil, fmt.Errorf("fakelinear: CreateIssue: no parent %q", id)
		}
		i.Parent = parent.Identifier
	}
	if id := str("projectId"); id != "" {
		if s.project(id) == nil {
			return nil, fmt.Errorf("fakelinear: CreateIssue: no project %q", id)
		}
		i.Project = id
	}
	if i.Parent == "" && i.Project == "" {
		return nil, errors.New("fakelinear: CreateIssue wants a parent or a project")
	}
	labelIDs, _ := in["labelIds"].([]any)
	for _, v := range labelIDs {
		id, _ := v.(string)
		name, ok := strings.CutPrefix(id, "label-")
		if !ok || !slices.Contains(s.labels, name) {
			return nil, fmt.Errorf("fakelinear: CreateIssue: unknown label %q", id)
		}
		i.Labels = append(i.Labels, name)
	}
	added, err := s.addIssue(*i)
	if err != nil {
		return nil, err
	}
	s.created = append(s.created, added.Identifier)
	return added, nil
}

func (s *Server) nextNumber() int {
	n := 0
	for _, i := range s.issues {
		if rest, ok := strings.CutPrefix(i.Identifier, teamKey+"-"); ok {
			if m, err := strconv.Atoi(rest); err == nil && m > n {
				n = m
			}
		}
	}
	return n + 1
}

// relations answers one page of the issues that block i, $relations at a
// time from the offset in $after. Related is a relation of another type, put
// first so a client that drops the type check is caught.
func (s *Server) relations(i *Issue, vars map[string]any) (map[string]any, error) {
	size, _ := vars["relations"].(float64)
	if size <= 0 {
		return nil, fmt.Errorf("fakelinear: relations wants $relations, got %v", vars["relations"])
	}
	offset := 0
	if after, _ := vars["after"].(string); after != "" {
		n, err := strconv.Atoi(after)
		if err != nil {
			return nil, fmt.Errorf("fakelinear: bad cursor %q", after)
		}
		offset = n
	}
	var all []any
	for _, r := range i.Related {
		other := s.issue(r)
		if other == nil {
			return nil, fmt.Errorf("fakelinear: %s is related to %s, which is not set up", i.Identifier, r)
		}
		all = append(all, map[string]any{
			"type":  "related",
			"issue": map[string]any{"identifier": other.Identifier, "state": map[string]any{"name": other.State}},
		})
	}
	for _, b := range i.BlockedBy {
		blocker := s.issue(b)
		if blocker == nil {
			return nil, fmt.Errorf("fakelinear: %s is blocked by %s, which is not set up", i.Identifier, b)
		}
		all = append(all, map[string]any{
			"type":  "blocks",
			"issue": map[string]any{"identifier": blocker.Identifier, "state": map[string]any{"name": blocker.State}},
		})
	}
	end := min(offset+int(size), len(all))
	info := map[string]any{"hasNextPage": end < len(all), "endCursor": ""}
	if end < len(all) {
		info["endCursor"] = strconv.Itoa(end)
	}
	return map[string]any{"pageInfo": info, "nodes": nonNil(all[min(offset, end):end])}, nil
}

// page answers one page of a listing: the issues in it that pass the query's
// filter, from the offset in $after, at most $first of them. The fake insists
// on the filters hopper's client sends, so a client that drops one fails.
func (s *Server) page(vars map[string]any, in func(*Issue) bool) (map[string]any, error) {
	first, _ := vars["first"].(float64)
	if first <= 0 {
		return nil, fmt.Errorf("fakelinear: listing wants $first, got %v", vars["first"])
	}
	offset := 0
	if after, _ := vars["after"].(string); after != "" {
		n, err := strconv.Atoi(after)
		if err != nil {
			return nil, fmt.Errorf("fakelinear: bad cursor %q", after)
		}
		offset = n
	}
	filter, _ := vars["filter"].(map[string]any)
	skip, err := stateTypesOut(filter)
	if err != nil {
		return nil, err
	}
	_, mine := filter["assignee"]
	var match []*Issue
	for _, i := range s.issues {
		if in(i) && !slices.Contains(skip, stateTypes[i.State]) && (!mine || !i.NotMine) {
			match = append(match, i)
		}
	}
	end := min(offset+int(first), len(match))
	nodes := []any{}
	for _, i := range match[min(offset, end):end] {
		nodes = append(nodes, s.node(i))
	}
	info := map[string]any{"hasNextPage": end < len(match), "endCursor": ""}
	if end < len(match) {
		info["endCursor"] = strconv.Itoa(end)
	}
	return map[string]any{"pageInfo": info, "nodes": nodes}, nil
}

func stateTypesOut(filter map[string]any) ([]string, error) {
	state, _ := filter["state"].(map[string]any)
	typ, _ := state["type"].(map[string]any)
	nin, ok := typ["nin"].([]any)
	if !ok {
		return nil, fmt.Errorf("fakelinear: listing wants filter.state.type.nin, got %v", filter)
	}
	var out []string
	for _, v := range nin {
		s, _ := v.(string)
		out = append(out, s)
	}
	return out, nil
}

func (s *Server) node(i *Issue) map[string]any {
	var labels []any
	for _, l := range i.Labels {
		labels = append(labels, map[string]any{"name": l})
	}
	var children []any
	for _, c := range s.issues {
		if c.Parent == i.Identifier {
			children = append(children, map[string]any{"id": c.ID})
			break
		}
	}
	return map[string]any{
		"id": i.ID, "identifier": i.Identifier, "title": i.Title,
		"state":    map[string]any{"name": i.State, "type": stateTypes[i.State]},
		"labels":   map[string]any{"nodes": nonNil(labels)},
		"children": map[string]any{"nodes": nonNil(children)},
	}
}

// issue finds an issue by ID or identifier, as Linear's issue(id:) does.
func (s *Server) issue(id string) *Issue {
	for _, i := range s.issues {
		if i.ID == id || strings.EqualFold(i.Identifier, id) {
			return i
		}
	}
	return nil
}

// issueByID finds an issue by its ID only, as Linear's mutation inputs take.
func (s *Server) issueByID(id string) *Issue {
	for _, i := range s.issues {
		if i.ID == id {
			return i
		}
	}
	return nil
}

func (s *Server) project(id string) *Project {
	for i, p := range s.projects {
		if p.ID == id || p.SlugID == id {
			return &s.projects[i]
		}
	}
	return nil
}

func idsIn(vars map[string]any) ([]string, error) {
	filter, _ := vars["filter"].(map[string]any)
	id, _ := filter["id"].(map[string]any)
	in, ok := id["in"].([]any)
	if !ok {
		return nil, fmt.Errorf("fakelinear: IssueBlockers wants filter.id.in, got %v", vars["filter"])
	}
	ids := make([]string, 0, len(in))
	for _, v := range in {
		s, _ := v.(string)
		ids = append(ids, s)
	}
	return ids, nil
}

func nonNil(v []any) []any {
	if v == nil {
		return []any{}
	}
	return v
}
