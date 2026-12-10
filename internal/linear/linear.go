// Package linear is hopper's Linear GraphQL client, ported from tape, and the
// rules that decide which tickets are work for an agent.
package linear

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
)

const DefaultURL = "https://api.linear.app/graphql"

// Linear charges complexity by each connection's requested page size, not by
// what it comes back with, against an hourly budget every client of the key
// shares. Listing queries therefore leave out blocking relations, the costliest
// field, and blockers fetches them afterwards for the candidates and the
// issues hopper has queued tasks for only.
const (
	pageSize         = 100
	maxPages         = 10
	blockerBatchSize = 25
	relationPageSize = 50
	maxComments      = 50
)

// InProgress is the state a ticket moves to when its task starts.
const InProgress = "In Progress"

// ErrRateLimited is Linear refusing a request for going over the key's hourly
// request or complexity budget.
var ErrRateLimited = errors.New("linear API rate limit exceeded")

// ErrNotFound is an issue or project Linear does not have, or that the key
// cannot see.
var ErrNotFound = errors.New("not found")

// Client calls Linear's GraphQL API. URL is the endpoint; a test or a scratch
// daemon points it at a fake.
type Client struct {
	URL  string
	key  string
	http *http.Client
}

func New(key string) *Client {
	return &Client{URL: DefaultURL, key: key, http: &http.Client{Timeout: 30 * time.Second}}
}

// Issue is a ticket under a tracked parent, with what ingest needs to judge it.
type Issue struct {
	ID         string
	Identifier string
	Title      string
	State      string
	// StateType is Linear's kind of state: triage, backlog, unstarted,
	// started, completed or canceled.
	StateType   string
	Labels      []string
	HasChildren bool
	// Blockers are read only for candidates. BlockersKnown is false for the
	// others, and for a candidate that went missing between the two queries.
	Blockers      []Blocker
	BlockersKnown bool
}

// Blocker is an issue that blocks another, and its state when it was read.
type Blocker struct {
	Identifier string
	State      string
}

// Parent is a tracked issue or project as Linear has it now.
type Parent struct {
	ID         string
	Identifier string
	Name       string
}

type Project struct {
	ID     string
	SlugID string
	Name   string
}

// Ticket is one issue in full, for an agent to read.
type Ticket struct {
	ID          string    `json:"id"`
	Identifier  string    `json:"identifier"`
	Title       string    `json:"title"`
	State       string    `json:"state"`
	URL         string    `json:"url"`
	Description string    `json:"description"`
	Comments    []Comment `json:"comments"`
}

type Comment struct {
	Author    string    `json:"author"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

type gqlRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables,omitempty"`
}

type gqlResponse struct {
	Data   json.RawMessage `json:"data"`
	Errors []struct {
		Message    string `json:"message"`
		Extensions struct {
			Code string `json:"code"`
		} `json:"extensions"`
	} `json:"errors"`
}

