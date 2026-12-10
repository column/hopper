package pr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/column/hopper/internal/gh"
)

// BatchSize is how many PRs one query reads.
const BatchSize = 20

const prFields = `
fragment prFields on PullRequest {
  number
  url
  title
  state
  author { login }
  headRefOid
  mergeable
  mergeStateStatus
  reviewDecision
  mergedAt
  baseRef {
    refUpdateRule { requiredStatusCheckContexts }
    rules(first: 100) {
      nodes {
        parameters {
          ... on RequiredStatusChecksParameters {
            requiredStatusChecks { context }
          }
        }
      }
    }
  }
  reviewRequests(first: 30) {
    nodes {
      requestedReviewer {
        __typename
        ... on User { login }
        ... on Bot { login }
        ... on Team { combinedSlug }
      }
    }
  }
  reviews(last: 50) {
    nodes {
      databaseId
      url
      state
      body
      submittedAt
      author { login }
      comments(first: 50) {
        totalCount
        nodes {
          databaseId
          url
          body
          path
          createdAt
          author { login }
        }
      }
    }
  }
  comments(last: 50) {
    nodes {
      databaseId
      url
      body
      createdAt
      author { login }
    }
  }
}
`

// checksFragment is per PR: GitHub's isRequired takes the PR's number.
func checksFragment(i, number int) string {
	return fmt.Sprintf(`
fragment prChecks%d on PullRequest {
  commits(last: 1) {
    nodes {
      commit {
        oid
        statusCheckRollup {
          id
          contexts(first: 100) {%s
          }
        }
      }
    }
  }
}
`, i, contextsSelection(number))
}

func contextsSelection(number int) string {
	return fmt.Sprintf(`
            pageInfo { hasNextPage endCursor }
            nodes {
              __typename
              ... on CheckRun {
                databaseId
                name
                status
                conclusion
                detailsUrl
                checkSuite { app { slug } }
                isRequired(pullRequestNumber: %[1]d)
              }
              ... on StatusContext {
                context
                state
                targetUrl
                isRequired(pullRequestNumber: %[1]d)
              }
            }`, number)
}

type graphQLError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
}

type contexts struct {
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []rollupItem `json:"nodes"`
}

