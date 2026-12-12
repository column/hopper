package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/testkit/fakeagent"
	"github.com/column/hopper/internal/testkit/fakegh"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// openPR is what the coder's pr skill does: commit, open the PR and say so in
// its brief.
func openPR(when string) fakeagent.Rule {
	return fakeagent.Rule{When: when, Steps: []fakeagent.Step{
		{Run: []string{"sh", "-c", `git add -A && git -c user.name=coder -c user.email=coder@example.com commit -qm "Rename x to y" &&
gh pr create --title "Rename x to y" --body "Renames x to y."`}},
		{Hopper: []string{"brief", "set", "--next", "Ship it", "--goal", "Rename x", "--status", "Renamed x to y"}},
		{Hopper: []string{"todo", "add", "Renamed x to y", "--done"}},
		{Hopper: []string{"todo", "add", "Opened the PR", "--done"}},
		{Hopper: []string{"todo", "add", "Wait for review"}},
	}}
}

// rollout is the coder taking the rollout message after its PR merged with
// a todo open: it finishes its todos and says it is done.
func rollout() fakeagent.Rule {
	return fakeagent.Rule{When: "PR #", Has: "merged, but rollout is left", Steps: []fakeagent.Step{
		{Run: []string{"sh", "-c", `for id in $(hopper todo ls | grep '^\[ \]' | grep -o 'todo_[A-Za-z0-9]*'); do hopper todo done "$id" || exit 1; done`}},
		{Hopper: []string{"done", "--summary", "Rolled out"}},
	}}
}

// prCard is a request as the task page reads it, with the fields of the PR
// cards and of daemon questions.
type prCard struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Payload struct {
		PR struct {
			Number int    `json:"number"`
			URL    string `json:"url"`
		} `json:"pr"`
		CI         string   `json:"ci"`
		Suggested  []string `json:"suggested"`
		Reviewbot  bool     `json:"reviewbot"`
		Why        string   `json:"why"`
		Head       string   `json:"head"`
		Approvals  []string `json:"approvals"`
		Comment    string   `json:"comment"`
		CloseState string   `json:"close_state"`
		Text       string   `json:"text"`
		Action     string   `json:"action"`
	} `json:"payload"`
}

type prWait struct {
	Kind string `json:"kind"`
	Key  string `json:"key"`
}

type prDetail struct {
	Task struct {
		Stage    string   `json:"stage"`
		Requests []prCard `json:"requests"`
	} `json:"task"`
	PR *struct {
		Number  int    `json:"number"`
		HeadSHA string `json:"head_sha"`
		State   string `json:"state"`
		CI      string `json:"ci"`
	} `json:"pr"`
	Waits    []prWait `json:"waits"`
	Sessions []struct {
		ID      string    `json:"id"`
		EndedAt time.Time `json:"ended_at"`
	} `json:"sessions"`
}

func (d *daemon) prDetail(task string) prDetail {
	d.t.Helper()
	var detail prDetail
	d.http("GET", "/v1/tasks/"+task, nil, &detail)
	return detail
}

// prCardOf waits for an open request of type typ on the task, carrying
// action if it is a question, and returns it.
func (d *daemon) prCardOf(task, typ, action string) prCard {
	d.t.Helper()
	var card prCard
	d.waitFor(fmt.Sprintf("a %s %s card", typ, action), func() bool {
		for _, r := range d.prDetail(task).Task.Requests {
			if r.Type == typ && r.Payload.Action == action {
				card = r
				return true
			}
		}
		return false
	})
	return card
}

// answer answers the task's card and waits for it to close.
func (d *daemon) answer(task string, card prCard, answer map[string]any) {
	d.t.Helper()
	d.http("POST", "/v1/requests/"+card.ID+"/answer", answer, nil)
	d.waitFor("the "+card.Type+" card to close", func() bool {
		return !slices.ContainsFunc(d.prDetail(task).Task.Requests, func(r prCard) bool { return r.ID == card.ID })
	})
}

func (d *daemon) hasWait(task, kind string) bool {
	return slices.ContainsFunc(d.prDetail(task).Waits, func(w prWait) bool { return w.Kind == kind })
}

