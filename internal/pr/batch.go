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
  mergeCommit { oid }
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
      asCodeOwner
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
      author { login __typename }
      commit { oid }
      comments(first: 50) {
        totalCount
        nodes {
          databaseId
          url
          body
          path
          createdAt
          author { login __typename }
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
      author { login __typename }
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
	Path    []any  `json:"path"`
}

func (e graphQLError) rateLimited() bool {
	return gh.IsRateLimitText(e.Message) || strings.EqualFold(e.Type, "RATE_LIMITED")
}

// alias is the PR alias ("p3") the error's path starts at, as its index, and
// whether the path goes through field.
func (e graphQLError) alias(field string) (int, bool, bool) {
	if len(e.Path) == 0 {
		return 0, false, false
	}
	first, _ := e.Path[0].(string)
	i, err := strconv.Atoi(strings.TrimPrefix(first, "p"))
	if !strings.HasPrefix(first, "p") || err != nil {
		return 0, false, false
	}
	through := slices.ContainsFunc(e.Path[1:], func(p any) bool { s, _ := p.(string); return s == field })
	return i, through, true
}

// forbidden is GitHub refusing the token a part of the reply; the rest of
// the reply stands.
func (e graphQLError) forbidden() bool { return strings.EqualFold(e.Type, "FORBIDDEN") }

type contexts struct {
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []rollupItem `json:"nodes"`
}

// rollupItem is the union of the CheckRun and StatusContext fields read.
type rollupItem struct {
	DatabaseID int64       `json:"databaseId"`
	Name       string      `json:"name"`
	Context    string      `json:"context"`
	Status     string      `json:"status"`
	Conclusion string      `json:"conclusion"`
	State      string      `json:"state"`
	DetailsURL string      `json:"detailsUrl"`
	TargetURL  string      `json:"targetUrl"`
	Required   bool        `json:"isRequired"`
	CheckSuite *checkSuite `json:"checkSuite"`
}

type checkSuite struct {
	App *struct {
		Slug string `json:"slug"`
	} `json:"app"`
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
	Commit *struct {
		OID string `json:"oid"`
	} `json:"commit"`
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

// bot is whether a GitHub App wrote it, such as github-actions or Codex.
func (c commentNode) bot() bool {
	return c.Author != nil && c.Author.Typename == "Bot"
}

type login struct {
	Login    string `json:"login"`
	Typename string `json:"__typename"`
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
	MergeCommit    *struct {
		OID string `json:"oid"`
	} `json:"mergeCommit"`
	BaseRef *struct {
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
			AsCodeOwner       bool `json:"asCodeOwner"`
			RequestedReviewer *struct {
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
	if n.MergeCommit != nil && st.State == Merged {
		st.MergeSHA = n.MergeCommit.OID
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
		if rr.RequestedReviewer == nil {
			// GitHub hides a team from a token without the org's Members
			// permission, but the request stands.
			if !seen[UnreadableTeam] {
				seen[UnreadableTeam] = true
				st.Requested = append(st.Requested, UnreadableTeam)
			}
			if rr.AsCodeOwner && !slices.Contains(st.CodeOwners, UnreadableTeam) {
				st.CodeOwners = append(st.CodeOwners, UnreadableTeam)
			}
			continue
		}
		who := rr.RequestedReviewer.Login
		if who == "" {
			who = rr.RequestedReviewer.CombinedSlug
		}
		if who != "" && !seen[who] {
			seen[who] = true
			st.Requested = append(st.Requested, who)
			if rr.AsCodeOwner {
				st.CodeOwners = append(st.CodeOwners, who)
			}
		}
	}
	for _, r := range n.Reviews.Nodes {
		if r.author() == "" {
			continue
		}
		rv := Review{Author: r.author(), State: r.State, Body: r.Body, At: r.SubmittedAt}
		if r.Commit != nil {
			rv.Commit = r.Commit.OID
		}
		st.Reviews = append(st.Reviews, rv)
	}
	st.Comments = n.comments(st.Author)
	return st
}

// comments are the PR's conversation comments, the bodies of its reviews and
// its review threads' comments, by anyone but the PR's author, oldest first.
// The author is the agent, answering.
func (n *prNode) comments(author string) []Comment {
	var out []Comment
	// app is whether a GitHub App wrote it: triage drops an app's comment
	// unless it points at code.
	add := func(kind string, c commentNode, at time.Time, app bool) {
		who := c.author()
		if who == "" || who == author || strings.TrimSpace(c.Body) == "" || c.DatabaseID == 0 {
			return
		}
		cm, ok := triage(Comment{ID: kind + ":" + strconv.FormatInt(c.DatabaseID, 10), Author: who, Body: c.Body, URL: c.URL, Path: c.Path, At: at,
			Quiet: kind == "review" && c.State == "APPROVED", bot: app})
		if ok {
			out = append(out, cm)
		}
	}
	for _, c := range n.Comments.Nodes {
		add("comment", c, c.CreatedAt, c.bot())
	}
	for _, r := range n.Reviews.Nodes {
		for _, c := range r.Comments.Nodes {
			add("review_comment", c, c.CreatedAt, c.bot())
		}
		// A deferral is reviewbot handing the PR to a person, which the
		// reviewers card already shows.
		if strings.EqualFold(r.author(), ReviewbotLogin) && deferred(Review{State: r.State, Body: r.Body}) {
			continue
		}
		review := r.commentNode
		if codexReceipt(review.Body) {
			review.Body = ""
		}
		more := r.Comments.TotalCount - len(r.Comments.Nodes)
		if more > 0 {
			tail := "1 more line comment"
			if more > 1 {
				tail = fmt.Sprintf("%d more line comments", more)
			}
			review.Body = strings.TrimSpace(review.Body + "\n\n(" + tail + " in this review on GitHub)")
		}
		add("review", review, r.SubmittedAt, r.bot() && more == 0)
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
// has is left out of the result; one GitHub failed to read is in failed. A
// part GitHub refused the token is left unknown and listed in the status's
// Unreadable; check runs are then read from GitHub Actions. A rate limit is
// gh.ErrRateLimit.
func Fetch(ctx context.Context, g gh.Runner, refs []Ref) (statuses map[Ref]Status, failed map[Ref]error, err error) {
	statuses, failed = make(map[Ref]Status, len(refs)), map[Ref]error{}
	for start := 0; start < len(refs); start += BatchSize {
		batch := refs[start:min(start+BatchSize, len(refs))]
		if err := fetchBatch(ctx, g, batch, statuses, failed); err != nil {
			return nil, nil, err
		}
	}
	return statuses, failed, nil
}

// refused is what GitHub refused one PR's reply.
type refused struct {
	checks, teams string
}

func fetchBatch(ctx context.Context, g gh.Runner, refs []Ref, out map[Ref]Status, failed map[Ref]error) error {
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
	refusals := map[int]*refused{}
	broken := map[int]string{}
	for _, e := range resp.Errors {
		if e.rateLimited() {
			return fmt.Errorf("github graphql: %s: %w", e.Message, gh.ErrRateLimit)
		}
		// A PR gone from GitHub can sit beside good answers for the others.
		if strings.EqualFold(e.Type, "NOT_FOUND") {
			continue
		}
		i, checks, ok := e.alias("statusCheckRollup")
		if !ok || i < 0 || i >= len(refs) {
			return fmt.Errorf("github graphql: %s", e.Message)
		}
		_, teams, _ := e.alias("reviewRequests")
		r := refusals[i]
		if r == nil {
			r = &refused{}
			refusals[i] = r
		}
		switch {
		case e.forbidden() && checks:
			r.checks = e.Message
		case e.forbidden() && teams:
			r.teams = e.Message
		default:
			// Any other failure, an isRequired one above all, must not read
			// as passing checks: the PR is not read this time.
			broken[i] = e.Message
		}
	}
	for i, ref := range refs {
		if msg, ok := broken[i]; ok {
			failed[ref] = fmt.Errorf("github graphql: %s", msg)
			continue
		}
		entry := resp.Data[fmt.Sprintf("p%d", i)]
		if entry == nil || entry.PullRequest == nil {
			continue
		}
		n := entry.PullRequest
		r := refusals[i]
		if r == nil || r.checks == "" {
			if err := moreContexts(ctx, g, n); err != nil {
				return err
			}
		}
		st := n.status()
		if r != nil && r.teams != "" {
			st.Unreadable = append(st.Unreadable, Unreadable{Part: PartTeams, Grant: "Organization permissions: Members (read)", Err: r.teams})
		}
		if r != nil && r.checks != "" {
			if err := checksFromActions(ctx, g, ref, n, &st); err != nil {
				if errors.Is(err, gh.ErrRateLimit) {
					return err
				}
				st.CI, st.Failing = CIUnknown, nil
				st.Unreadable = append(st.Unreadable, Unreadable{Part: PartChecks,
					Grant: "Repository permissions: Actions (read); fine-grained tokens cannot read check runs, so hopper reads CI from Actions",
					Err:   err.Error()})
			}
		}
		out[ref] = st
	}
	return nil
}

// checksFromActions reads CI from the GitHub Actions jobs at the PR's head,
// for a token GitHub will not show check runs: each job stands for the check
// run of its name. Status contexts come from the rollup as before. With no
// required checks known, every job counts.
func checksFromActions(ctx context.Context, g gh.Runner, ref Ref, n *prNode, st *Status) error {
	if len(n.Commits.Nodes) == 0 || n.HeadRefOid == "" {
		return nil
	}
	commit := n.Commits.Nodes[0].Commit
	if commit.OID != n.HeadRefOid {
		return nil
	}
	jobs, err := actionsJobs(ctx, g, ref.Repo, n.HeadRefOid)
	if err != nil {
		return err
	}
	required := n.requiredContexts()
	var items []rollupItem
	if commit.StatusCheckRollup != nil {
		for _, it := range commit.StatusCheckRollup.Contexts.Nodes {
			if it.Context != "" {
				items = append(items, it)
			}
		}
	}
	for _, j := range jobs {
		j.Required = len(required) == 0 || slices.Contains(required, j.Name)
		items = append(items, j)
	}
	st.CI, st.Failing = summarize(items, required, commit.OID)
	// A required check another app posts, such as Depot's, has no Actions
	// job: hopper can't tell it running from done, so CI is unknown unless
	// a check it can see has already failed.
	var unseen []string
	for _, c := range required {
		if !slices.ContainsFunc(items, func(it rollupItem) bool { return it.Name == c || it.Context == c }) {
			unseen = append(unseen, c)
		}
	}
	switch {
	case len(unseen) == 0:
		return nil
	case len(st.Failing) > 0:
		st.CI = CIFailing
		return nil
	}
	return fmt.Errorf("%d required checks are neither Actions jobs nor statuses: %s", len(unseen), strings.Join(unseen, ", "))
}

// actionsJobs are the latest attempt of each Actions job run at head, one
// per job name, the newest kept.
func actionsJobs(ctx context.Context, g gh.Runner, repo, head string) ([]rollupItem, error) {
	runs, err := restPages[struct {
		ID int64 `json:"id"`
	}](ctx, g, fmt.Sprintf("repos/%s/actions/runs?head_sha=%s", repo, head), "workflow_runs")
	if err != nil {
		return nil, fmt.Errorf("read the Actions runs at %.7s: %w", head, err)
	}
	newest := map[string]rollupItem{}
	for _, run := range runs {
		jobs, err := restPages[struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			HTMLURL    string `json:"html_url"`
		}](ctx, g, fmt.Sprintf("repos/%s/actions/runs/%d/jobs?filter=latest", repo, run.ID), "jobs")
		if err != nil {
			return nil, fmt.Errorf("read the jobs of Actions run %d: %w", run.ID, err)
		}
		for _, j := range jobs {
			if cur, ok := newest[j.Name]; ok && cur.DatabaseID > j.ID {
				continue
			}
			it := rollupItem{DatabaseID: j.ID, Name: j.Name, Status: strings.ToUpper(j.Status), Conclusion: strings.ToUpper(j.Conclusion),
				DetailsURL: j.HTMLURL, CheckSuite: &checkSuite{}}
			it.CheckSuite.App = &struct {
				Slug string `json:"slug"`
			}{Slug: "github-actions"}
			newest[j.Name] = it
		}
	}
	out := make([]rollupItem, 0, len(newest))
	for _, it := range newest {
		out = append(out, it)
	}
	slices.SortFunc(out, func(a, b rollupItem) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// restMaxPages bounds a paged REST read; a list longer than this many pages
// of 100 is an error, so CI is unknown rather than read from part of it.
const restMaxPages = 20

// restPages reads every page of a GitHub REST list: the items under field
// of each page, until total_count of them are read.
func restPages[T any](ctx context.Context, g gh.Runner, path, field string) ([]T, error) {
	var all []T
	for page := 1; page <= restMaxPages; page++ {
		var body map[string]json.RawMessage
		if err := ghJSON(ctx, g, &body, "api", fmt.Sprintf("%s&per_page=100&page=%d", path, page)); err != nil {
			return nil, err
		}
		var total int
		var items []T
		if err := json.Unmarshal(body["total_count"], &total); err != nil {
			return nil, fmt.Errorf("parse total_count of %s: %w", path, err)
		}
		if err := json.Unmarshal(body[field], &items); err != nil {
			return nil, fmt.Errorf("parse %s of %s: %w", field, path, err)
		}
		all = append(all, items...)
		if len(items) == 0 || len(all) >= total {
			return all, nil
		}
	}
	return nil, fmt.Errorf("%s has more than %d pages", path, restMaxPages)
}

func ghJSON(ctx context.Context, g gh.Runner, v any, args ...string) error {
	out, err := g.Run(ctx, "", args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("parse gh %s: %w", strings.Join(args[:min(2, len(args))], " "), err)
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
			if e.rateLimited() {
				return fmt.Errorf("github graphql: %s: %w", e.Message, gh.ErrRateLimit)
			}
			return fmt.Errorf("github graphql check contexts: %s", e.Message)
		}
		rollup.Contexts.Nodes = append(rollup.Contexts.Nodes, resp.Data.Node.Contexts.Nodes...)
		rollup.Contexts.PageInfo = resp.Data.Node.Contexts.PageInfo
	}
	return nil
}
