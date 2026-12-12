package workflow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/testkit/fakelinear"
	"github.com/column/hopper/internal/validate"
)

// Real comments from column's deploy bot, copied from Linear.
const (
	// ENG-39391, a WAF batch ticket: every service deployed, two PRs.
	botFullWAF = "**Deployed to production live**\n\n**Services deployed:** `aegis`, `alertserver`, `apiserver`, `bgworker`, `cdcconsumer`, `checkimage`, `cronjobs`, `cryptoserver`, `emailbuilder`, `externalappsproxy`, `fedmail`, `fednowprocessor`, `internalapi`, `notificationworker`, `rtpprocessor`, `systemtest`, `temporalworker`, `temporalworker-statements`, `webhookd`, `wireprocessor`\n**Commit:** [`3d48b70`](https://github.com/column/column/commit/3d48b7058922ac2a5430e5433d49eba0e8ad87e3)\n**PRs:**\n- [#40449](https://github.com/column/column/pull/40449) — waf: Keep the IP set description when waf-ip-set scripts update a set\n- [#40405](https://github.com/column/column/pull/40405) — waf: Add an allow mode for Black Betty pentest campaigns at network-waf\n**Deployed by:** Ashley Zhou\n**Time:** 2026-12-12 01:26 UTC\n"
	// ENG-38910: one service failed.
	botPartial = "**Deployed to production live**\n\n**Services deployed:** `aegis`, `alertserver`, `apiserver`, `bgworker`, `cdcconsumer`, `checkimage`, `cronjobs`, `cryptoserver`, `emailbuilder`, `externalappsproxy`, `fedmail`, `fednowprocessor`, `internalapi`, `notificationworker`, `rtpprocessor`, `systemtest`, `temporalworker`, `webhookd`, `wireprocessor`\n:x: **Services failed:** `temporalworker-statements`\n**Commit:** [`f76baf7`](https://github.com/column/column/commit/f76baf7ef9e610810c7e4222fe0db7a6b5208b7b)\n**PRs:**\n- [#39658](https://github.com/column/column/pull/39658) — reporting: Pin statement tests clear of the PST cutoff (ENG-38910)\n**Deployed by:** Henry You\n**Time:** 2026-12-01 14:36 UTC\n"
	// ENG-33332: a rollback.
	botRollbackReal = ":warning: **Rolled back in production live**\n\n**Services deployed:** `aegis`, `apiserver`, `bgworker`, `cdcconsumer`, `checkimage`, `cronjobs`, `cryptoserver`, `emailbuilder`, `externalappsproxy`, `fedmail`, `fednowprocessor`, `notificationworker`, `rtpprocessor`, `systemtest`, `temporalworker`, `webhookd`, `wireprocessor`\n**Rolling back to:** [`245f285`](https://github.com/column/column/commit/245f2856b7114051aa29a1a9e7eeb1a99be91358)\n**PRs being rolled back:**\n- [#30808](https://github.com/column/column/pull/30808) — dashboard: Generate WebAuthn API client (ENG-33332)\n**Rolled back by:** Carter McCardwell\n**Time:** 2026-07-13 18:14 UTC\n"
	// No real comment with unknown services was found; this one follows
	// render_comment.
	botUnknown = "**Deployed to production live**\n\n**Services deployed:** `apiserver`\n:grey_question: **Services with unknown status:** `bgworker`\n**Commit:** [`1111111`](https://github.com/column/column/commit/1111111111111111111111111111111111111111)\n**PRs:**\n- [#7](https://github.com/column/column/pull/7) — x\n**Deployed by:** Someone\n**Time:** 2026-12-01 14:36 UTC\n"
)

