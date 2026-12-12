package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

func (r *prRig) notes(source store.NoteSource) []string {
	r.t.Helper()
	notes, err := r.store.ListNotes(r.ctx, store.NoteFilter{TaskID: r.task.ID})
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, n := range notes {
		if n.Source == source {
			out = append(out, n.ExternalID+" "+string(n.State))
		}
	}
	return out
}

func (r *prRig) pending(kind store.MessageKind) []store.Message {
	r.t.Helper()
	msgs, err := r.store.ListMessages(r.ctx, store.MessageFilter{TaskID: r.task.ID, State: store.MessagePending})
	if err != nil {
		r.t.Fatal(err)
	}
	var out []store.Message
	for _, m := range msgs {
		if m.Kind == kind {
			out = append(out, m)
		}
	}
	return out
}

func prComment(id, author, body string) pr.Comment {
	return pr.Comment{ID: id, Author: author, Body: body, URL: "https://github.com/column/hopper/pull/7#" + id, At: time.Now()}
}

// TestPRCommentsAreNotesOnThePage: each new comment is a note on the task's
// page and raises no card; sending them queues one message listing them, and
// a comment already noted is not noted again.
func TestPRCommentsAreNotesOnThePage(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	two := []pr.Comment{prComment("comment:1", "alice", "Can this reuse the cursor?"), prComment("review_comment:2", "column-reviewbot", "Off by one.")}
	r.apply(openPR(func(s *pr.Status) { s.Comments = two }))
	three := append(slices.Clone(two), prComment("review:3", "carol", "Looks fine otherwise."))
	r.apply(openPR(func(s *pr.Status) { s.Comments = three }))
	if open := r.open(); len(open) != 0 {
		t.Errorf("PR comments raised %+v", open)
	}
	if got, want := r.notes(store.NotePRComments), []string{"comment:1 new", "review_comment:2 new", "review:3 new"}; !slices.Equal(got, want) {
		t.Errorf("notes = %v, want %v", got, want)
	}

	if n, err := r.flow.SettlePRComments(r.ctx, r.task.ID, true); err != nil || n != 3 {
		t.Fatalf("send = %d, %v; want 3 sent", n, err)
	}
	msgs := r.pending(MessagePRComments)
	if len(msgs) != 1 {
		t.Fatalf("pr_comments messages = %+v, want one", msgs)
	}
	for _, want := range []string{"Use the `pr` skill for PR #7 (https://github.com/column/hopper/pull/7). Ben sent you 3 comments on it:", "alice (https://github.com/column/hopper/pull/7#comment:1):\nCan this reuse the cursor?", "Off by one.", "carol"} {
		if !strings.Contains(msgs[0].Body, want) {
			t.Errorf("message lacks %q:\n%s", want, msgs[0].Body)
		}
	}
	if got := r.notes(store.NotePRComments); !slices.Equal(got, []string{"comment:1 sent", "review_comment:2 sent", "review:3 sent"}) {
		t.Errorf("notes after Send = %v", got)
	}
	r.apply(openPR(func(s *pr.Status) { s.Comments = three }))
	if _, err := r.flow.SettlePRComments(r.ctx, r.task.ID, true); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a second send with nothing new: %v, want refused", err)
	}
}

// TestQuietCommentIsInfo: a bot's review that found nothing is an info note,
// which sending leaves out.
func TestQuietCommentIsInfo(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	quiet := prComment("comment:1", pr.CodexAuthor, pr.CodexNoFindings)
	quiet.Quiet = true
	r.apply(openPR(func(s *pr.Status) { s.Comments = []pr.Comment{quiet, prComment("comment:2", "alice", "Nit.")} }))
	if open := r.open(); len(open) != 0 {
		t.Errorf("comments raised %+v", open)
	}
	if got := r.notes(store.NotePRComments); !slices.Equal(got, []string{"comment:1 info", "comment:2 new"}) {
		t.Errorf("notes = %v, want the quiet comment as info", got)
	}
	if n, err := r.flow.SettlePRComments(r.ctx, r.task.ID, true); err != nil || n != 1 {
		t.Errorf("send = %d, %v; want alice's comment alone", n, err)
	}
}

