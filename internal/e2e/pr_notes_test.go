package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/testkit/fakeagent"
	"github.com/column/hopper/internal/testkit/fakegh"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

type noteView struct {
	Source     string `json:"source"`
	ExternalID string `json:"external_id"`
	Author     string `json:"author"`
	State      string `json:"state"`
}

type questionView struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Payload struct {
		Text    string   `json:"text"`
		Options []string `json:"options"`
		Context string   `json:"context"`
		Action  string   `json:"action"`
		Notes   []string `json:"notes"`
	} `json:"payload"`
}

type notesDetail struct {
	Task struct {
		Requests []questionView `json:"requests"`
	} `json:"task"`
	Notes []noteView `json:"notes"`
}

func (d *daemon) notesDetail(task string) notesDetail {
	d.t.Helper()
	var detail notesDetail
	d.http("GET", "/v1/tasks/"+task, nil, &detail)
	return detail
}

// notes are the task's notes from source as "external_id state".
func (d *daemon) notes(task, source string) []string {
	var out []string
	for _, n := range d.notesDetail(task).Notes {
		if n.Source == source {
			out = append(out, n.ExternalID+" "+n.State)
		}
	}
	slices.Sort(out)
	return out
}

func (d *daemon) questions(task, action string) []questionView {
	var out []questionView
	for _, r := range d.notesDetail(task).Task.Requests {
		if r.Type == "question" && r.Payload.Action == action {
			out = append(out, r)
		}
	}
	return out
}

// openPRTask runs a task through the diff card to an open PR #1 and waits for
// the coder's turn to end.
func openPRTask(t *testing.T, extra ...fakeagent.Rule) (*daemon, string) {
	t.Helper()
	origin := gitorigin.New(t)
	worktrees := filepath.Join(t.TempDir(), "worktrees")
	rules := append(append([]fakeagent.Rule{openPR("Use the `pr` skill for e2e")}, extra...), beforePRRules()...)
	d := startDaemonWith(t, setup{rules: rules, config: prConfig(worktrees, origin.Clone, "")})
	task := d.queueTask("e2e: pr notes")
	before, _ := d.card(task, 1)
	d.http("POST", "/v1/requests/"+before.ID+"/answer", map[string]any{"option": 1}, nil)
	d.waitFor("the coder opens the PR", func() bool {
		detail := d.prDetail(task)
		return detail.PR != nil && detail.PR.Number == 1
	})
	return d, task
}

