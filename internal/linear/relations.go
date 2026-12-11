package linear

import (
	"context"
	"fmt"
)

// Blockers reads every issue that blocks an issue. An issue with more
// blockers than hopper reads is an error, so a caller never checks against
// part of them.
func (c *Client) Blockers(ctx context.Context, identifier string) ([]Blocker, error) {
	q := `query IssueRelations($id: String!, $relations: Int!, $after: String) {
	issue(id: $id) {
		id identifier
		inverseRelations(first: $relations, after: $after) { ` + relationFields + ` }
	}
}`
	var out struct {
		Issue *struct {
			ID               string    `json:"id"`
			Identifier       string    `json:"identifier"`
			InverseRelations relations `json:"inverseRelations"`
		} `json:"issue"`
	}
	if err := c.query(ctx, "IssueRelations", q, map[string]any{"id": identifier, "relations": relationPageSize}, &out); err != nil {
		return nil, err
	}
	if out.Issue == nil || out.Issue.ID == "" {
		return nil, fmt.Errorf("linear issue %s: %w", identifier, ErrNotFound)
	}
	issue := Issue{ID: out.Issue.ID, Identifier: out.Issue.Identifier}
	known, err := c.readBlockers(ctx, &issue, out.Issue.InverseRelations)
	if err != nil {
		return nil, err
	}
	if !known {
		return nil, fmt.Errorf("%s has too many relations to read its blockers", identifier)
	}
	return issue.Blockers, nil
}

// Block records in Linear that one issue blocks another, both given by ID.
func (c *Client) Block(ctx context.Context, blockerID, blockedID string) error {
	m := `mutation BlockIssue($input: IssueRelationCreateInput!) {
	issueRelationCreate(input: $input) { success }
}`
	input := map[string]any{"issueId": blockerID, "relatedIssueId": blockedID, "type": "blocks"}
	var out struct {
		IssueRelationCreate struct {
			Success bool `json:"success"`
		} `json:"issueRelationCreate"`
	}
	if err := c.query(ctx, "BlockIssue", m, map[string]any{"input": input}, &out); err != nil {
		return err
	}
	if !out.IssueRelationCreate.Success {
		return fmt.Errorf("linear did not record that %s blocks %s", blockerID, blockedID)
	}
	return nil
}

// Child is a sub-issue as a plan's filing reads it, in any state.
type Child struct {
	ID          string
	Identifier  string
	Title       string
	Description string
	State       string
	// StateType is Linear's kind of state: triage, backlog, unstarted,
	// started, completed or canceled.
	StateType string
	Labels    []string
}

// AllChildren reads every sub-issue of a parent issue, finished and
// cancelled ones too, with their descriptions. A parent with more than
// maxPages pages of them is an error.
func (c *Client) AllChildren(ctx context.Context, parent string) ([]Child, error) {
	q := `query AllChildren($id: String!, $first: Int!, $after: String) {
	issue(id: $id) {
		id
		children(first: $first, after: $after) {
			pageInfo { hasNextPage endCursor }
			nodes { id identifier title description state { name type } labels(first: 20) { nodes { name } } }
		}
	}
}`
	var children []Child
	var after any
	for range maxPages {
		var out struct {
			Issue *struct {
				ID       string `json:"id"`
				Children struct {
					PageInfo struct {
						HasNextPage bool   `json:"hasNextPage"`
						EndCursor   string `json:"endCursor"`
					} `json:"pageInfo"`
					Nodes []struct {
						ID          string `json:"id"`
						Identifier  string `json:"identifier"`
						Title       string `json:"title"`
						Description string `json:"description"`
						State       struct {
							Name string `json:"name"`
							Type string `json:"type"`
						} `json:"state"`
						Labels struct {
							Nodes []struct {
								Name string `json:"name"`
							} `json:"nodes"`
						} `json:"labels"`
					} `json:"nodes"`
				} `json:"children"`
			} `json:"issue"`
		}
		if err := c.query(ctx, "AllChildren", q, map[string]any{"id": parent, "first": pageSize, "after": after}, &out); err != nil {
			return nil, err
		}
		if out.Issue == nil || out.Issue.ID == "" {
			return nil, fmt.Errorf("linear issue %s: %w", parent, ErrNotFound)
		}
		for _, n := range out.Issue.Children.Nodes {
			child := Child{ID: n.ID, Identifier: n.Identifier, Title: n.Title, Description: n.Description, State: n.State.Name, StateType: n.State.Type}
			for _, l := range n.Labels.Nodes {
				child.Labels = append(child.Labels, l.Name)
			}
			children = append(children, child)
		}
		info := out.Issue.Children.PageInfo
		if !info.HasNextPage {
			return children, nil
		}
		after = info.EndCursor
	}
	return nil, fmt.Errorf("%s has more sub-issues than hopper reads", parent)
}