func prConfig(worktrees, clone, extra string) string {
	return fmt.Sprintf(`worktrees_dir: %q
default_repo: hopper
repos:
  hopper: {path: %q, github: column/hopper, reviewbot: true}
linear: {poll: 250ms}
github: {poll: 250ms}
%s`, worktrees, clone, extra)
}

// TestTodoToMerged takes a Todo ticket in fake Linear to closed with only
// card answers, with the fake agent coding first as Claude and then as Codex.
// Ben approves the diff, the coder opens the PR, which GitHub requests
// column/core-eng on for CODEOWNERS and Ben still picks for, CI passes, Ben asks
// column-reviewbot, which defers, then asks alice, who approves; Ben merges and
// closes. Closing stops the sessions, removes the worktree and branch, posts
// Ben's comment to Linear and moves the ticket to Validation.
func TestTodoToMerged(t *testing.T) {
	parallel(t)
	for _, coder := range []fakeagent.Dialect{fakeagent.Claude, fakeagent.Codex} {
		t.Run(string(coder), func(t *testing.T) {
			todoToMerged(t, coder)
		})
	}
}

func todoToMerged(t *testing.T, coder fakeagent.Dialect) {
	linear := fakelinear.New(t)
	linear.AddIssue(fakelinear.Issue{Identifier: "ENG-1", Title: "Phase 1", State: "In Progress"})
	linear.AddIssue(fakelinear.Issue{Identifier: "ENG-2", Title: "Rename x", Parent: "ENG-1", Description: "Rename x to y."})
	origin := gitorigin.New(t)
	worktrees := filepath.Join(t.TempDir(), "worktrees")
	github := fakegh.New(t, "column/hopper")
	github.Update(func(s *fakegh.State) { s.CodeOwners = []string{"team:column/core-eng"} })
	agents := ""
	if coder == fakeagent.Codex {
		agents = "agents:\n  coder: {harness: codex}\n"
	}
	d := startDaemonWith(t, setup{
		rules:  append([]fakeagent.Rule{openPR("Use the `pr` skill for Linear issue ENG-2"), rollout()}, beforePRRules()...),
		config: prConfig(worktrees, origin.Clone, agents),
		args:   []string{"--linear-url", linear.URL()},
		env:    []string{"LINEAR_API_KEY=lin_api_fake"},
		gh:     github,
	})

	d.hopper("parent", "track", "ENG-1")
	task := d.waitForEvent("ENG-2 becomes a task", func(e event) bool {
		return e.Type == "task.created" && e.field("ticket") == "ENG-2"
	}).Task
	main := d.waitForEvent("the coder is set", func(e event) bool {
		return e.Type == "agent.set" && e.Task == task && e.field("role") == "main"
	})
	if main.field("harness") != string(coder) {
		t.Fatalf("coder = %v, want %s", main, coder)
	}
	worktree := filepath.Join(worktrees, "hopper", "ENG-2")

	before, _ := d.card(task, 1)
	d.http("POST", "/v1/requests/"+before.ID+"/answer", map[string]any{"option": 1}, nil)

	d.waitFor("the coder opens the PR and CI is awaited", func() bool {
		detail := d.prDetail(task)
		return detail.PR != nil && detail.PR.Number == 1 && detail.PR.CI == "pending" && d.hasWait(task, "ci")
	})
	pr := github.State().PRs[0]
	if pr.Head != "eng-2-rename-x" || pr.HeadSHA != origin.Head(worktree, "HEAD") || pr.State != "OPEN" {
		t.Fatalf("PR = %+v", pr)
	}

	first := d.prCardOf(task, "reviewers", "")
	if first.Payload.Why != "first" || !first.Payload.Reviewbot || first.Payload.CI != "pending" ||
		len(first.Payload.Suggested) == 0 || first.Payload.Suggested[0] != "column-reviewbot" || first.Payload.PR.URL != pr.URL() {
		t.Errorf("first reviewers card = %+v", first.Payload)
	}
	d.answer(task, first, map[string]any{"option": 1, "picks": []string{"column-reviewbot"}})
	d.waitFor("reviewbot is requested and awaited", func() bool {
		return slices.Equal(github.State().PRs[0].Requested, []string{"team:column/core-eng", "column-reviewbot"}) && d.hasWait(task, "reviewers")
	})
	github.UpdatePR(1, func(p *fakegh.PR) {
		p.Checks = []fakegh.Check{{Name: "build", Status: "COMPLETED", Conclusion: "SUCCESS"}}
		p.ReviewDecision = "REVIEW_REQUIRED"
	})
	d.waitFor("the ci wait ends once checks pass", func() bool { return !d.hasWait(task, "ci") })

	github.UpdatePR(1, func(p *fakegh.PR) {
		p.Requested = nil
		p.Reviews = append(p.Reviews, fakegh.Review{Author: "column-reviewbot", State: "COMMENTED",
			Body: "Deferring to a human: this renames a public name.", At: time.Now().UTC()})
	})
	deferred := d.prCardOf(task, "reviewers", "")
	if deferred.ID == first.ID || deferred.Payload.Why != "reviewbot_deferred" {
		t.Errorf("after the deferral, reviewers card = %s %+v", deferred.ID, deferred.Payload)
	}
	d.answer(task, deferred, map[string]any{"option": 1, "picks": []string{"alice"}})
	d.waitFor("alice is requested", func() bool {
		return slices.Equal(github.State().PRs[0].Requested, []string{"alice"})
	})

	github.UpdatePR(1, func(p *fakegh.PR) {
		p.Requested = nil
		p.Reviews = append(p.Reviews, fakegh.Review{Author: "alice", State: "APPROVED", At: time.Now().UTC()})
		p.ReviewDecision = "APPROVED"
		p.MergeState = "CLEAN"
	})
	merge := d.prCardOf(task, "merge", "")
	if merge.Payload.Head != pr.HeadSHA || !slices.Equal(merge.Payload.Approvals, []string{"alice"}) {
		t.Errorf("merge card = %+v", merge.Payload)
	}
	d.answer(task, merge, map[string]any{"option": 1})

	// "Wait for review" is still open at the merge: the task rolls out, and
	// the close card comes once the coder says it is done.
	d.waitForEvent("the task rolls out", func(e event) bool {
		return e.Type == "task.updated" && e.Task == task && e.field("stage") == "rollout"
	})
	closeCard := d.prCardOf(task, "close", "")
	if github.State().PRs[0].State != "MERGED" {
		t.Errorf("PR state = %s, want MERGED", github.State().PRs[0].State)
	}
	if !strings.Contains(closeCard.Payload.Comment, "Merged in "+pr.URL()) || !strings.Contains(closeCard.Payload.Comment, "Renamed x to y") ||
		closeCard.Payload.CloseState != "Validation" {
		t.Errorf("close card = %+v", closeCard.Payload)
	}
	comment := "Merged in " + pr.URL() + ". x is now y."
	d.http("POST", "/v1/requests/"+closeCard.ID+"/answer", map[string]any{"option": 1, "text": comment}, nil)

	d.waitFor("the task closes", func() bool { return d.prDetail(task).Task.Stage == "closed" })
	detail := d.prDetail(task)
	if len(detail.Task.Requests) != 0 || len(detail.Waits) != 0 || detail.PR == nil || detail.PR.State != "merged" {
		t.Errorf("closed task = %+v", detail)
	}
	for _, s := range detail.Sessions {
		if s.EndedAt.IsZero() {
			t.Errorf("session %s is still live after the close", s.ID)
		}
	}
	if linear.State("ENG-2") != "Validation" {
		t.Errorf("ENG-2 is %s, want Validation", linear.State("ENG-2"))
	}
	if posted := linear.Posted(); len(posted) != 1 || posted[0].Identifier != "ENG-2" || posted[0].Body != comment {
		t.Errorf("posted = %+v, want Ben's comment on ENG-2", posted)
	}
	if _, err := os.Stat(worktree); !os.IsNotExist(err) {
		t.Errorf("worktree after the close: %v", err)
	}
	if err := exec.Command("git", "-C", origin.Clone, "rev-parse", "--verify", "--quiet", "refs/heads/eng-2-rename-x").Run(); err == nil {
		t.Error("the local branch outlived the close")
	}

	var merges [][]string
	for _, call := range github.State().Calls {
		if slices.Contains(call, "--delete-branch") {
			t.Errorf("hopper ran gh %q", call)
		}
		if len(call) > 1 && call[0] == "pr" && call[1] == "merge" {
			merges = append(merges, call)
		}
	}
	if len(merges) != 1 || !slices.Contains(merges[0], "--squash") || !slices.Contains(merges[0], pr.HeadSHA) {
		t.Errorf("merges = %q, want one squash at the reviewed head", merges)
	}
	wantInOrder(t, d.events(), task, "pr.updated", "request.raised", "request.answered", "request.raised", "request.answered",
		"request.raised", "request.answered", "request.raised", "request.answered")
}