// TestPRNotes: comments on the PR, from people and bots, become notes on one
// pr_comments question, and a later comment joins it. Linear's linkback is
// dropped, and Codex's review with no findings is an info note on no card.
// Sending them queues one message listing every comment. Failing checks become notes on a
// ci_failed question that offers a rerun on the laptop when it can do one,
// and the rerun is a run for the laptop with the exact gh and depot argument
// lists.
func TestPRNotes(t *testing.T) {
	parallel(t)
	brief := fakeagent.Step{Hopper: []string{"brief", "set", "--goal", "Rename x", "--status", "Answered", "--next", "Wait"}}
	d, task := openPRTask(t, fakeagent.Rule{When: "Use the `pr` skill for PR #", Has: "Ben sent you", Steps: []fakeagent.Step{brief}})

	at := time.Now().UTC()
	d.gh.UpdatePR(1, func(p *fakegh.PR) {
		p.Comments = []fakegh.Comment{
			{ID: 601, Author: "alice", Body: "Can this reuse the cursor?", At: at},
			{ID: 602, Author: "hopper-box", Body: "The author's own comment is not a note.", At: at},
			{ID: 604, Author: "linear-code", Body: "<!-- linear-linkback -->\n<details><summary>ENG-1</summary></details>", At: at},
			{ID: 605, Author: "chatgpt-codex-connector", At: at, Body: "<!-- codex-pull-request-review-summary -->\n<!-- codex-review-state:v1 " +
				`{"code_review":{"has_any_findings":false,"status":"completed"},"security_review":{"has_any_findings":null,"status":null}}` + " -->"},
		}
		p.Reviews = append(p.Reviews, fakegh.Review{ID: 501, Author: "dependabot[bot]", State: "COMMENTED", At: at.Add(time.Second),
			Comments: []fakegh.Comment{{ID: 701, Author: "dependabot[bot]", Body: "Off by one here.", Path: "internal/pr/next.go", At: at.Add(time.Second)}}})
	})
	d.waitFor("two pr_comments notes, and Codex's clean review as info", func() bool {
		return slices.Equal(d.notes(task, "pr_comments"), []string{"comment:601 new", "comment:605 info", "review_comment:701 new"})
	})

	d.gh.UpdatePR(1, func(p *fakegh.PR) {
		p.Comments = append(p.Comments,
			fakegh.Comment{ID: 603, Author: "carol", Body: "And rename the test.", At: at.Add(2 * time.Second)},
			fakegh.Comment{ID: 606, Author: "github-actions", Body: "📖 [Storybook](https://example.github.io/)", At: at.Add(2 * time.Second)})
	})
	d.waitFor("the third comment is a note, and the app's preview link is not", func() bool {
		return slices.Equal(d.notes(task, "pr_comments"), []string{"comment:601 new", "comment:603 new", "comment:605 info", "review_comment:701 new"})
	})
	if qs := d.questions(task, "pr_comments"); len(qs) != 0 {
		t.Errorf("PR comments raised %+v", qs)
	}
	var settled struct {
		Settled int `json:"settled"`
	}
	d.http("POST", "/v1/tasks/"+task+"/pr-comments", map[string]any{"send": true}, &settled)
	if settled.Settled != 3 {
		t.Errorf("settled = %d, want 3", settled.Settled)
	}
	d.waitFor("the coder is sent the comments", func() bool {
		prompts := d.coderPrompts(task)
		return len(prompts) > 0 && strings.HasPrefix(prompts[len(prompts)-1], "Use the `pr` skill for PR #1 (https://github.com/column/hopper/pull/1). Ben sent you 3 comments on it:")
	})
	prompts := d.coderPrompts(task)
	sent := prompts[len(prompts)-1]
	for _, body := range []string{"Can this reuse the cursor?", "Off by one here.", "And rename the test."} {
		if !strings.Contains(sent, body) {
			t.Errorf("the message misses %q:\n%s", body, sent)
		}
	}
	if got := d.notes(task, "pr_comments"); !slices.Equal(got, []string{"comment:601 sent", "comment:603 sent", "comment:605 info", "review_comment:701 sent"}) {
		t.Errorf("pr_comments notes = %v", got)
	}

	d.gh.UpdatePR(1, func(p *fakegh.PR) {
		p.Checks = []fakegh.Check{
			{ID: 901, Name: "test", Status: "COMPLETED", Conclusion: "FAILURE", App: "github-actions",
				URL: "https://github.com/column/hopper/actions/runs/55/job/1"},
			{ID: 902, Name: "Golang / shard 3", Status: "COMPLETED", Conclusion: "FAILURE", App: "depot-code-access",
				URL: "https://depot.dev/orgs/zplb3wf156/workflows/k1d8btm9gw?job=j3"},
			{ID: 903, Name: "lint", Status: "COMPLETED", Conclusion: "SUCCESS", App: "github-actions"},
		}
	})
	failed := d.prCardOf(task, "question", "ci_failed")
	q := d.questions(task, "ci_failed")[0]
	if !slices.Equal(q.Payload.Options, []string{"Send the failing checks to the coder", "Leave it", "Rerun them on the laptop"}) ||
		q.Payload.Context != "Failing: test, Golang / shard 3." {
		t.Errorf("ci_failed question = %+v", q.Payload)
	}
	if got := d.notes(task, "ci_failed"); !slices.Equal(got, []string{"check:901 new", "check:902 new"}) {
		t.Errorf("ci_failed notes = %v", got)
	}
	d.answer(task, failed, map[string]any{"option": 3})

	var runs []struct {
		TaskID    string `json:"task_id"`
		SessionID string `json:"session_id"`
		Run       struct {
			Site    string `json:"site"`
			Summary string `json:"summary"`
		} `json:"run"`
		Steps []struct {
			Site string   `json:"site"`
			Tool string   `json:"tool"`
			Argv []string `json:"argv"`
		} `json:"steps"`
	}
	d.waitFor("the rerun is raised", func() bool {
		d.http("GET", "/v1/runs/unfinished", nil, &runs)
		return len(runs) == 1
	})
	r := runs[0]
	if r.TaskID != task || r.SessionID != "" || r.Run.Site != "laptop" || !strings.HasPrefix(r.Run.Summary, "Rerun the failed checks on PR #1. CI failed at ") {
		t.Errorf("run = %+v", r)
	}
	var argvs []string
	for _, st := range r.Steps {
		if st.Site != "laptop" {
			t.Errorf("step %+v is not on the laptop", st)
		}
		argvs = append(argvs, strings.Join(st.Argv, " "))
	}
	want := []string{
		"gh run rerun 55 --failed --repo column/hopper",
		"depot ci workflow show k1d8btm9gw --output json --org zplb3wf156",
		"depot ci retry {{run_1}} --failed --workflow k1d8btm9gw --org zplb3wf156",
	}
	if !slices.Equal(argvs, want) {
		t.Errorf("steps =\n%s\nwant\n%s", strings.Join(argvs, "\n"), strings.Join(want, "\n"))
	}
	if got := d.notes(task, "ci_failed"); !slices.Equal(got, []string{"check:901 rerun", "check:902 rerun"}) {
		t.Errorf("ci_failed notes after the rerun = %v", got)
	}

	file := filepath.Join(t.TempDir(), "rerun.yaml")
	if err := os.WriteFile(file, []byte(`site: laptop
summary: Rerun the failed checks
steps:
  - {title: Rerun the Actions run, tool: gh, target: {repo: column/hopper}, args: [run, rerun, "55", --failed]}
  - {title: Rerun the Depot jobs, tool: depot, target: {org: zplb3wf156}, args: [ci, retry, kc6x4dhxrn, --failed, --workflow, k1d8btm9gw]}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	out := d.hopper("run", "--dry-run", "-f", file)
	for _, argv := range []string{
		`["gh", "run", "rerun", "55", "--failed", "--repo", "column/hopper"]`,
		`["depot", "ci", "retry", "kc6x4dhxrn", "--failed", "--workflow", "k1d8btm9gw", "--org", "zplb3wf156"]`,
	} {
		if !strings.Contains(out, argv) {
			t.Errorf("hopper run --dry-run misses %s:\n%s", argv, out)
		}
	}
}

// TestRebaseOnce: with the coder idle and its branch as the PR has it, a PR
// in conflict sends the coder one rebase message. The coder does not push, so
// the PR is still in conflict at the head the rebase was sent for, and hopper
// asks Ben rather than sending it again.
func TestRebaseOnce(t *testing.T) {
	parallel(t)
	brief := fakeagent.Step{Hopper: []string{"brief", "set", "--goal", "Rename x", "--status", "Rebase needs a decision", "--next", "Ask Ben"}}
	d, task := openPRTask(t, fakeagent.Rule{When: "Use the `pr` skill for PR #1. It now has merge conflicts", Steps: []fakeagent.Step{brief}})

	d.gh.UpdatePR(1, func(p *fakegh.PR) { p.Mergeable, p.MergeState = "CONFLICTING", "DIRTY" })
	d.waitFor("the coder is sent the rebase", func() bool {
		return slices.ContainsFunc(d.coderPrompts(task), func(p string) bool {
			return strings.HasPrefix(p, "Use the `pr` skill for PR #1. It now has merge conflicts with its base branch.")
		})
	})
	conflict := d.prCardOf(task, "question", "conflict")
	if conflict.Payload.Text != "PR #1 is still in conflict after the coder was sent to rebase it." {
		t.Errorf("conflict question = %+v", conflict.Payload)
	}

	time.Sleep(time.Second)
	rebases := 0
	for _, p := range d.coderPrompts(task) {
		if strings.HasPrefix(p, "Use the `pr` skill for PR #1. It now has merge conflicts") {
			rebases++
		}
	}
	if rebases != 1 {
		t.Errorf("the coder was sent %d rebase messages, want 1", rebases)
	}
	var sent []event
	for _, e := range d.events() {
		if e.Task == task && e.Type == "pr.rebase_sent" {
			sent = append(sent, e)
		}
	}
	if len(sent) != 1 {
		t.Errorf("pr.rebase_sent events = %+v, want 1", sent)
	}
	if n := len(d.questions(task, "conflict")); n != 1 {
		t.Errorf("%d conflict questions, want 1", n)
	}
}