func TestParseBotComment(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		body string
		ok   bool
		want botComment
	}{
		{"every service deployed", botFullWAF, true, botComment{Kind: botDeploy, Commit: "3d48b7058922ac2a5430e5433d49eba0e8ad87e3",
			PRs: []string{"https://github.com/column/column/pull/40449", "https://github.com/column/column/pull/40405"}}},
		{"one failed", botPartial, true, botComment{Kind: botDeploy, Commit: "f76baf7ef9e610810c7e4222fe0db7a6b5208b7b",
			Failed: []string{"temporalworker-statements"}, PRs: []string{"https://github.com/column/column/pull/39658"}}},
		{"a rollback", botRollbackReal, true, botComment{Kind: botRollback, Commit: "245f2856b7114051aa29a1a9e7eeb1a99be91358",
			PRs: []string{"https://github.com/column/column/pull/30808"}}},
		{"unknown status", botUnknown, true, botComment{Kind: botDeploy, Commit: strings.Repeat("1", 40),
			Unknown: []string{"bgworker"}, PRs: []string{"https://github.com/column/column/pull/7"}}},
		{"a person's comment", "Merged in https://github.com/column/column/pull/40405.", false, botComment{}},
		{"quoted inside another comment", "> " + botFullWAF, false, botComment{}},
		{"no deployed services", "**Deployed to production live**\n\n**Services deployed:** \n" +
			"**Commit:** [`f76baf7`](https://github.com/column/column/commit/f76baf7ef9e610810c7e4222fe0db7a6b5208b7b)\n", false, botComment{}},
		{"a short commit only", strings.Replace(botFullWAF, "3d48b7058922ac2a5430e5433d49eba0e8ad87e3", "3d48b70", 1), false, botComment{}},
		{"a renamed field", strings.Replace(botFullWAF, "**Commit:**", "**Revision:**", 1), false, botComment{}},
		{"failed services without backticks", strings.Replace(botPartial, "`temporalworker-statements`", "temporalworker-statements", 1), false, botComment{}},
		{"a services section it does not know", strings.Replace(botPartial, ":x: **Services failed:**", ":fast_forward: **Services skipped:**", 1), false, botComment{}},
		{"a services line that is not a field", strings.Replace(botPartial, ":x: **Services failed:**", "Services failed:", 1), false, botComment{}},
		{"deployed services named twice", strings.Replace(botPartial, ":x: **Services failed:**", "**Services deployed:**", 1), false, botComment{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseBotComment(tt.body)
			if ok != tt.ok {
				t.Fatalf("ok = %v, want %v (%+v)", ok, tt.ok, got)
			}
			if !ok {
				return
			}
			if got.Kind != tt.want.Kind || got.Commit != tt.want.Commit || !slices.Equal(got.PRs, tt.want.PRs) ||
				!slices.Equal(got.Failed, tt.want.Failed) || !slices.Equal(got.Unknown, tt.want.Unknown) {
				t.Errorf("got %+v\nwant %+v", got, tt.want)
			}
			if len(got.Deployed) == 0 || slices.Contains(got.Deployed, "") {
				t.Errorf("deployed = %q", got.Deployed)
			}
		})
	}
	waf, _ := parseBotComment(botFullWAF)
	if len(waf.Deployed) != 20 || waf.Deployed[0] != "aegis" || waf.Deployed[19] != "wireprocessor" {
		t.Errorf("the WAF deploy's services = %q", waf.Deployed)
	}
	if !waf.listsPR("https://github.com/column/column/pull/40405") || waf.listsPR("https://github.com/column/column/pull/404") ||
		waf.listsPR("https://github.com/column/other/pull/40405") {
		t.Error("listsPR matches the repo and number exactly")
	}
}

// post is a comment as the watcher reads it, n minutes after the merge.
func post(body string, n int) botPost {
	c, ok := parseBotComment(body)
	if !ok {
		panic("not a bot comment: " + body)
	}
	return botPost{botComment: c, URL: "https://linear.app/c#comment-" + strconv.Itoa(n), CreatedAt: time.Date(2026, 12, 1, 12, n, 0, 0, time.UTC)}
}

// deployOf is a short deploy comment of services at commit for PR #7, with
// some failed.
func deployOf(commit string, deployed, failed []string) string {
	b := "**Deployed to production live**\n\n**Services deployed:** `" + strings.Join(deployed, "`, `") + "`\n"
	if len(failed) > 0 {
		b += ":x: **Services failed:** `" + strings.Join(failed, "`, `") + "`\n"
	}
	return b + "**Commit:** [`" + commit[:7] + "`](https://github.com/column/column/commit/" + commit + ")\n**PRs:**\n- [#7](https://github.com/column/column/pull/7) — x\n"
}

