// Package pr is what hopper knows how to do with a pull request: find a
// task's by its branch, read many at once, request reviewers, merge, and
// decide from GitHub's own answers what comes next (Next). Ported from
// tape's internal/pr, without its task type.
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

// ErrNoPR is a branch with no pull request.
var ErrNoPR = errors.New("no pull request for the branch")

type State string

const (
	Open   State = "open"
	Merged State = "merged"
	Closed State = "closed"
)

// CI is what a PR's required checks say, all together.
type CI string

const (
	CINone    CI = "none"
	CIPending CI = "pending"
	CIPassing CI = "passing"
	CIFailing CI = "failing"
	// CIUnknown is required checks hopper could not read: never passing.
	CIUnknown CI = "unknown"
)

// Mergeable is GitHub's mergeable field, simplified.
type Mergeable string

const (
	MergeableUnknown  Mergeable = "unknown"
	MergeableClean    Mergeable = "clean"
	MergeableConflict Mergeable = "conflict"
)

// Ref is a PR by its repo ("owner/name") and number.
type Ref struct {
	Repo   string
	Number int
}

func (r Ref) String() string { return fmt.Sprintf("%s#%d", r.Repo, r.Number) }

func (r Ref) owner() string { o, _, _ := strings.Cut(r.Repo, "/"); return o }

func (r Ref) name() string { _, n, _ := strings.Cut(r.Repo, "/"); return n }

// ParseURL reads a Ref from https://github.com/<owner>/<repo>/pull/<n>.
func ParseURL(url string) (Ref, bool) {
	parts := strings.Split(strings.TrimPrefix(url, "https://github.com/"), "/")
	if len(parts) < 4 || parts[2] != "pull" || parts[0] == "" || parts[1] == "" {
		return Ref{}, false
	}
	n, err := strconv.Atoi(parts[3])
	if err != nil || n <= 0 {
		return Ref{}, false
	}
	return Ref{Repo: parts[0] + "/" + parts[1], Number: n}, true
}

// Status is one PR as GitHub has it now. MergeState and ReviewDecision are
// GitHub's mergeStateStatus and reviewDecision, as GitHub spells them.
type Status struct {
	Number         int       `json:"number"`
	URL            string    `json:"url"`
	Title          string    `json:"title"`
	Author         string    `json:"author"`
	State          State     `json:"state"`
	HeadSHA        string    `json:"head_sha"`
	MergeState     string    `json:"merge_state"`
	ReviewDecision string    `json:"review_decision"`
	Mergeable      Mergeable `json:"mergeable"`
	CI             CI        `json:"ci"`
	Failing        []Check   `json:"failing,omitempty"`
	// Requested are the users and teams asked for a review who have not
	// given one since.
	Requested []string `json:"requested,omitempty"`
	// CodeOwners are those of Requested that GitHub asked on its own, for
	// CODEOWNERS, when the PR opened. Nobody picked them.
	CodeOwners []string  `json:"code_owners,omitempty"`
	Reviews    []Review  `json:"reviews,omitempty"`
	MergedAt   time.Time `json:"merged_at,omitzero"`
	// MergeSHA is a merged PR's merge commit.
	MergeSHA string `json:"merge_sha,omitempty"`
	// Comments are what people and bots other than the PR's author wrote on
	// it, oldest first.
	Comments []Comment `json:"comments,omitempty"`
	// Unreadable are the parts GitHub would not show hopper's token. Each is
	// unknown, never taken as fine.
	Unreadable []Unreadable `json:"unreadable,omitempty"`
}

// Unreadable is a part of a PR GitHub refused to show, with the permission
// that would show it and what GitHub said.
type Unreadable struct {
	Part  string `json:"part"`
	Grant string `json:"grant"`
	Err   string `json:"err"`
}

// Unreadable parts.
const (
	PartChecks = "check runs"
	PartTeams  = "requested teams"
)

// UnreadableTeam stands for a team asked to review that the token cannot see.
const UnreadableTeam = "a team (hopper can't read which)"

// Check is one failing required check. ID names this run of it, so a rerun
// that fails again is a new ID. App is the GitHub app that ran it.
type Check struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
	App  string `json:"app,omitempty"`
}

// Comment is a PR conversation comment, a review's body or a review
// comment on a line. ID is unique on GitHub, prefixed by which it is. Bots'
// chatter is left out (see triage).
type Comment struct {
	ID     string    `json:"id"`
	Author string    `json:"author"`
	Body   string    `json:"body"`
	URL    string    `json:"url,omitempty"`
	Path   string    `json:"path,omitempty"`
	At     time.Time `json:"at"`
	// Quiet is a comment Ben sees as a note that asks nothing of him, such
	// as a bot's review that found nothing.
	Quiet bool `json:"quiet,omitempty"`
	// bot is a comment a GitHub App wrote.
	bot bool
}

// Review is a submitted review: APPROVED, CHANGES_REQUESTED, COMMENTED or
// DISMISSED.
type Review struct {
	Author string `json:"author"`
	State  string `json:"state"`
	Body   string `json:"body,omitempty"`
	// Commit is the head the review was given on.
	Commit string    `json:"commit,omitempty"`
	At     time.Time `json:"at"`
}