// TestPRNoneAndFailedCIGoBackToTheCoder: a coder that ends its turn without
// opening the PR is sent back once Ben says so, and a failing check is sent to
// the coder by name. Each question is asked once.
func TestPRNoneAndFailedCIGoBackToTheCoder(t *testing.T) {
	parallel(t)
	origin := gitorigin.New(t)
	worktrees := filepath.Join(t.TempDir(), "worktrees")
	brief := fakeagent.Step{Hopper: []string{"brief", "set", "--next", "Ship it", "--goal", "Rename x", "--status", "Looking at CI"}}
	rules := append([]fakeagent.Rule{
		{When: "Use the `pr` skill for e2e", Times: 1, Steps: []fakeagent.Step{brief}},
		openPR("Use the `pr` skill for e2e"),
		{When: "Use the `pr` skill for PR #", Has: "CI failed", Steps: []fakeagent.Step{brief}},
	}, beforePRRules()...)
	d := startDaemonWith(t, setup{rules: rules, config: prConfig(worktrees, origin.Clone, "")})
	task := d.queueTask("e2e: pr questions")

	before, _ := d.card(task, 1)
	d.http("POST", "/v1/requests/"+before.ID+"/answer", map[string]any{"option": 1}, nil)
	noPR := d.prCardOf(task, "question", "no_pr")
	if !strings.Contains(noPR.Payload.Text, "no open PR") {
		t.Errorf("no_pr question = %+v", noPR.Payload)
	}
	d.answer(task, noPR, map[string]any{"option": 1})
	d.waitFor("the coder opens the PR", func() bool {
		detail := d.prDetail(task)
		return detail.PR != nil && detail.PR.Number == 1
	})

	d.gh.UpdatePR(1, func(p *fakegh.PR) {
		p.Checks = []fakegh.Check{{Name: "build", Status: "COMPLETED", Conclusion: "FAILURE"}, {Name: "lint", Status: "COMPLETED", Conclusion: "SUCCESS"}}
	})
	failed := d.prCardOf(task, "question", "ci_failed")
	d.answer(task, failed, map[string]any{"option": 1})
	d.waitFor("the coder is sent the failing check", func() bool {
		prompts := d.coderPrompts(task)
		return len(prompts) > 0 && strings.HasPrefix(prompts[len(prompts)-1], "Use the `pr` skill for PR #1 (https://github.com/column/hopper/pull/1). CI failed:\n- build: ")
	})
	d.waitForEvent("the coder's CI turn ends", func(e event) bool {
		return e.Task == task && e.Type == "session.turn_ended" && e.field("harness") == "claude" && e.field("turn") == "5"
	})

	time.Sleep(time.Second)
	events := d.events()
	var questions []string
	for _, e := range events {
		if e.Task == task && e.Type == "request.raised" {
			questions = append(questions, e.Detail)
		}
	}
	if len(questions) != 4 {
		t.Errorf("requests raised = %q, want the diff card, no_pr, reviewers and ci_failed once each", questions)
	}
	prompts := d.coderPrompts(task)
	if !slices.ContainsFunc(prompts, func(p string) bool {
		return p == "Use the `pr` skill for e2e: pr questions. Follow that skill exactly. The branch has no open pull request."
	}) {
		t.Errorf("the coder was sent %q", prompts)
	}
	var calls []string
	for _, c := range d.gh.State().Calls {
		data, _ := json.Marshal(c)
		calls = append(calls, string(data))
	}
	if n := strings.Count(strings.Join(calls, "\n"), `["pr","create"`); n != 1 {
		t.Errorf("%d pr creates in %s", n, calls)
	}
}