func rollbackTo(commit string, services []string) string {
	return ":warning: **Rolled back in production live**\n\n**Services deployed:** `" + strings.Join(services, "`, `") +
		"`\n**Rolling back to:** [`" + commit[:7] + "`](https://github.com/column/column/commit/" + commit + ")\n**PRs being rolled back:**\n- [#7](https://github.com/column/column/pull/7) — x\n"
}

func TestTallyProdLiveEndsOnlyOnAFullDeploy(t *testing.T) {
	t.Parallel()
	const prURL = "https://github.com/column/column/pull/7"
	after, again, before := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	contains := map[string]bool{after: true, again: true, before: false,
		strings.Repeat("1", 40): true, "f76baf7ef9e610810c7e4222fe0db7a6b5208b7b": true, "3d48b7058922ac2a5430e5433d49eba0e8ad87e3": true}
	both := []string{"api", "worker"}
	for _, tt := range []struct {
		name      string
		posts     []botPost
		line      string
		completed int // index of the completing post, or -1
	}{
		{"nothing yet", nil, "Waiting for the prod-live deploy", -1},
		{"every service at once", []botPost{post(deployOf(after, both, nil), 1)}, "prod-live: api, worker deployed", 0},
		{"one deployed and one failed", []botPost{post(deployOf(after, []string{"api"}, []string{"worker"}), 1)}, "prod-live: api deployed, worker failed", -1},
		{"a redeploy of the failed one completes it", []botPost{
			post(deployOf(after, []string{"api"}, []string{"worker"}), 1),
			post(deployOf(again, []string{"worker"}, nil), 2),
		}, "prod-live: api, worker deployed", 1},
		{"a deploy without the merge credits nothing", []botPost{post(deployOf(before, both, nil), 1)}, "Waiting for the prod-live deploy", -1},
		{"another ticket's PR credits nothing", []botPost{post(botFullWAF, 1)}, "Waiting for the prod-live deploy", -1},
		{"unknown status is not deployed", []botPost{post(botUnknown, 1)}, "prod-live: apiserver deployed, bgworker unknown", -1},
		{"a rollback past the merge undoes it", []botPost{
			post(deployOf(after, both, nil), 1),
			post(rollbackTo(before, []string{"worker"}), 2),
		}, "prod-live: api deployed, worker rolled back", -1},
		{"a rollback to a commit with the merge keeps it", []botPost{
			post(deployOf(again, both, nil), 1),
			post(rollbackTo(after, []string{"worker"}), 2),
		}, "prod-live: api, worker deployed", 0},
		{"a redeploy after a rollback completes it again", []botPost{
			post(deployOf(after, both, nil), 1),
			post(rollbackTo(before, both), 2),
			post(deployOf(again, both, nil), 3),
		}, "prod-live: api, worker deployed", 2},
		{"a second service's deploy completes it at that comment", []botPost{
			post(deployOf(after, []string{"api"}, nil), 1),
			post(deployOf(again, []string{"worker"}, nil), 2),
		}, "prod-live: api, worker deployed", 1},
		{"the real partial: 19 deployed, one failed", []botPost{post(strings.Replace(botPartial, "pull/39658", "pull/7", 1), 1)},
			"prod-live: 19 services deployed, temporalworker-statements failed", -1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := tallyProdLive(tt.posts, prURL, contains)
			if line := got.line(); line != tt.line {
				t.Errorf("line = %q, want %q", line, tt.line)
			}
			switch {
			case tt.completed < 0 && got.completed != nil:
				t.Errorf("completed by %+v, want no deploy", *got.completed)
			case tt.completed >= 0 && (got.completed == nil || got.completed.URL != tt.posts[tt.completed].URL || !got.completed.CreatedAt.Equal(tt.posts[tt.completed].CreatedAt)):
				t.Errorf("completed by %+v, want post %d", got.completed, tt.completed)
			}
		})
	}
}

// prodRig is a merged-PR rig in a repo that ships on the deploy bot's
// prod-live comment, with Linear faked and the commits' ancestry given by
// contains.
type prodRig struct {
	*prRig
	contains map[string]bool
	fetches  int
}