func TestDismissingPRComments(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(func(s *pr.Status) { s.Comments = []pr.Comment{prComment("comment:1", "alice", "Nit.")} }))
	if _, err := r.flow.SettlePRComments(r.ctx, r.task.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := r.notes(store.NotePRComments); !slices.Equal(got, []string{"comment:1 dismissed"}) {
		t.Errorf("notes = %v", got)
	}
	if msgs := r.pending(MessagePRComments); len(msgs) != 0 {
		t.Errorf("Dismiss queued %+v", msgs)
	}
}

// TestSettlingClosesAnOldCommentsCard: a pr_comments card raised before
// comments moved to the page closes when Ben settles them there, and still
// works if he answers it instead.
func TestSettlingClosesAnOldCommentsCard(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(func(s *pr.Status) { s.Comments = []pr.Comment{prComment("comment:1", "alice", "Nit.")} }))
	notes, err := r.store.ListNotes(r.ctx, store.NoteFilter{TaskID: r.task.ID})
	if err != nil {
		t.Fatal(err)
	}
	old := request.Question{Text: "alice commented on PR #7", Options: []string{optionSendComments, optionLeaveIt},
		Action: request.ActionPRComments, Key: "pr_comments", Notes: noteIDs(notes)}
	if err := r.store.InTx(r.ctx, func(tx store.Tx) error { return raiseCard(r.task.ID, store.RequestQuestion, &old)(r.ctx, tx) }); err != nil {
		t.Fatal(err)
	}
	r.only(store.RequestQuestion)
	if _, err := r.flow.SettlePRComments(r.ctx, r.task.ID, true); err != nil {
		t.Fatal(err)
	}
	if open := r.open(); len(open) != 0 {
		t.Errorf("the old card is still open: %+v", open)
	}
	if msgs := r.pending(MessagePRComments); len(msgs) != 1 {
		t.Errorf("messages = %+v, want one", msgs)
	}
}

func rerunnable(s *pr.Status) {
	s.CI, s.Failing = pr.CIFailing, []pr.Check{
		{ID: "check:11", Name: "test", App: "github-actions", URL: "https://github.com/column/hopper/actions/runs/55/job/1"},
		{ID: "check:12", Name: "vet", App: "github-actions", URL: "https://github.com/column/hopper/actions/runs/55/job/2"},
		{ID: "check:13", Name: "Golang / shard 3", App: "depot-code-access", URL: "https://depot.dev/orgs/zplb3wf156/workflows/k1d8btm9gw?job=j3"},
		{ID: "status:abc:lint", Name: "lint", URL: "https://ci.example/lint"},
	}
}

// TestCIFailedRerunsOnTheLaptop: the ci_failed card offers a rerun when a
// failing check's app can be rerun, and choosing it raises a run on the
// laptop with exactly the gh and depot steps that rerun them.
func TestCIFailedRerunsOnTheLaptop(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(rerunnable))
	card := r.only(store.RequestQuestion)
	q := payloadOf[request.Question](t, card)
	if !slices.Equal(q.Options, []string{optionSendChecks, optionLeaveIt, optionRerunChecks}) ||
		q.Context != "Failing: test, vet, Golang / shard 3, lint. The laptop cannot rerun lint." {
		t.Errorf("question = %+v", q)
	}
	if err := r.answer(card.ID, request.Answer{Option: 3}); err != nil {
		t.Fatal(err)
	}
	reqs, err := r.store.ListRequests(r.ctx, store.RequestFilter{TaskID: r.task.ID, Type: store.RequestRun})
	if err != nil || len(reqs) != 1 {
		t.Fatalf("runs = %+v, %v; want one", reqs, err)
	}
	run := reqs[0]
	if run.RaisedBy != store.RaisedByDaemon || run.SessionID != "" {
		t.Errorf("run = %+v, want one the daemon raised", run)
	}
	var shape request.Run
	if err := json.Unmarshal(run.Payload, &shape); err != nil {
		t.Fatal(err)
	}
	if shape.Site != "laptop" || shape.Summary != "Rerun the failed checks on PR #7. CI failed at abc: test, vet, Golang / shard 3, lint." {
		t.Errorf("run = %+v", shape.Request)
	}
	steps, err := r.store.ListRuns(r.ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var argvs []string
	for _, st := range steps {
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
	if got := r.notes(store.NoteCIFailed); !slices.Equal(got, []string{"check:11 rerun", "check:12 rerun", "check:13 rerun", "status:abc:lint dismissed"}) {
		t.Errorf("notes = %v", got)
	}
	if msgs := r.pending(MessageCIFailed); len(msgs) != 0 {
		t.Errorf("a rerun messaged the coder: %+v", msgs)
	}
}

func TestCIFailedOffersNoRerunItCannotDo(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(func(s *pr.Status) {
		s.CI, s.Failing = pr.CIFailing, []pr.Check{{ID: "status:abc:lint", Name: "lint", URL: "https://ci.example/lint"}}
	}))
	q := payloadOf[request.Question](t, r.only(store.RequestQuestion))
	if !slices.Equal(q.Options, []string{optionSendChecks, optionLeaveIt}) {
		t.Errorf("options = %q, want no rerun", q.Options)
	}
}