// Approvals are the logins whose last review, comments aside, approves.
func (s Status) Approvals() []string {
	var out []string
	for author, r := range latestReviews(s.Reviews, true) {
		if r.State == "APPROVED" {
			out = append(out, author)
		}
	}
	slices.Sort(out)
	return out
}

// Verdicts are the reviewers, the PR's author aside, whose last review,
// comments aside, approves or requests changes, by login.
func (s Status) Verdicts() []Review {
	var out []Review
	for author, r := range latestReviews(s.Reviews, true) {
		if author != s.Author && (r.State == "APPROVED" || r.State == "CHANGES_REQUESTED") {
			out = append(out, Review{Author: author, State: r.State})
		}
	}
	slices.SortFunc(out, func(a, b Review) int { return strings.Compare(a.Author, b.Author) })
	return out
}

// latestReviews is each author's last review. Without comments, a review
// that only comments is passed over, as GitHub does when it counts approvals.
func latestReviews(reviews []Review, withoutComments bool) map[string]Review {
	latest := map[string]Review{}
	for _, r := range reviews {
		if withoutComments && r.State == "COMMENTED" {
			continue
		}
		if prev, ok := latest[r.Author]; ok && r.At.Before(prev.At) {
			continue
		}
		latest[r.Author] = r
	}
	return latest
}

// Found is the PR a branch has: the open one, else the last one merged,
// else the last one closed.
type Found struct {
	Number int
	URL    string
	State  State
}

// Find looks up the branch's PR in repo ("owner/name").
func Find(ctx context.Context, g gh.Runner, repo, branch string) (Found, error) {
	out, err := g.Run(ctx, "", "pr", "list", "--repo", repo, "--head", branch, "--state", "all",
		"--json", "number,url,state", "--limit", "20")
	if err != nil {
		return Found{}, err
	}
	var prs []struct {
		Number int    `json:"number"`
		URL    string `json:"url"`
		State  string `json:"state"`
	}
	if err := json.Unmarshal(out, &prs); err != nil {
		return Found{}, fmt.Errorf("parse gh pr list: %w", err)
	}
	best := -1
	rank := map[State]int{Open: 3, Merged: 2, Closed: 1}
	for i, p := range prs {
		if best < 0 || rank[stateOf(p.State)] > rank[stateOf(prs[best].State)] ||
			(rank[stateOf(p.State)] == rank[stateOf(prs[best].State)] && p.Number > prs[best].Number) {
			best = i
		}
	}
	if best < 0 {
		return Found{}, ErrNoPR
	}
	p := prs[best]
	return Found{Number: p.Number, URL: p.URL, State: stateOf(p.State)}, nil
}

func stateOf(s string) State {
	switch strings.ToUpper(s) {
	case "MERGED":
		return Merged
	case "CLOSED":
		return Closed
	}
	return Open
}

// filesPerPage is GitHub's largest page of a PR's files.
const filesPerPage = 100

// Files are the paths PR number of repo ("owner/name") changes, as GitHub
// has them: its whole diff, whatever branch or fork it came from. GitHub
// lists at most 3000.
func Files(ctx context.Context, g gh.Runner, repo string, number int) ([]string, error) {
	var files []string
	for page := 1; ; page++ {
		path := fmt.Sprintf("repos/%s/pulls/%d/files?per_page=%d&page=%d", repo, number, filesPerPage, page)
		out, err := g.Run(ctx, "", "api", path)
		if err != nil {
			return nil, err
		}
		var batch []struct {
			Filename         string `json:"filename"`
			PreviousFilename string `json:"previous_filename"`
		}
		if err := json.Unmarshal(out, &batch); err != nil {
			return nil, fmt.Errorf("parse the files of %s#%d: %w", repo, number, err)
		}
		for _, f := range batch {
			files = append(files, f.Filename)
			if f.PreviousFilename != "" {
				files = append(files, f.PreviousFilename)
			}
		}
		if len(batch) < filesPerPage {
			return files, nil
		}
	}
}

// RequestReviewers asks logins (users, or org/team) to review the PR at url.
func RequestReviewers(ctx context.Context, g gh.Runner, url string, logins []string) error {
	if len(logins) == 0 {
		return errors.New("no reviewers to request")
	}
	_, err := g.Run(ctx, "", "pr", "edit", url, "--add-reviewer", strings.Join(logins, ","))
	return err
}

// Merge squash-merges the PR at url, and with head set only if the PR's head
// is still that commit, so what merges is what Ben was shown. It never
// passes --delete-branch: gh would then check out the base branch locally,
// which fails in a worktree when another worktree has it.
func Merge(ctx context.Context, g gh.Runner, url, head string) error {
	args := []string{"pr", "merge", url, "--squash"}
	if head != "" {
		args = append(args, "--match-head-commit", head)
	}
	_, err := g.Run(ctx, "", args...)
	return err
}