func newProdRig(t *testing.T) *prodRig {
	t.Helper()
	r := &prodRig{prRig: newPRRig(t, "reviewers: skip, prod_deploy_comment: true"), contains: map[string]bool{}}
	r.flow.ticketComments = r.flow.linear.TicketCommentsSince
	r.flow.deployBotUser = fakeBotUser
	r.flow.gitFetch = func(context.Context, string) error { r.fetches++; return nil }
	r.flow.isAncestor = func(_ context.Context, _, a, b string) (bool, error) {
		if a != prodMerge {
			return false, fmt.Errorf("ancestry of %s, want the merge commit", a)
		}
		yes, ok := r.contains[b]
		if !ok {
			return false, fmt.Errorf("git merge-base: unknown commit %s", b)
		}
		return yes, nil
	}
	return r
}

const (
	prodMerge   = "m3rge00000000000000000000000000000000000"
	fakeBotUser = "user-deploy-bot-app"
)

func (r *prodRig) poll() {
	r.t.Helper()
	if err := r.flow.PollProdDeploys(r.ctx); err != nil {
		r.t.Fatalf("poll prod deploys: %v", err)
	}
}

// inHopper is a bot comment about the rig's PR, which is in column/hopper.
func inHopper(body string) string {
	return strings.ReplaceAll(body, "column/column/pull/", "column/hopper/pull/")
}

func (r *prodRig) botSays(body string, at time.Time) {
	r.linear.AddComment("ENG-1", fakelinear.Comment{Author: "Deploy Bot", UserID: fakeBotUser, Body: body, CreatedAt: at})
}

// TestAColumnMergeShipsOnTheFullProdLiveDeploy: the merge records no
// deploy and raises no close card; a deploy with a failed service shows on
// the shipping line; the redeploy that completes the set is the deploy,
// and the next look at the PR brings the retro and the close.
func TestAColumnMergeShipsOnTheFullProdLiveDeploy(t *testing.T) {
	t.Parallel()
	r := newProdRig(t)
	mergedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	merged := openPR(func(s *pr.Status) { s.State, s.MergeSHA, s.MergedAt = pr.Merged, prodMerge, mergedAt })
	r.apply(merged)
	wantDeploys(t, r.store, r.task.ID)
	if open := r.open(); len(open) != 0 {
		t.Fatalf("open after the merge = %+v, want no close card yet", open)
	}
	if v, err := r.flow.TaskView(r.ctx, *r.task0(r.task.ID)); err != nil || v.Step != task.StepShipping {
		t.Fatalf("step after the merge = %q, %v; want shipping", v.Step, err)
	}

	first, second := strings.Repeat("1", 40), strings.Repeat("2", 40)
	r.contains[first], r.contains[second] = true, true
	r.botSays("Merged in "+merged.URL, mergedAt.Add(time.Minute))
	r.botSays(inHopper(deployOf(first, []string{"apiserver"}, []string{"worker"})), mergedAt.Add(10*time.Minute))
	r.poll()
	wantDeploys(t, r.store, r.task.ID)
	if got := r.waits(); !slices.Equal(got, []string{"prod-live:prod-live: apiserver deployed, worker failed"}) {
		t.Errorf("waits = %q", got)
	}
	v, err := r.flow.TaskView(r.ctx, *r.task0(r.task.ID))
	if err != nil || v.PR == nil || v.PR.ProdLive != "prod-live: apiserver deployed, worker failed" || v.Reason != "prod-live: apiserver deployed, worker failed" {
		t.Errorf("view = %+v, %v; want the partial picture on the PR and the line", v.PR, err)
	}

	redeploy := mergedAt.Add(40 * time.Minute)
	r.botSays(inHopper(deployOf(second, []string{"worker"}, nil)), redeploy)
	r.poll()
	ref := r.linear.Comments("ENG-1")[2]
	wantDeploys(t, r.store, r.task.ID, store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployRelease, SHA: second, PR: merged.URL,
		Ref: "https://linear.app/fake/issue/ENG-1#" + ref.ID, At: redeploy,
		Note: "prod-live comments: https://linear.app/fake/issue/ENG-1#comment-2 https://linear.app/fake/issue/ENG-1#" + ref.ID})
	if got := r.waits(); len(got) != 0 {
		t.Errorf("waits after the deploy = %q", got)
	}
	if r.fetches != 2 {
		t.Errorf("fetches = %d, want one a poll", r.fetches)
	}
	r.apply(merged)
	takeRetro(t, r.store, r.flow, r.task.ID, nil)
	if c := payloadOf[request.Close](t, r.only(store.RequestClose)); c.PR.Number != 7 {
		t.Errorf("close card = %+v", c)
	}
	r.poll()
	wantDeploys(t, r.store, r.task.ID, store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployRelease, SHA: second, PR: merged.URL,
		Ref: "https://linear.app/fake/issue/ENG-1#" + ref.ID, At: redeploy,
		Note: "prod-live comments: https://linear.app/fake/issue/ENG-1#comment-2 https://linear.app/fake/issue/ENG-1#" + ref.ID})
}

