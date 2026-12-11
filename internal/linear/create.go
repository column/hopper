package linear

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Todo is the state a quick task's issue is filed in.
const Todo = "Todo"

// Backlog is the state a new parent issue is filed in, which ingest never
// makes a task of.
const Backlog = "Backlog"

// NewIssue is an issue for the daemon to file, under a parent issue (its
// identifier) or a project (its ID, as Project finds it), assigned to the
// key's own user.
type NewIssue struct {
	Title       string
	Description string
	Parent      string
	Project     string
	State       string
	// Label is a label to add, such as "repo:trellis"; it must exist.
	Label string
	// DueDate is the issue's due date, a YYYY-MM-DD day, or empty for none.
	DueDate string
}

// CreatedIssue is an issue the daemon filed.
type CreatedIssue struct {
	ID         string `json:"id"`
	Identifier string `json:"identifier"`
	Title      string `json:"title"`
	URL        string `json:"url"`
}

type team struct {
	ID     string `json:"id"`
	States struct {
		Nodes []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"states"`
}

func (t team) state(name string) string {
	for _, s := range t.States.Nodes {
		if strings.EqualFold(s.Name, name) {
			return s.ID
		}
	}
	return ""
}

const teamFields = `id states(first: 50) { nodes { id name } }`

// CreateIssue files an issue in the team of its parent or project, in the
// named state.
func (c *Client) CreateIssue(ctx context.Context, n NewIssue) (CreatedIssue, error) {
	if (n.Parent == "") == (n.Project == "") {
		return CreatedIssue{}, errors.New("create issue: give a parent issue or a project, not both")
	}
	input, err := c.issueInput(ctx, n)
	if err != nil {
		return CreatedIssue{}, err
	}
	m := `mutation CreateIssue($input: IssueCreateInput!) {
	issueCreate(input: $input) { success issue { id identifier title url } }
}`
	var out struct {
		IssueCreate struct {
			Success bool          `json:"success"`
			Issue   *CreatedIssue `json:"issue"`
		} `json:"issueCreate"`
	}
	if err := c.query(ctx, "CreateIssue", m, map[string]any{"input": input}, &out); err != nil {
		return CreatedIssue{}, err
	}
	if !out.IssueCreate.Success || out.IssueCreate.Issue == nil || out.IssueCreate.Issue.Identifier == "" {
		return CreatedIssue{}, fmt.Errorf("linear did not create the issue %q", n.Title)
	}
	return *out.IssueCreate.Issue, nil
}

// issueInput reads where the issue goes, the key's user and the state and
// label IDs, and makes the issueCreate input.
func (c *Client) issueInput(ctx context.Context, n NewIssue) (map[string]any, error) {
	input := map[string]any{"title": n.Title}
	if n.Description != "" {
		input["description"] = n.Description
	}
	if n.DueDate != "" {
		input["dueDate"] = n.DueDate
	}
	var (
		t        team
		viewerID string
		err      error
	)
	if n.Parent != "" {
		t, viewerID, err = c.parentTarget(ctx, n.Parent, input)
	} else {
		t, viewerID, err = c.projectTarget(ctx, n.Project, input)
	}
	if err != nil {
		return nil, err
	}
	stateID := t.state(n.State)
	if stateID == "" {
		return nil, fmt.Errorf("the team has no %q state", n.State)
	}
	input["teamId"], input["stateId"], input["assigneeId"] = t.ID, stateID, viewerID
	if n.Label != "" {
		labelID, err := c.label(ctx, n.Label, t.ID)
		if err != nil {
			return nil, err
		}
		input["labelIds"] = []string{labelID}
	}
	return input, nil
}

// parentTarget reads a parent issue's team. The new issue goes in the
// parent's project too, if it has one.
func (c *Client) parentTarget(ctx context.Context, parent string, input map[string]any) (team, string, error) {
	q := `query IssueTarget($id: String!) {
	viewer { id }
	issue(id: $id) { id project { id } team { ` + teamFields + ` } }
}`
	var out struct {
		Viewer struct {
			ID string `json:"id"`
		} `json:"viewer"`
		Issue *struct {
			ID      string `json:"id"`
			Project *struct {
				ID string `json:"id"`
			} `json:"project"`
			Team team `json:"team"`
		} `json:"issue"`
	}
	if err := c.query(ctx, "IssueTarget", q, map[string]any{"id": parent}, &out); err != nil {
		return team{}, "", err
	}
	if out.Issue == nil || out.Issue.ID == "" {
		return team{}, "", fmt.Errorf("linear issue %s: %w", parent, ErrNotFound)
	}
	input["parentId"] = out.Issue.ID
	if out.Issue.Project != nil && out.Issue.Project.ID != "" {
		input["projectId"] = out.Issue.Project.ID
	}
	return out.Issue.Team, out.Viewer.ID, nil
}

// projectTarget reads a project's team. A project shared by several teams is
// an error, since hopper cannot tell which the issue belongs in.
func (c *Client) projectTarget(ctx context.Context, id string, input map[string]any) (team, string, error) {
	q := `query ProjectTarget($id: String!) {
	viewer { id }
	project(id: $id) { id name teams(first: 2) { nodes { ` + teamFields + ` } } }
}`
	var out struct {
		Viewer struct {
			ID string `json:"id"`
		} `json:"viewer"`
		Project *struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Teams struct {
				Nodes []team `json:"nodes"`
			} `json:"teams"`
		} `json:"project"`
	}
	if err := c.query(ctx, "ProjectTarget", q, map[string]any{"id": id}, &out); err != nil {
		return team{}, "", err
	}
	if out.Project == nil || out.Project.ID == "" {
		return team{}, "", fmt.Errorf("linear project %q: %w", id, ErrNotFound)
	}
	if n := len(out.Project.Teams.Nodes); n != 1 {
		return team{}, "", fmt.Errorf("project %s belongs to %d teams; file the issue under a parent issue instead", out.Project.Name, n)
	}
	input["projectId"] = out.Project.ID
	return out.Project.Teams.Nodes[0], out.Viewer.ID, nil
}

// label finds a label by name, in any case, that the team can use: the
// team's own or one for the whole workspace.
func (c *Client) label(ctx context.Context, name, teamID string) (string, error) {
	q := `query IssueLabel($name: String!) {
	issueLabels(filter: {name: {eqIgnoreCase: $name}}, first: 20) { nodes { id name team { id } } }
}`
	var out struct {
		IssueLabels struct {
			Nodes []struct {
				ID   string `json:"id"`
				Team *struct {
					ID string `json:"id"`
				} `json:"team"`
			} `json:"nodes"`
		} `json:"issueLabels"`
	}
	if err := c.query(ctx, "IssueLabel", q, map[string]any{"name": name}, &out); err != nil {
		return "", err
	}
	for _, l := range out.IssueLabels.Nodes {
		if l.Team == nil || l.Team.ID == teamID {
			return l.ID, nil
		}
	}
	return "", fmt.Errorf("linear label %q: %w", name, ErrNotFound)
}

// CheckLabel reports an error unless issues under the parent can have the
// label: one of the parent's team or of the whole workspace.
func (c *Client) CheckLabel(ctx context.Context, parent, name string) error {
	t, _, err := c.parentTarget(ctx, parent, map[string]any{})
	if err != nil {
		return err
	}
	_, err = c.label(ctx, name, t.ID)
	return err
}

// UpdateText sets an issue's title and description, by its Linear ID.
func (c *Client) UpdateText(ctx context.Context, id, title, description string) error {
	m := `mutation UpdateIssueText($id: String!, $title: String!, $description: String!) {
	issueUpdate(id: $id, input: {title: $title, description: $description}) { success }
}`
	var out struct {
		IssueUpdate struct {
			Success bool `json:"success"`
		} `json:"issueUpdate"`
	}
	if err := c.query(ctx, "UpdateIssueText", m, map[string]any{"id": id, "title": title, "description": description}, &out); err != nil {
		return err
	}
	if !out.IssueUpdate.Success {
		return fmt.Errorf("linear did not update the text of %s", id)
	}
	return nil
}