// query runs one GraphQL operation, named op in q, and decodes its data into out.
func (c *Client) query(
	ctx context.Context,
	op, q string,
	vars map[string]any,
	out any,
) error {
	body, err := json.Marshal(gqlRequest{Query: q, Variables: vars})
	if err != nil {
		return fmt.Errorf("encode linear %s: %w", op, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("make linear %s request: %w", op, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", c.key)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("linear %s: %w", op, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return fmt.Errorf("read linear %s reply: %w", op, err)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("linear %s: %w", op, ErrRateLimited)
	}
	var reply gqlResponse
	if err := json.Unmarshal(data, &reply); err != nil {
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("linear %s: HTTP %d: %s", op, resp.StatusCode, bytes.TrimSpace(data))
		}
		return fmt.Errorf("decode linear %s reply: %w", op, err)
	}
	for _, e := range reply.Errors {
		if e.Extensions.Code == "RATELIMITED" {
			return fmt.Errorf("linear %s: %w", op, ErrRateLimited)
		}
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("linear %s: HTTP %d: %s", op, resp.StatusCode, bytes.TrimSpace(data))
	}
	if len(reply.Errors) > 0 {
		return fmt.Errorf("linear %s: %s", op, reply.Errors[0].Message)
	}
	if err := json.Unmarshal(reply.Data, out); err != nil {
		return fmt.Errorf("decode linear %s data: %w", op, err)
	}
	return nil
}

// issueFields is what the listing queries read to judge an issue, leaving
// blocking relations to blockers.
const issueFields = `id identifier title
	state { name type }
	labels(first: 20) { nodes { name } }
	children(first: 1) { nodes { id } }`

type issueNode struct {
	ID         string `json:"id"`
	Identifier string `json:"identifier"`
	Title      string `json:"title"`
	State      struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"state"`
	Labels struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"labels"`
	Children struct {
		Nodes []struct {
			ID string `json:"id"`
		} `json:"nodes"`
	} `json:"children"`
}

func (n issueNode) issue() Issue {
	i := Issue{ID: n.ID, Identifier: n.Identifier, Title: n.Title, State: n.State.Name, StateType: n.State.Type, HasChildren: len(n.Children.Nodes) > 0}
	for _, l := range n.Labels.Nodes {
		i.Labels = append(i.Labels, l.Name)
	}
	return i
}

// Issue reads an issue's ID and title.
func (c *Client) Issue(ctx context.Context, identifier string) (Parent, error) {
	q := `query Issue($id: String!) {
	issue(id: $id) { id identifier title }
}`
	var out struct {
		Issue *struct {
			ID         string `json:"id"`
			Identifier string `json:"identifier"`
			Title      string `json:"title"`
		} `json:"issue"`
	}
	if err := c.query(ctx, "Issue", q, map[string]any{"id": identifier}, &out); err != nil {
		return Parent{}, err
	}
	if out.Issue == nil || out.Issue.ID == "" {
		return Parent{}, fmt.Errorf("linear issue %s: %w", identifier, ErrNotFound)
	}
	return Parent{ID: out.Issue.ID, Identifier: out.Issue.Identifier, Name: out.Issue.Title}, nil
}

// IssueChildren reads a parent issue and its children that are not done or
// cancelled, with the blockers of each candidate and of each issue queued
// reports, which hopper has a queued task for. queued may be nil.
func (c *Client) IssueChildren(ctx context.Context, identifier string, queued func(identifier string) bool) (Parent, []Issue, error) {
	q := `query IssueChildren($id: String!, $filter: IssueFilter, $first: Int!, $after: String) {
	issue(id: $id) {
		id identifier title
		children(first: $first, after: $after, filter: $filter) {
			pageInfo { hasNextPage endCursor }
			nodes { ` + issueFields + ` }
		}
	}
}`
	var parent Parent
	issues, err := c.pages(ctx, "IssueChildren", q, map[string]any{"id": identifier, "filter": openFilter()}, queued,
		func(data json.RawMessage) (page, error) {
			var out struct {
				Issue *struct {
					ID         string `json:"id"`
					Identifier string `json:"identifier"`
					Title      string `json:"title"`
					Children   page   `json:"children"`
				} `json:"issue"`
			}
			if err := json.Unmarshal(data, &out); err != nil {
				return page{}, fmt.Errorf("decode linear IssueChildren data: %w", err)
			}
			if out.Issue == nil || out.Issue.ID == "" {
				return page{}, fmt.Errorf("linear issue %s: %w", identifier, ErrNotFound)
			}
			parent = Parent{ID: out.Issue.ID, Identifier: out.Issue.Identifier, Name: out.Issue.Title}
			return out.Issue.Children, nil
		})
	if err != nil {
		return Parent{}, nil, err
	}
	return parent, issues, nil
}

// ProjectIssues reads a project and its issues that are assigned to the key's
// own user and not done or cancelled, with blockers as IssueChildren reads
// them. A project holds other people's tickets too, and those are not
// hopper's to start.
func (c *Client) ProjectIssues(ctx context.Context, projectID string, queued func(identifier string) bool) (Parent, []Issue, error) {
	q := `query ProjectIssues($id: String!, $filter: IssueFilter, $first: Int!, $after: String) {
	project(id: $id) {
		id slugId name
		issues(first: $first, after: $after, filter: $filter) {
			pageInfo { hasNextPage endCursor }
			nodes { ` + issueFields + ` }
		}
	}
}`
	filter := openFilter()
	filter["assignee"] = map[string]any{"isMe": map[string]any{"eq": true}}
	var parent Parent
	issues, err := c.pages(ctx, "ProjectIssues", q, map[string]any{"id": projectID, "filter": filter}, queued,
		func(data json.RawMessage) (page, error) {
			var out struct {
				Project *struct {
					ID     string `json:"id"`
					Name   string `json:"name"`
					Issues page   `json:"issues"`
				} `json:"project"`
			}
			if err := json.Unmarshal(data, &out); err != nil {
				return page{}, fmt.Errorf("decode linear ProjectIssues data: %w", err)
			}
			if out.Project == nil || out.Project.ID == "" {
				return page{}, fmt.Errorf("linear project %s: %w", projectID, ErrNotFound)
			}
			parent = Parent{ID: out.Project.ID, Name: out.Project.Name}
			return out.Project.Issues, nil
		})
	if err != nil {
		return Parent{}, nil, err
	}
	return parent, issues, nil
}

// openFilter leaves out issues that are done or cancelled: they are never
// work, and every one listed costs against the key's budget.
func openFilter() map[string]any {
	return map[string]any{"state": map[string]any{"type": map[string]any{"nin": []string{"completed", "canceled"}}}}
}

type page struct {
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []issueNode `json:"nodes"`
}

// pages runs a listing query page by page, up to maxPages, and returns every
// issue with the blockers of each candidate. read decodes one page's data. A
// listing longer than maxPages is an error, so a caller never acts on part of
// one.
func (c *Client) pages(
	ctx context.Context,
	op, q string,
	vars map[string]any,
	queued func(string) bool,
	read func(json.RawMessage) (page, error),
) ([]Issue, error) {
	var (
		issues []Issue
		after  any
	)
	for range maxPages {
		vars["first"], vars["after"] = pageSize, after
		var data json.RawMessage
		if err := c.query(ctx, op, q, vars, &data); err != nil {
			return nil, err
		}
		p, err := read(data)
		if err != nil {
			return nil, err
		}
		for _, n := range p.Nodes {
			issues = append(issues, n.issue())
		}
		if !p.PageInfo.HasNextPage || p.PageInfo.EndCursor == "" {
			if err := c.blockers(ctx, issues, queued); err != nil {
				return nil, err
			}
			return issues, nil
		}
		after = p.PageInfo.EndCursor
	}
	return nil, fmt.Errorf("linear %s lists more than %d issues", op, maxPages*pageSize)
}

type relations struct {
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []struct {
		Type  string `json:"type"`
		Issue struct {
			Identifier string `json:"identifier"`
			State      struct {
				Name string `json:"name"`
			} `json:"state"`
		} `json:"issue"`
	} `json:"nodes"`
}

const relationFields = `pageInfo { hasNextPage endCursor }
	nodes { type issue { identifier state { name } } }`

// blockers fills in the blockers of each candidate and each queued issue, a
// batch of issues per query, sized to the batch so the cost follows the
// candidates. An issue with more relations than one page holds is read on
// alone. BlockersKnown stays false for an issue whose relations were not all
// read.
func (c *Client) blockers(ctx context.Context, issues []Issue, queued func(string) bool) error {
	index := map[string]int{}
	var ids []string
	for i, issue := range issues {
		if issue.Candidate() || (queued != nil && queued(issue.Identifier)) {
			index[issue.ID] = i
			ids = append(ids, issue.ID)
		}
	}
	q := `query IssueBlockers($filter: IssueFilter, $first: Int!, $relations: Int!) {
	issues(filter: $filter, first: $first) {
		nodes {
			id
			inverseRelations(first: $relations) { ` + relationFields + ` }
		}
	}
}`
	for batch := range slices.Chunk(ids, blockerBatchSize) {
		vars := map[string]any{
			"filter":    map[string]any{"id": map[string]any{"in": batch}},
			"first":     len(batch),
			"relations": relationPageSize,
		}
		var out struct {
			Issues struct {
				Nodes []struct {
					ID               string    `json:"id"`
					InverseRelations relations `json:"inverseRelations"`
				} `json:"nodes"`
			} `json:"issues"`
		}
		if err := c.query(ctx, "IssueBlockers", q, vars, &out); err != nil {
			return err
		}
		for _, n := range out.Issues.Nodes {
			i, ok := index[n.ID]
			if !ok {
				continue
			}
			known, err := c.readBlockers(ctx, &issues[i], n.InverseRelations)
			if err != nil {
				return err
			}
			issues[i].BlockersKnown = known
		}
	}
	return nil
}

// readBlockers adds the blockers in a page of an issue's relations, and reads
// the pages after it, up to maxPages in all. It reports whether it read them
// all.
func (c *Client) readBlockers(ctx context.Context, issue *Issue, rels relations) (bool, error) {
	q := `query IssueRelations($id: String!, $relations: Int!, $after: String) {
	issue(id: $id) {
		inverseRelations(first: $relations, after: $after) { ` + relationFields + ` }
	}
}`
	issue.Blockers = nil
	for page := 1; ; page++ {
		for _, rel := range rels.Nodes {
			if rel.Type == "blocks" {
				issue.Blockers = append(issue.Blockers, Blocker{Identifier: rel.Issue.Identifier, State: rel.Issue.State.Name})
			}
		}
		if !rels.PageInfo.HasNextPage {
			return true, nil
		}
		if rels.PageInfo.EndCursor == "" || page == maxPages {
			break
		}
		vars := map[string]any{"id": issue.ID, "relations": relationPageSize, "after": rels.PageInfo.EndCursor}
		var out struct {
			Issue *struct {
				InverseRelations relations `json:"inverseRelations"`
			} `json:"issue"`
		}
		if err := c.query(ctx, "IssueRelations", q, vars, &out); err != nil {
			return false, err
		}
		if out.Issue == nil {
			return false, nil
		}
		rels = out.Issue.InverseRelations
	}
	slog.Warn("a Linear issue has too many relations to read its blockers", "issue", issue.Identifier)
	return false, nil
}

// Project finds a project from its URL, slug ID or UUID.
func (c *Client) Project(ctx context.Context, ref string) (Project, error) {
	id := projectRefID(ref)
	if id == "" {
		return Project{}, fmt.Errorf("%q is not a Linear project URL, slug or ID", ref)
	}
	q := `query Project($id: String!) {
	project(id: $id) { id slugId name }
}`
	var out struct {
		Project *struct {
			ID     string `json:"id"`
			SlugID string `json:"slugId"`
			Name   string `json:"name"`
		} `json:"project"`
	}
	if err := c.query(ctx, "Project", q, map[string]any{"id": id}, &out); err != nil {
		return Project{}, err
	}
	if out.Project == nil || out.Project.ID == "" {
		return Project{}, fmt.Errorf("linear project %q: %w", ref, ErrNotFound)
	}
	return Project{ID: out.Project.ID, SlugID: out.Project.SlugID, Name: out.Project.Name}, nil
}

// projectRefID is what Linear's project(id:) takes, from a project URL, a
// bare slug ID or a UUID.
func projectRefID(ref string) string {
	ref = strings.TrimSuffix(strings.TrimSpace(ref), "/")
	if len(ref) == 36 && strings.Count(ref, "-") == 4 && !strings.Contains(ref, "/") {
		return ref
	}
	if _, rest, ok := strings.Cut(ref, "/project/"); ok {
		ref, _, _ = strings.Cut(rest, "/")
	}
	if i := strings.IndexAny(ref, "?#"); i >= 0 {
		ref = ref[:i]
	}
	// A URL slug is "<name-slug>-<slugID>".
	if dash := strings.LastIndex(ref, "-"); dash >= 0 && dash+1 < len(ref) {
		ref = ref[dash+1:]
	}
	return ref
}

// Ticket reads one issue with its description and people's comments, oldest
// first. Comments from integrations are left out.
func (c *Client) Ticket(ctx context.Context, identifier string) (Ticket, error) {
	q := `query Ticket($id: String!, $first: Int!) {
	issue(id: $id) {
		id identifier title url description
		state { name }
		comments(first: $first) {
			nodes { body createdAt user { name } botActor { name } }
		}
	}
}`
	var out struct {
		Issue *struct {
			ID          string `json:"id"`
			Identifier  string `json:"identifier"`
			Title       string `json:"title"`
			URL         string `json:"url"`
			Description string `json:"description"`
			State       struct {
				Name string `json:"name"`
			} `json:"state"`
			Comments struct {
				Nodes []struct {
					Body      string    `json:"body"`
					CreatedAt time.Time `json:"createdAt"`
					User      *struct {
						Name string `json:"name"`
					} `json:"user"`
					BotActor *struct {
						Name string `json:"name"`
					} `json:"botActor"`
				} `json:"nodes"`
			} `json:"comments"`
		} `json:"issue"`
	}
	if err := c.query(ctx, "Ticket", q, map[string]any{"id": identifier, "first": maxComments}, &out); err != nil {
		return Ticket{}, err
	}
	if out.Issue == nil || out.Issue.ID == "" {
		return Ticket{}, fmt.Errorf("linear issue %s: %w", identifier, ErrNotFound)
	}
	i := out.Issue
	t := Ticket{ID: i.ID, Identifier: i.Identifier, Title: i.Title, State: i.State.Name, URL: i.URL, Description: i.Description}
	for _, n := range i.Comments.Nodes {
		if n.User == nil || n.BotActor != nil {
			continue
		}
		t.Comments = append(t.Comments, Comment{Author: n.User.Name, Body: n.Body, CreatedAt: n.CreatedAt})
	}
	slices.SortStableFunc(t.Comments, func(a, b Comment) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return t, nil
}

// MoveTo moves an issue to the named state of its team, unless it is already
// past it: one that has started, finished or been cancelled stays where it is.
// It reports whether the issue moved.
func (c *Client) MoveTo(ctx context.Context, identifier, state string) (bool, error) {
	is, err := c.issueStates(ctx, identifier)
	if err != nil {
		return false, err
	}
	switch is.stateType {
	case "triage", "backlog", "unstarted":
	default:
		return false, nil
	}
	if _, err := c.moveIssue(ctx, identifier, is, state); err != nil {
		return false, err
	}
	return true, nil
}

// SetState moves an issue to the named state of its team from wherever it
// is, and returns the state it was in and the one it is in now, as the team
// names them. An issue already there is left alone.
func (c *Client) SetState(ctx context.Context, identifier, state string) (from, to string, err error) {
	is, err := c.issueStates(ctx, identifier)
	if err != nil {
		return "", "", err
	}
	if strings.EqualFold(is.state, state) {
		return is.state, is.state, nil
	}
	to, err = c.moveIssue(ctx, identifier, is, state)
	return is.state, to, err
}

// Finish moves an issue to the named state of its team when its work is
// done, unless it is in that state already, finished or cancelled. It
// reports whether the issue moved.
func (c *Client) Finish(ctx context.Context, identifier, state string) (bool, error) {
	is, err := c.issueStates(ctx, identifier)
	if err != nil {
		return false, err
	}
	if strings.EqualFold(is.state, state) {
		return false, nil
	}
	switch is.stateType {
	case "completed", "canceled":
		return false, nil
	}
	if _, err := c.moveIssue(ctx, identifier, is, state); err != nil {
		return false, err
	}
	return true, nil
}

type issueStates struct {
	id, state, stateType string
	// team maps the team's state names to their IDs.
	team map[string]string
}

func (c *Client) issueStates(ctx context.Context, identifier string) (*issueStates, error) {
	q := `query IssueStates($id: String!) {
	issue(id: $id) {
		id
		state { name type }
		team { states(first: 50) { nodes { id name } } }
	}
}`
	var out struct {
		Issue *struct {
			ID    string `json:"id"`
			State struct {
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"state"`
			Team struct {
				States struct {
					Nodes []struct {
						ID   string `json:"id"`
						Name string `json:"name"`
					} `json:"nodes"`
				} `json:"states"`
			} `json:"team"`
		} `json:"issue"`
	}
	if err := c.query(ctx, "IssueStates", q, map[string]any{"id": identifier}, &out); err != nil {
		return nil, err
	}
	if out.Issue == nil || out.Issue.ID == "" {
		return nil, fmt.Errorf("linear issue %s: %w", identifier, ErrNotFound)
	}
	is := &issueStates{id: out.Issue.ID, state: out.Issue.State.Name, stateType: out.Issue.State.Type, team: map[string]string{}}
	for _, s := range out.Issue.Team.States.Nodes {
		is.team[s.Name] = s.ID
	}
	return is, nil
}

// moveIssue moves the issue to the team's state named state, and returns the
// team's name for it.
func (c *Client) moveIssue(ctx context.Context, identifier string, is *issueStates, state string) (string, error) {
	var stateID, name string
	for n, id := range is.team {
		if strings.EqualFold(n, state) {
			stateID, name = id, n
		}
	}
	if stateID == "" {
		return "", fmt.Errorf("the team of %s has no %q state", identifier, state)
	}
	m := `mutation MoveIssue($id: String!, $stateId: String!) {
	issueUpdate(id: $id, input: {stateId: $stateId}) { success }
}`
	var moved struct {
		IssueUpdate struct {
			Success bool `json:"success"`
		} `json:"issueUpdate"`
	}
	if err := c.query(ctx, "MoveIssue", m, map[string]any{"id": is.id, "stateId": stateID}, &moved); err != nil {
		return "", err
	}
	if !moved.IssueUpdate.Success {
		return "", fmt.Errorf("linear did not move %s to %s", identifier, state)
	}
	return name, nil
}