// TestAColumnMergeWithNoFullDeployAsksBenAfterThreeDays: the card waits 3
// days from the merge, auto mode leaves it, Keep waiting asks again 3 days
// after the answer, and Record the merge ends shipping with kind merge.
func TestAColumnMergeWithNoFullDeployAsksBenAfterThreeDays(t *testing.T) {
	t.Parallel()
	r := newProdRig(t)
	wall := time.Now().UTC().Truncate(time.Second)
	mergedAt := wall.Add(-time.Hour)
	merged := openPR(func(s *pr.Status) { s.State, s.MergeSHA, s.MergedAt = pr.Merged, prodMerge, mergedAt })
	r.apply(merged)
	r.now = wall
	r.poll()
	if open := r.open(); len(open) != 0 {
		t.Fatalf("open an hour after the merge = %+v", open)
	}
	if got := r.waits(); !slices.Equal(got, []string{"prod-live:Waiting for the prod-live deploy"}) {
		t.Errorf("waits = %q", got)
	}

	r.now = mergedAt.Add(prodLiveWait + time.Minute)
	r.poll()
	r.poll()
	card := r.only(store.RequestQuestion)
	q := payloadOf[request.Question](t, card)
	if q.Action != request.ActionProdLive || !slices.Equal(q.Options, []string{"Keep waiting", "Record the merge as the deploy"}) ||
		!strings.Contains(q.Text, "Waiting for the prod-live deploy") {
		t.Fatalf("card = %+v", q)
	}
	if a, ok, err := r.flow.autoAnswerFor(r.ctx, card); err != nil || ok {
		t.Errorf("auto mode answers it: %+v, %v, %v", a, ok, err)
	}
	if err := r.answer(card.ID, request.Answer{Option: optionKeepWaiting}); err != nil {
		t.Fatal(err)
	}
	wantDeploys(t, r.store, r.task.ID)
	r.poll()
	if open := r.open(); len(open) != 0 {
		t.Fatalf("asked again right after Keep waiting: %+v", open)
	}

	r.now = r.now.Add(prodLiveWait - time.Minute)
	r.poll()
	if open := r.open(); len(open) != 0 {
		t.Fatalf("asked again before 3 days from Keep waiting: %+v", open)
	}
	r.now = r.now.Add(2 * time.Minute)
	r.poll()
	again := r.only(store.RequestQuestion)
	if err := r.answer(again.ID, request.Answer{Option: optionRecordMerge}); err != nil {
		t.Fatal(err)
	}
	wantDeploys(t, r.store, r.task.ID, store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployMerge, SHA: prodMerge,
		Ref: merged.URL, At: mergedAt, Note: prodLiveNoDeploy})
	if got := r.waits(); len(got) != 0 {
		t.Errorf("waits after recording the merge = %q", got)
	}
	r.apply(merged)
	takeRetro(t, r.store, r.flow, r.task.ID, nil)
	r.only(store.RequestClose)
}

// TestARepoWithoutTheKeyRecordsTheMergeAtOnce: the watcher leaves other PR
// repos alone, and a terraform PR in column rolls out instead.
func TestARepoWithoutTheKeyRecordsTheMergeAtOnce(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.flow.ticketComments = func(context.Context, string, time.Time) ([]linear.IssueComment, error) {
		t.Error("the watcher read the comments of a repo without prod_deploy_comment")
		return nil, nil
	}
	merged := openPR(func(s *pr.Status) { s.State, s.MergeSHA = pr.Merged, prodMerge })
	r.apply(merged)
	wantDeploys(t, r.store, r.task.ID, store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployMerge, SHA: prodMerge, Ref: merged.URL})
	if err := r.flow.PollProdDeploys(r.ctx); err != nil {
		t.Fatal(err)
	}

	tf := newProdRig(t)
	tf.gh.files = []string{"terraform/waf/main.tf"}
	tf.apply(merged)
	if got := tf.task0(tf.task.ID); got.Stage != store.StageRollout {
		t.Fatalf("a column terraform PR: stage %s, want rollout", got.Stage)
	}
	tf.flow.ticketComments = func(context.Context, string, time.Time) ([]linear.IssueComment, error) {
		t.Error("the watcher read the comments of a PR in rollout")
		return nil, nil
	}
	tf.poll()
}

