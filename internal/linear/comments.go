package linear

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// User is a Linear user. The key's own is Viewer's answer.
type User struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// IssueComment is a comment on an issue under a tracked parent. UserID is
// empty for an integration's comment.
type IssueComment struct {
	ID        string
	Issue     string
	UserID    string
	Author    string
	Body      string
	URL       string
	CreatedAt time.Time
}

// Posted is a comment the key wrote.
type Posted struct {
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"created_at"`
}

// Viewer is the user the API key belongs to.
func (c *Client) Viewer(ctx context.Context) (User, error) {
	q := `query Viewer {
	viewer { id name }
}`
	var out struct {
		Viewer User `json:"viewer"`
	}
	if err := c.query(ctx, "Viewer", q, nil, &out); err != nil {
		return User{}, err
	}
	if out.Viewer.ID == "" {
		return User{}, fmt.Errorf("linear viewer: %w", ErrNotFound)
	}
	return out.Viewer, nil
}

// CommentsSince reads the comments created after since on the children of a
// parent issue, or on the issues of a project, oldest first. A listing longer
// than maxPages is an error, so a caller never moves past comments it did not
// see.
func (c *Client) CommentsSince(ctx context.Context, parentID string, project bool, since time.Time) ([]IssueComment, error) {
	issue := map[string]any{"parent": map[string]any{"id": map[string]any{"eq": parentID}}}
	if project {
		issue = map[string]any{"project": map[string]any{"id": map[string]any{"eq": parentID}}}
	}
	return c.commentsSince(ctx, issue, since)
}

// TicketCommentsSince reads the comments created after since on one issue,
// oldest first, with the same limit as CommentsSince.
func (c *Client) TicketCommentsSince(ctx context.Context, identifier string, since time.Time) ([]IssueComment, error) {
	issue, err := c.Issue(ctx, identifier)
	if err != nil {
		return nil, err
	}
	return c.commentsSince(ctx, map[string]any{"id": map[string]any{"eq": issue.ID}}, since)
}

func (c *Client) commentsSince(ctx context.Context, issue map[string]any, since time.Time) ([]IssueComment, error) {
	q := `query Comments($filter: CommentFilter, $first: Int!, $after: String) {
	comments(first: $first, after: $after, filter: $filter) {
		pageInfo { hasNextPage endCursor }
		nodes { id body url createdAt issue { identifier } user { id name } botActor { name } }
	}
}`
	filter := map[string]any{
		"issue":     issue,
		"createdAt": map[string]any{"gt": since.UTC().Format(time.RFC3339Nano)},
	}
	var (
		comments []IssueComment
		after    any
	)
	for range maxPages {
		var out struct {
			Comments struct {
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
				Nodes []struct {
					ID        string    `json:"id"`
					Body      string    `json:"body"`
					URL       string    `json:"url"`
					CreatedAt time.Time `json:"createdAt"`
					Issue     *struct {
						Identifier string `json:"identifier"`
					} `json:"issue"`
					User     *User `json:"user"`
					BotActor *struct {
						Name string `json:"name"`
					} `json:"botActor"`
				} `json:"nodes"`
			} `json:"comments"`
		}
		vars := map[string]any{"filter": filter, "first": pageSize, "after": after}
		if err := c.query(ctx, "Comments", q, vars, &out); err != nil {
			return nil, err
		}
		for _, n := range out.Comments.Nodes {
			if n.Issue == nil {
				continue
			}
			ic := IssueComment{ID: n.ID, Issue: n.Issue.Identifier, Body: n.Body, URL: n.URL, CreatedAt: n.CreatedAt}
			switch {
			case n.User != nil:
				ic.UserID, ic.Author = n.User.ID, n.User.Name
			case n.BotActor != nil:
				ic.Author = n.BotActor.Name
			}
			comments = append(comments, ic)
		}
		info := out.Comments.PageInfo
		if !info.HasNextPage || info.EndCursor == "" {
			slices.SortStableFunc(comments, func(a, b IssueComment) int { return a.CreatedAt.Compare(b.CreatedAt) })
			return comments, nil
		}
		after = info.EndCursor
	}
	return nil, fmt.Errorf("linear comments since %s number more than %d", since.Format(time.RFC3339), maxPages*pageSize)
}

// CreateComment posts body on an issue as the key's user.
func (c *Client) CreateComment(ctx context.Context, identifier, body string) (Posted, error) {
	issue, err := c.Issue(ctx, identifier)
	if err != nil {
		return Posted{}, err
	}
	m := `mutation CreateComment($issueId: String!, $body: String!) {
	commentCreate(input: {issueId: $issueId, body: $body}) { success comment { id url createdAt } }
}`
	var out struct {
		CommentCreate struct {
			Success bool `json:"success"`
			Comment *struct {
				ID        string    `json:"id"`
				URL       string    `json:"url"`
				CreatedAt time.Time `json:"createdAt"`
			} `json:"comment"`
		} `json:"commentCreate"`
	}
	if err := c.query(ctx, "CreateComment", m, map[string]any{"issueId": issue.ID, "body": body}, &out); err != nil {
		return Posted{}, err
	}
	created := out.CommentCreate.Comment
	if !out.CommentCreate.Success || created == nil || created.ID == "" {
		return Posted{}, fmt.Errorf("linear did not comment on %s", identifier)
	}
	posted := Posted{ID: created.ID, URL: created.URL, CreatedAt: created.CreatedAt}
	return posted, nil
}