// TestALaterFailingCheckJoinsTheCard: a check that fails after the card is
// raised joins it. Rerun is added after the options the card already had, so
// Leave it, picked from the card as first shown, still dismisses every check
// and raises no run.
func TestALaterFailingCheckJoinsTheCard(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(func(s *pr.Status) {
		rerunnable(s)
		s.Failing = s.Failing[3:]
	}))
	card := r.only(store.RequestQuestion)
	if q := payloadOf[request.Question](t, card); !slices.Equal(q.Options, []string{optionSendChecks, optionLeaveIt}) {
		t.Fatalf("options = %q", q.Options)
	}
	r.apply(openPR(rerunnable))
	q := payloadOf[request.Question](t, r.only(store.RequestQuestion))
	if len(q.Notes) != 4 || !slices.Equal(q.Options, []string{optionSendChecks, optionLeaveIt, optionRerunChecks}) {
		t.Errorf("card after the others failed = %+v, want all four checks and rerun last", q)
	}
	if err := r.answer(card.ID, request.Answer{Option: 2}); err != nil {
		t.Fatal(err)
	}
	if got := r.notes(store.NoteCIFailed); len(got) != 4 || slices.ContainsFunc(got, func(n string) bool { return !strings.HasSuffix(n, " dismissed") }) {
		t.Errorf("notes after Leave it = %v", got)
	}
	if runs, err := r.store.ListRequests(r.ctx, store.RequestFilter{TaskID: r.task.ID, Type: store.RequestRun}); err != nil || len(runs) != 0 {
		t.Errorf("Leave it raised runs %+v, %v", runs, err)
	}
}

// TestManyRerunsSplitAcrossRuns: more reruns than one run's steps hold are
// raised as several runs, so none is dropped while its check is marked rerun.
func TestManyRerunsSplitAcrossRuns(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.apply(openPR(func(s *pr.Status) {
		s.CI = pr.CIFailing
		for i := range 6 {
			s.Failing = append(s.Failing, pr.Check{ID: fmt.Sprintf("check:%d", 20+i), Name: fmt.Sprintf("shard %d", i), App: "depot-code-access",
				URL: fmt.Sprintf("https://depot.dev/orgs/zplb3wf156/workflows/wf%d?job=j", i)})
		}
	}))
	if err := r.answer(r.only(store.RequestQuestion).ID, request.Answer{Option: 3}); err != nil {
		t.Fatal(err)
	}
	runs, err := r.store.ListRequests(r.ctx, store.RequestFilter{TaskID: r.task.ID, Type: store.RequestRun})
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs = %d, %v; want two", len(runs), err)
	}
	var retried []string
	for _, rr := range runs {
		steps, err := r.store.ListRuns(r.ctx, rr.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, st := range steps {
			if st.Argv[2] == "retry" {
				retried = append(retried, strings.Join(st.Argv[3:], " "))
			}
		}
	}
	slices.Sort(retried)
	if len(retried) != 6 || retried[0] != "{{run_1}} --failed --workflow wf0 --org zplb3wf156" ||
		retried[5] != "{{run_5}} --failed --workflow wf4 --org zplb3wf156" {
		t.Errorf("retries = %q, want all six workflows, captures numbered per run", retried)
	}
	if got := r.notes(store.NoteCIFailed); slices.ContainsFunc(got, func(n string) bool { return !strings.HasSuffix(n, " rerun") }) {
		t.Errorf("notes = %v", got)
	}
}