// TestOnlyTheDeployBotsUserIsTheDeploy: a comment in the bot's format by
// someone else with the same display name records nothing.
func TestOnlyTheDeployBotsUserIsTheDeploy(t *testing.T) {
	t.Parallel()
	r := newProdRig(t)
	mergedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	r.apply(openPR(func(s *pr.Status) { s.State, s.MergeSHA, s.MergedAt = pr.Merged, prodMerge, mergedAt }))
	commit := strings.Repeat("1", 40)
	r.contains[commit] = true
	r.linear.AddComment("ENG-1", fakelinear.Comment{Author: "Deploy Bot", UserID: "user-someone-else",
		Body: inHopper(deployOf(commit, []string{"api"}, nil)), CreatedAt: mergedAt.Add(time.Minute)})
	r.poll()
	wantDeploys(t, r.store, r.task.ID)
	if got := r.waits(); !slices.Equal(got, []string{"prod-live:Waiting for the prod-live deploy"}) {
		t.Errorf("waits = %q", got)
	}
}

// TestAFailedReadKeepsThePictureAndStillAsks: while the comments or their
// commits cannot be read, nothing is recorded, the last picture stays, and
// the 3-day card still comes.
func TestAFailedReadKeepsThePictureAndStillAsks(t *testing.T) {
	t.Parallel()
	r := newProdRig(t)
	wall := time.Now().UTC().Truncate(time.Second)
	mergedAt := wall.Add(-time.Hour)
	r.apply(openPR(func(s *pr.Status) { s.State, s.MergeSHA, s.MergedAt = pr.Merged, prodMerge, mergedAt }))
	first := strings.Repeat("1", 40)
	r.contains[first] = true
	r.botSays(inHopper(deployOf(first, []string{"api"}, []string{"worker"})), mergedAt.Add(time.Minute))
	r.now = wall
	r.poll()
	// A redeploy names a commit the checkout cannot resolve.
	r.botSays(inHopper(deployOf(strings.Repeat("9", 40), []string{"worker"}, nil)), mergedAt.Add(2*time.Minute))
	if err := r.flow.PollProdDeploys(r.ctx); err == nil || !strings.Contains(err.Error(), "unknown commit") {
		t.Fatalf("poll = %v, want the failed read", err)
	}
	wantDeploys(t, r.store, r.task.ID)
	if got := r.waits(); !slices.Equal(got, []string{"prod-live:prod-live: api deployed, worker failed"}) {
		t.Errorf("waits after a failed read = %q, want the last picture", got)
	}
	if open := r.open(); len(open) != 0 {
		t.Fatalf("asked before 3 days: %+v", open)
	}
	r.now = mergedAt.Add(prodLiveWait + time.Minute)
	if err := r.flow.PollProdDeploys(r.ctx); err == nil {
		t.Fatal("the read still fails")
	}
	q := payloadOf[request.Question](t, r.only(store.RequestQuestion))
	if !strings.Contains(q.Text, "api deployed, worker failed") || !strings.Contains(q.Text, "could not read") {
		t.Errorf("card = %q", q.Text)
	}
}