// rollupItem is the union of the CheckRun and StatusContext fields read.
type rollupItem struct {
	DatabaseID int64  `json:"databaseId"`
	Name       string `json:"name"`
	Context    string `json:"context"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	State      string `json:"state"`
	DetailsURL string `json:"detailsUrl"`
	TargetURL  string `json:"targetUrl"`
	Required   bool   `json:"isRequired"`
	CheckSuite *struct {
		App *struct {
			Slug string `json:"slug"`
		} `json:"app"`
	} `json:"checkSuite"`
}

func (it rollupItem) app() string {
	if it.CheckSuite == nil || it.CheckSuite.App == nil {
		return ""
	}
	return it.CheckSuite.App.Slug
}

// reviewNode is a review with its line comments. A reply in a review thread,
// however old the thread, is a comment of the new review that holds it, so
// the latest reviews carry every new line comment.
type reviewNode struct {
	commentNode
	Comments struct {
		TotalCount int           `json:"totalCount"`
		Nodes      []commentNode `json:"nodes"`
	} `json:"comments"`
}

// commentNode is a comment, a review or a review's line comment.
type commentNode struct {
	DatabaseID  int64     `json:"databaseId"`
	URL         string    `json:"url"`
	State       string    `json:"state"`
	Body        string    `json:"body"`
	Path        string    `json:"path"`
	CreatedAt   time.Time `json:"createdAt"`
	SubmittedAt time.Time `json:"submittedAt"`
	Author      *login    `json:"author"`
}

func (c commentNode) author() string {
	if c.Author == nil {
		return ""
	}
	return c.Author.Login
}

type login struct {
	Login string `json:"login"`
}

type prNode struct {
	Number         int       `json:"number"`
	URL            string    `json:"url"`
	Title          string    `json:"title"`
	State          string    `json:"state"`
	Author         *login    `json:"author"`
	HeadRefOid     string    `json:"headRefOid"`
	Mergeable      string    `json:"mergeable"`
	MergeState     string    `json:"mergeStateStatus"`
	ReviewDecision string    `json:"reviewDecision"`
	MergedAt       time.Time `json:"mergedAt"`
	BaseRef        *struct {
		RefUpdateRule *struct {
			RequiredStatusCheckContexts []string `json:"requiredStatusCheckContexts"`
		} `json:"refUpdateRule"`
		Rules struct {
			Nodes []struct {
				Parameters struct {
					RequiredStatusChecks []struct {
						Context string `json:"context"`
					} `json:"requiredStatusChecks"`
				} `json:"parameters"`
			} `json:"nodes"`
		} `json:"rules"`
	} `json:"baseRef"`
	ReviewRequests struct {
		Nodes []struct {
			RequestedReviewer struct {
				Login        string `json:"login"`
				CombinedSlug string `json:"combinedSlug"`
			} `json:"requestedReviewer"`
		} `json:"nodes"`
	} `json:"reviewRequests"`
	Reviews struct {
		Nodes []reviewNode `json:"nodes"`
	} `json:"reviews"`
	Comments struct {
		Nodes []commentNode `json:"nodes"`
	} `json:"comments"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				OID               string `json:"oid"`
				StatusCheckRollup *struct {
					ID       string   `json:"id"`
					Contexts contexts `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

// requiredContexts are the checks the base branch's protection and rulesets
// require, as GitHub reports them.
func (n *prNode) requiredContexts() []string {
	if n.BaseRef == nil {
		return nil
	}
	var out []string
	if n.BaseRef.RefUpdateRule != nil {
		out = append(out, n.BaseRef.RefUpdateRule.RequiredStatusCheckContexts...)
	}
	for _, rule := range n.BaseRef.Rules.Nodes {
		for _, c := range rule.Parameters.RequiredStatusChecks {
			out = append(out, c.Context)
		}
	}
	return out
}

func (n *prNode) status() Status {
	st := Status{
		Number:         n.Number,
		URL:            n.URL,
		Title:          n.Title,
		State:          stateOf(n.State),
		HeadSHA:        n.HeadRefOid,
		MergeState:     n.MergeState,
		ReviewDecision: n.ReviewDecision,
		Mergeable:      MergeableUnknown,
		CI:             CINone,
		MergedAt:       n.MergedAt,
	}
	if n.Author != nil {
		st.Author = n.Author.Login
	}
	switch n.Mergeable {
	case "MERGEABLE":
		st.Mergeable = MergeableClean
	case "CONFLICTING":
		st.Mergeable = MergeableConflict
	}
	if len(n.Commits.Nodes) > 0 {
		commit := n.Commits.Nodes[0].Commit
		switch {
		case n.HeadRefOid != "" && commit.OID != n.HeadRefOid:
			// The commit list can lag a push; the old head's checks say
			// nothing about the new one.
			st.CI = CIPending
		case commit.StatusCheckRollup != nil:
			st.CI, st.Failing = summarize(commit.StatusCheckRollup.Contexts.Nodes, n.requiredContexts(), commit.OID)
		default:
			st.CI, st.Failing = summarize(nil, n.requiredContexts(), commit.OID)
		}
	}
	seen := map[string]bool{}
	for _, rr := range n.ReviewRequests.Nodes {
		who := rr.RequestedReviewer.Login
		if who == "" {
			who = rr.RequestedReviewer.CombinedSlug
		}
		if who != "" && !seen[who] {
			seen[who] = true
			st.Requested = append(st.Requested, who)
		}
	}
	for _, r := range n.Reviews.Nodes {
		if r.author() == "" {
			continue
		}
		st.Reviews = append(st.Reviews, Review{Author: r.author(), State: r.State, Body: r.Body, At: r.SubmittedAt})
	}
	st.Comments = n.comments(st.Author)
	return st
}

// comments are the PR's conversation comments, the bodies of its reviews and
// its review threads' comments, by anyone but the PR's author, oldest first.
// The author is the agent, answering.
func (n *prNode) comments(author string) []Comment {
	var out []Comment
	add := func(kind string, c commentNode, at time.Time) {
		who := c.author()
		if who == "" || who == author || strings.TrimSpace(c.Body) == "" || c.DatabaseID == 0 {
			return
		}
		out = append(out, Comment{ID: kind + ":" + strconv.FormatInt(c.DatabaseID, 10), Author: who, Body: c.Body, URL: c.URL, Path: c.Path, At: at})
	}
	for _, c := range n.Comments.Nodes {
		add("comment", c, c.CreatedAt)
	}
	for _, r := range n.Reviews.Nodes {
		for _, c := range r.Comments.Nodes {
			add("review_comment", c, c.CreatedAt)
		}
		// A deferral is reviewbot handing the PR to a person, which the
		// reviewers card already shows.
		if strings.EqualFold(r.author(), ReviewbotLogin) && deferred(Review{State: r.State, Body: r.Body}) {
			continue
		}
		review := r.commentNode
		if more := r.Comments.TotalCount - len(r.Comments.Nodes); more > 0 {
			tail := "1 more line comment"
			if more > 1 {
				tail = fmt.Sprintf("%d more line comments", more)
			}
			review.Body = strings.TrimSpace(review.Body + "\n\n(" + tail + " in this review on GitHub)")
		}
		add("review", review, r.SubmittedAt)
	}
	slices.SortStableFunc(out, func(a, b Comment) int { return a.At.Compare(b.At) })
	return out
}

// summarize reads required checks only: they are what merging waits on. A
// required check not reported yet counts as running, as GitHub shows it
// "Expected".
func summarize(items []rollupItem, required []string, head string) (CI, []Check) {
	running := false
	var failing []Check
	reported := map[string]bool{}
	known := len(required) > 0
	for _, it := range items {
		if !it.Required {
			continue
		}
		known = true
		name := it.Name
		if name == "" {
			name = it.Context
		}
		reported[name] = true
		switch it.Status {
		case "REQUESTED", "QUEUED", "IN_PROGRESS", "PENDING", "WAITING":
			running = true
		}
		switch it.Conclusion {
		case "FAILURE", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE", "STALE":
			id := "check:" + strconv.FormatInt(it.DatabaseID, 10)
			if it.DatabaseID == 0 {
				id = "check:" + head + ":" + name
			}
			failing = append(failing, Check{ID: id, Name: name, URL: it.DetailsURL, App: it.app()})
		}
		switch it.State {
		case "PENDING", "EXPECTED":
			running = true
		case "FAILURE", "ERROR":
			failing = append(failing, Check{ID: "status:" + head + ":" + name, Name: name, URL: it.TargetURL})
		}
	}
	for _, c := range required {
		if !reported[c] {
			running = true
		}
	}
	switch {
	case running:
		return CIPending, failing
	case len(failing) > 0:
		return CIFailing, failing
	case known:
		return CIPassing, nil
	}
	return CINone, nil
}

// Fetch reads every PR in refs, BatchSize to a query. A PR GitHub no longer
// has is left out of the result. A rate limit is gh.ErrRateLimit.
func Fetch(ctx context.Context, g gh.Runner, refs []Ref) (map[Ref]Status, error) {
	out := make(map[Ref]Status, len(refs))
	for start := 0; start < len(refs); start += BatchSize {
		batch := refs[start:min(start+BatchSize, len(refs))]
		if err := fetchBatch(ctx, g, batch, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func fetchBatch(ctx context.Context, g gh.Runner, refs []Ref, out map[Ref]Status) error {
	var q strings.Builder
	q.WriteString("query {\n")
	for i, ref := range refs {
		fmt.Fprintf(&q, "  p%d: repository(owner: %q, name: %q) { pullRequest(number: %d) { ...prFields ...prChecks%d } }\n",
			i, ref.owner(), ref.name(), ref.Number, i)
	}
	q.WriteString("}\n")
	q.WriteString(prFields)
	for i, ref := range refs {
		q.WriteString(checksFragment(i, ref.Number))
	}
	stdout, runErr := g.Run(ctx, "", "api", "graphql", "-f", "query="+q.String())
	// gh exits non-zero when one alias fails but still prints the others.
	var resp struct {
		Data map[string]*struct {
			PullRequest *prNode `json:"pullRequest"`
		} `json:"data"`
		Errors []graphQLError `json:"errors"`
	}
	if stdout == nil {
		var ghErr *gh.Error
		if errors.As(runErr, &ghErr) {
			stdout = ghErr.Stdout
		}
	}
	parseErr := json.Unmarshal(stdout, &resp)
	if runErr != nil && parseErr != nil {
		return runErr
	}
	if parseErr != nil {
		return fmt.Errorf("parse github graphql reply: %w", parseErr)
	}
	for _, e := range resp.Errors {
		if gh.IsRateLimitText(e.Message) || strings.EqualFold(e.Type, "RATE_LIMITED") {
			return fmt.Errorf("github graphql: %s: %w", e.Message, gh.ErrRateLimit)
		}
		// A PR gone from GitHub can sit beside good answers for the others;
		// any other failure, an isRequired one above all, must not read as
		// passing checks.
		if !strings.EqualFold(e.Type, "NOT_FOUND") {
			return fmt.Errorf("github graphql: %s", e.Message)
		}
	}
	for i, ref := range refs {
		entry := resp.Data[fmt.Sprintf("p%d", i)]
		if entry == nil || entry.PullRequest == nil {
			continue
		}
		if err := moreContexts(ctx, g, entry.PullRequest); err != nil {
			return err
		}
		out[ref] = entry.PullRequest.status()
	}
	return nil
}

// moreContexts reads the check contexts past the first page, so a required
// check there is not taken as never reported.
func moreContexts(ctx context.Context, g gh.Runner, n *prNode) error {
	if len(n.Commits.Nodes) == 0 || n.Commits.Nodes[0].Commit.StatusCheckRollup == nil {
		return nil
	}
	rollup := n.Commits.Nodes[0].Commit.StatusCheckRollup
	q := fmt.Sprintf(`query($id: ID!, $after: String!) {
  node(id: $id) {
    ... on StatusCheckRollup {
      contexts(first: 100, after: $after) {%s
      }
    }
  }
}`, contextsSelection(n.Number))
	for rollup.Contexts.PageInfo.HasNextPage && rollup.ID != "" && rollup.Contexts.PageInfo.EndCursor != "" {
		stdout, err := g.Run(ctx, "", "api", "graphql", "-f", "query="+q, "-f", "id="+rollup.ID, "-f", "after="+rollup.Contexts.PageInfo.EndCursor)
		if err != nil {
			return err
		}
		var resp struct {
			Data struct {
				Node struct {
					Contexts contexts `json:"contexts"`
				} `json:"node"`
			} `json:"data"`
			Errors []graphQLError `json:"errors"`
		}
		if err := json.Unmarshal(stdout, &resp); err != nil {
			return fmt.Errorf("parse github check contexts: %w", err)
		}
		for _, e := range resp.Errors {
			if gh.IsRateLimitText(e.Message) || strings.EqualFold(e.Type, "RATE_LIMITED") {
				return fmt.Errorf("github graphql: %s: %w", e.Message, gh.ErrRateLimit)
			}
			return fmt.Errorf("github graphql check contexts: %s", e.Message)
		}
		rollup.Contexts.Nodes = append(rollup.Contexts.Nodes, resp.Data.Node.Contexts.Nodes...)
		rollup.Contexts.PageInfo = resp.Data.Node.Contexts.PageInfo
	}
	return nil
}