// TestRebaseOnce is tape's rebase guard (tape:internal/dispatcher
// TestMaybeAutoRebase): in conflict with the coder idle at the PR's head,
// the coder is sent to rebase once and the head recorded; still in conflict
// at that head, Ben is asked. A busy coder, or a local head GitHub has not
// seen, is left alone, and a resolved conflict retires the question.
func TestRebaseOnce(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.deliverAll()
	head, err := git.Output(r.ctx, r.task.Worktree, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	head = strings.TrimSpace(head)
	conflict := func(sha string) pr.Status {
		return openPR(func(s *pr.Status) {
			s.HeadSHA, s.Mergeable, s.MergeState, s.CI = sha, pr.MergeableConflict, "DIRTY", pr.CIPassing
		})
	}

	r.apply(conflict("0000000000000000000000000000000000000000"))
	if msgs := r.pending(MessageRebase); len(msgs) != 0 {
		t.Fatalf("a local head GitHub has not seen was sent to rebase: %+v", msgs)
	}

	sess := r.sessionOf(r.task.ID)
	r.setTurn(sess, store.TurnRunning)
	r.apply(conflict(head))
	if msgs := r.pending(MessageRebase); len(msgs) != 0 {
		t.Fatalf("a busy coder was sent to rebase: %+v", msgs)
	}

	r.setTurn(sess, store.TurnIdle)
	r.apply(conflict(head))
	msgs := r.pending(MessageRebase)
	if len(msgs) != 1 || !strings.Contains(msgs[0].Body, "merge conflicts") {
		t.Fatalf("rebase messages = %+v, want one", msgs)
	}
	if heads, err := r.store.RebasedHeads(r.ctx, r.task.ID); err != nil || !heads[head] {
		t.Errorf("rebased heads = %v, %v; want %s recorded", heads, err, head)
	}
	r.apply(conflict(head))
	if msgs := r.pending(MessageRebase); len(msgs) != 1 {
		t.Fatalf("a second poll with the rebase queued sent %d", len(msgs))
	}
	if open := r.open(); len(open) != 0 {
		t.Fatalf("asked Ben while the rebase was queued: %+v", open)
	}

	r.deliverAll()
	r.apply(conflict(head))
	card := r.only(store.RequestQuestion)
	if q := payloadOf[request.Question](t, card); q.Action != request.ActionConflict || q.Key != "conflict:"+head {
		t.Errorf("question = %+v", q)
	}
	r.apply(conflict(head))
	if open := r.open(); len(open) != 1 {
		t.Errorf("asked twice at the same head: %+v", open)
	}
	if msgs := r.pending(MessageRebase); len(msgs) != 0 {
		t.Errorf("rebase sent twice at one head: %+v", msgs)
	}

	if err := r.answer(card.ID, request.Answer{Option: 1}); err != nil {
		t.Fatal(err)
	}
	if msgs := r.pending(MessageRebase); len(msgs) != 1 {
		t.Errorf("Send the coder to rebase again queued %d messages", len(msgs))
	}
}

func TestAResolvedConflictRetiresTheQuestion(t *testing.T) {
	t.Parallel()
	r := newPRRig(t, "reviewers: skip")
	r.deliverAll()
	head, err := git.Output(r.ctx, r.task.Worktree, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	head = strings.TrimSpace(head)
	conflict := openPR(func(s *pr.Status) { s.HeadSHA, s.Mergeable, s.CI = head, pr.MergeableConflict, pr.CIPassing })
	r.apply(conflict)
	r.deliverAll()
	r.apply(conflict)
	card := r.only(store.RequestQuestion)
	r.apply(openPR(func(s *pr.Status) { s.HeadSHA, s.CI = "def", pr.CIPassing }))
	if got, err := r.store.GetRequest(r.ctx, card.ID); err != nil || got.State != store.RequestCancelled {
		t.Errorf("conflict question once resolved = %+v, %v", got, err)
	}
	if err := r.answer(card.ID, request.Answer{Option: 1}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("answering a retired conflict question: %v", err)
	}
}

func (r *prRig) setTurn(sessionID string, state store.TurnState) {
	r.t.Helper()
	if _, err := r.store.UpdateSession(r.ctx, sessionID, store.EventSessionTurnStarted, func(s *store.Session) error {
		s.TurnState = state
		return nil
	}); err != nil {
		r.t.Fatal(err)
	}
}