// TestARecordAnswerForAnotherAttemptRecordsNothing: the card names its
// attempt and PR; once the task has moved on, recording the merge refuses.
func TestARecordAnswerForAnotherAttemptRecordsNothing(t *testing.T) {
	t.Parallel()
	r := newProdRig(t)
	mergedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	r.apply(openPR(func(s *pr.Status) { s.State, s.MergeSHA, s.MergedAt = pr.Merged, prodMerge, mergedAt }))
	r.now = mergedAt.Add(prodLiveWait + time.Minute)
	r.poll()
	card := r.only(store.RequestQuestion)
	if q := payloadOf[request.Question](t, card); q.Key != "prod_live:1:https://github.com/column/hopper/pull/7" {
		t.Errorf("key = %q", q.Key)
	}
	if _, err := r.store.UpdateTask(r.ctx, r.task.ID, func(t *store.Task) error { t.ShipAttempt = 2; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := r.answer(card.ID, request.Answer{Option: optionRecordMerge}); !errors.Is(err, validate.ErrInvalid) {
		t.Fatalf("answer for attempt 1 on attempt 2: %v", err)
	}
	wantDeploys(t, r.store, r.task.ID)
	if got, err := r.store.GetRequest(r.ctx, card.ID); err != nil || got.State != store.RequestOpen {
		t.Errorf("card = %+v, %v; want it still open", got, err)
	}
}

// TestATaskWithNoTicketShipsOnItsMerge: the bot comments on tickets, so a
// ticketless task in the repo records its merge.
func TestATaskWithNoTicketShipsOnItsMerge(t *testing.T) {
	t.Parallel()
	r := newProdRig(t)
	if _, err := r.store.UpdateTask(r.ctx, r.task.ID, func(t *store.Task) error { t.Ticket = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	merged := openPR(func(s *pr.Status) { s.State, s.MergeSHA = pr.Merged, prodMerge })
	r.apply(merged)
	wantDeploys(t, r.store, r.task.ID, store.Deploy{Attempt: 1, Repo: "hopper", Kind: store.DeployMerge, SHA: prodMerge, Ref: merged.URL})
}

// TestAColumnMergeCannotCloseOrRollOutWithoutItsRelease: an app PR merged
// with a todo open stays in stage pr, where the watcher reads its comments;
// ready close and hopper done refuse before the release, and the release
// is recorded with the todo still open.
func TestAColumnMergeCannotCloseOrRollOutWithoutItsRelease(t *testing.T) {
	t.Parallel()
	r := newProdRig(t)
	sess := r.sessionOf(r.task.ID)
	if _, err := r.flow.AddTodo(r.ctx, sess, "Watch the logs after the deploy", store.TodoNotStarted); err != nil {
		t.Fatal(err)
	}
	mergedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	merged := openPR(func(s *pr.Status) { s.State, s.MergeSHA, s.MergedAt = pr.Merged, prodMerge, mergedAt })
	r.gh.files = []string{"api/server.go"}
	r.apply(merged)
	if got := r.task0(r.task.ID); got.Stage != store.StagePR {
		t.Fatalf("stage = %s, want pr: an open todo does not take an app PR out of the watcher", got.Stage)
	}
	if msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: r.task.ID, Kind: MessageRollout}); err != nil || len(msgs) != 0 {
		t.Errorf("rollout messages = %+v, %v", msgs, err)
	}
	for _, try := range []func() error{
		func() error {
			_, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: sess, Stage: request.StageClose, Summary: "Shipped."})
			return err
		},
		func() error { _, err := r.flow.Done(r.ctx, sess, "Shipped."); return err },
	} {
		if err := try(); !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "deploy bot comments on ENG-1") {
			t.Errorf("close or done before the release: %v", err)
		}
	}
	if open := r.open(); len(open) != 0 {
		t.Fatalf("open before the release = %+v", open)
	}
	commit := strings.Repeat("1", 40)
	r.contains[commit] = true
	r.botSays(inHopper(deployOf(commit, []string{"api"}, nil)), mergedAt.Add(time.Minute))
	r.poll()
	if d := r.deploys(); len(d) != 1 || d[0].Kind != store.DeployRelease {
		t.Fatalf("deploys = %+v, want the release with the todo still open", d)
	}
}

// TestAColumnTerraformRolloutStillShipsOnDone: a terraform PR's rollout is
// the coder's, and its hopper done records it.
func TestAColumnTerraformRolloutStillShipsOnDone(t *testing.T) {
	t.Parallel()
	r := newProdRig(t)
	r.gh.files = []string{"terraform/waf/main.tf"}
	merged := openPR(func(s *pr.Status) { s.State, s.MergeSHA = pr.Merged, prodMerge })
	r.apply(merged)
	if got := r.task0(r.task.ID); got.Stage != store.StageRollout {
		t.Fatalf("stage = %s, want rollout", got.Stage)
	}
	if _, err := r.flow.Done(r.ctx, r.sessionOf(r.task.ID), "Applied."); err != nil {
		t.Fatal(err)
	}
	if d := r.deploys(); len(d) != 1 || d[0].Kind != store.DeployRollout || d[0].PR != merged.URL {
		t.Fatalf("deploys = %+v, want the rollout", d)
	}
}

// TestASentBackReleaseIsNotTheNextAttempts: after a release, the fix is
// attempt 2. Until its own PR, the branch still lists the merged one, which
// shipped attempt 1 and records nothing for attempt 2.
func TestASentBackReleaseIsNotTheNextAttempts(t *testing.T) {
	t.Parallel()
	r := newProdRig(t)
	mergedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	merged := openPR(func(s *pr.Status) { s.State, s.MergeSHA, s.MergedAt = pr.Merged, prodMerge, mergedAt })
	r.apply(merged)
	commit := strings.Repeat("1", 40)
	r.contains[commit] = true
	r.botSays(inHopper(deployOf(commit, []string{"api"}, nil)), mergedAt.Add(time.Minute))
	r.poll()
	if d := r.deploys(); len(d) != 1 || d[0].PR != merged.URL {
		t.Fatalf("deploys = %+v, want the release of %s", d, merged.URL)
	}
	if _, err := r.flow.ReadyFor(r.ctx, ReadyCall{SessionID: r.sessionOf(r.task.ID), Stage: request.StageCoding}); err != nil {
		t.Fatal(err)
	}
	r.setStage(r.task.ID, store.StagePR)
	r.apply(merged)
	r.poll()
	if d := r.deploys(); len(d) != 1 {
		t.Fatalf("deploys = %+v, want attempt 1's alone", d)
	}
	if _, err := r.store.GetPR(r.ctx, r.task.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("attempt 2 took up attempt 1's PR: %v", err)
	}
}

func (r *prodRig) deploys() []store.Deploy {
	r.t.Helper()
	d, err := r.store.ListDeploys(r.ctx, r.task.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	return d
}

// TestADoneCardFromBeforeTheMergeCannotCloseBeforeTheRelease: the coder's
// done card, raised while the PR was open, refuses Close once the merge is
// seen and stays open; once the release is recorded, Close works.
func TestADoneCardFromBeforeTheMergeCannotCloseBeforeTheRelease(t *testing.T) {
	t.Parallel()
	r := newProdRig(t)
	r.apply(openPR(nil))
	res, err := r.flow.Done(r.ctx, r.sessionOf(r.task.ID), "Shipped.")
	if err != nil || res.Request == nil {
		t.Fatalf("done while the PR is open = %+v, %v", res, err)
	}
	card := res.Request
	mergedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	r.apply(openPR(func(s *pr.Status) { s.State, s.MergeSHA, s.MergedAt = pr.Merged, prodMerge, mergedAt }))
	if err := r.answer(card.ID, request.Answer{Option: request.OptionDoneClose}); !errors.Is(err, validate.ErrInvalid) ||
		!strings.Contains(err.Error(), "deploy bot comments on ENG-1") {
		t.Fatalf("Close before the release: %v", err)
	}
	if got := r.task0(r.task.ID); got.Stage != store.StagePR || !got.ClosedAt.IsZero() {
		t.Fatalf("task = %s, closed %v; want it open in stage pr", got.Stage, got.ClosedAt)
	}
	if got, err := r.store.GetRequest(r.ctx, card.ID); err != nil || got.State != store.RequestOpen {
		t.Fatalf("done card = %+v, %v; want it open", got, err)
	}
	commit := strings.Repeat("1", 40)
	r.contains[commit] = true
	r.botSays(inHopper(deployOf(commit, []string{"api"}, nil)), mergedAt.Add(time.Minute))
	r.poll()
	if err := r.answer(card.ID, request.Answer{Option: request.OptionDoneClose}); err != nil {
		t.Fatalf("Close after the release: %v", err)
	}
	if got := r.task0(r.task.ID); got.ClosedAt.IsZero() {
		t.Errorf("task still open after Close: %s", got.Stage)
	}
}
